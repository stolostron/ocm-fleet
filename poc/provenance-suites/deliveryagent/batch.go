package deliveryagent

import (
	"context"
	"errors"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/temporal"
)

// DeliverBatch processes required agent state before evaluating target work.
// The PoC serializes state progression and safe application acceptance on this
// verifier, giving signer-state changes and target admission a common local
// linearization boundary. It never holds an RM lock or consults a remote store.
// An application callback must not reenter this verifier. Physical persistence
// is in memory; production implementations must retain equivalent retry state.
// Each operation's optional precheck runs only after authenticated scope
// validation. Every application attempt is closed, including on failure.
// Acceptance guarantees completed effects or safely retained work for resumption.
func (a *Agent) DeliverBatch(ctx context.Context, pkg protocol.AgentPackage) (protocol.DeliveryOutcome, error) {
	a.mu.Lock()
	if a.failBeforeAccepting > 0 {
		a.failBeforeAccepting--
		a.mu.Unlock()
		return protocol.DeliveryOutcome{}, ErrDeliveryUnavailable
	}
	a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return protocol.DeliveryOutcome{}, err
	}
	a.Verifier.mu.Lock()
	defer a.Verifier.mu.Unlock()
	attempts := make(map[protocol.TargetID]ApplicationAttempt)
	defer func() {
		for _, attempt := range attempts {
			attempt.Close()
		}
	}()
	precheck := func(target protocol.TargetID) (GenerationPrecheck, error) {
		// Each operation gets its own admission attempt; targets can occur more
		// than once. Closing here releases the previous operation's resources.
		if previous := attempts[target]; previous != nil {
			previous.Close()
		}
		attempt := a.application.NewAttempt()
		if attempt == nil {
			return nil, errors.New("application returned no delivery attempt")
		}
		attempts[target] = attempt
		if checker, ok := attempt.(GenerationPrechecker); ok {
			return checker.Precheck, nil
		}
		return nil, nil
	}
	appliedEvents := make(map[protocol.EvidenceRef]struct{})
	accept := func(delivery protocol.TargetDelivery, result VerifiedDelivery) error {
		if result.SuiteEvent != nil {
			if _, applied := appliedEvents[delivery.Root]; applied {
				return nil
			}
			a.mu.Lock()
			a.suiteApplyCount++
			a.mu.Unlock()
			if err := result.SuiteEvent.applyLocked(ctx); err != nil {
				return err
			}
			appliedEvents[delivery.Root] = struct{}{}
			return nil
		}
		if result.Completed {
			return nil
		}
		if result.Action == nil || attempts[delivery.Target] == nil {
			return errors.New("verified target work has no application attempt")
		}
		return attempts[delivery.Target].Accept(ctx, *result.Action)
	}
	outcome := a.verifyAgentPackageLocked(ctx, pkg, precheck, accept)
	a.mu.Lock()
	defer a.mu.Unlock()
	accepted := outcome.State.Complete
	for _, target := range outcome.Targets {
		accepted = accepted && target.Failure == nil
	}
	if a.loseNextAcknowledgement && accepted {
		a.loseNextAcknowledgement = false
		return protocol.DeliveryOutcome{}, ErrAcknowledgementLost
	}
	return outcome, nil
}

func (v *Verifier) verifyAgentPackageLocked(ctx context.Context, pkg protocol.AgentPackage, precheck func(protocol.TargetID) (GenerationPrecheck, error), accept func(protocol.TargetDelivery, VerifiedDelivery) error) protocol.DeliveryOutcome {
	out := protocol.DeliveryOutcome{Attempt: pkg.Attempt}
	failState := func(code protocol.FailureCode, err error) protocol.DeliveryOutcome {
		out.State.Failure = protocol.NewFailure(code, err.Error(), err)
		out.Progress = v.progressLocked(ctx, pkg)
		return out
	}
	if err := ctx.Err(); err != nil {
		out.State.Failure = protocol.NewFailure(protocol.FailureAborted, err.Error(), err)
		return out
	}
	if !v.initialized {
		out.State.Failure = protocol.NewFailure(protocol.FailureAborted, protocol.ErrUninitializedVerifier.Error(), protocol.ErrUninitializedVerifier)
		return out
	}
	catalog, err := snapshotAgentPackage(pkg, v.lookup)
	if err != nil {
		// Do not enumerate unbounded unvalidated input to construct feedback.
		out.State.Failure = protocol.NewFailure(protocol.FailureInvalid, err.Error(), err)
		return out
	}
	pkg = catalog.packageView
	prepared, err := temporal.PrepareLogs(v.retained, pkg.EvidenceLogs, v.trust)
	if err != nil {
		mapped := v.mapLogError(err)
		if errors.Is(err, protocol.ErrStaleState) {
			return failState(protocol.FailureStale, mapped)
		}
		return failState(protocol.FailureInvalid, mapped)
	}
	// Consistency establishes retained observation independently of any item
	// inclusion or authority. A later target rejection cannot roll it back.
	v.retained = prepared.NextState
	temporalServices := protocol.TemporalVerificationServices{Log: prepared.Log}
	events := make(map[protocol.EvidenceRef]protocol.StateEventOutcome)
	for _, update := range pkg.ProfileUpdates {
		if err := ctx.Err(); err != nil {
			return failState(protocol.FailureAborted, err)
		}
		event, err := v.advanceProfileLocked(ctx, catalog.statements.item(protocol.Digest(update.Statement)), update, temporalServices)
		if err != nil {
			code := protocol.FailureAborted
			if errors.Is(err, protocol.ErrStaleState) {
				code = protocol.FailureStale
			}
			return failState(code, err)
		}
		out.State.Events = append(out.State.Events, event)
		events[update.Statement] = event
	}
	out.State.Complete = true
	memo := make(map[protocol.Digest]nodeState)
	for _, delivery := range pkg.Deliveries {
		result := protocol.TargetDeliveryOutcome{ID: delivery.ID}
		if err := ctx.Err(); err != nil {
			result.Failure = protocol.NewFailure(protocol.FailureAborted, err.Error(), err)
			out.Targets = append(out.Targets, result)
			continue
		}
		config, provisioned := v.targets[delivery.Target]
		if !provisioned {
			result.Failure = protocol.NewFailure(protocol.FailureRejected, "target is not provisioned on this verifier", protocol.ErrTenantMismatch)
			out.Targets = append(out.Targets, result)
			continue
		}
		if event, processed := events[delivery.Root]; processed {
			result.Failure = event.Failure
			if accept != nil && result.Failure == nil {
				if err := accept(delivery, VerifiedDelivery{Completed: true}); err != nil {
					result.Failure = protocol.NewFailure(protocol.FailureRejected, err.Error(), err)
				}
			}
			out.Targets = append(out.Targets, result)
			continue
		}
		view, _ := catalog.statements.forDelivery(delivery)
		session := newVerificationSession(view, v.trust, temporalServices)
		session.targetConfig, session.memo = config, memo
		var check GenerationPrecheck
		if precheck != nil {
			check, err = precheck(delivery.Target)
			if err != nil {
				result.Failure = protocol.NewFailure(protocol.FailureRejected, err.Error(), err)
				out.Targets = append(out.Targets, result)
				continue
			}
		}
		version := v.stateVersion
		err := session.withNode(ctx, protocol.Digest(delivery.Root), func(root verifiedNode) error {
			verified, err := v.evaluateRoot(ctx, session, root, check)
			if err != nil {
				return err
			}
			if accept != nil {
				if err := accept(delivery, verified); err != nil {
					return err
				}
			}
			return nil
		})
		if v.stateVersion != version {
			// Successful authentication cannot survive a changed semantic baseline.
			memo = make(map[protocol.Digest]nodeState)
		}
		if err != nil {
			code := protocol.FailureRejected
			if errors.Is(err, protocol.ErrStaleState) {
				code = protocol.FailureStale
			}
			result.Failure = protocol.NewFailure(code, err.Error(), err)
		}
		out.Targets = append(out.Targets, result)
	}
	for _, target := range out.Targets {
		if target.Failure != nil {
			out.Progress = v.progressLocked(ctx, pkg)
			break
		}
	}
	return out
}

func (v *Verifier) advanceProfileLocked(ctx context.Context, item protocol.Item, update protocol.ProfileStateUpdate, services protocol.TemporalVerificationServices) (protocol.StateEventOutcome, error) {
	profile, ok := v.stateOwner(update.From.StateID())
	if !ok {
		return protocol.StateEventOutcome{}, fmt.Errorf("no authenticated installed owner for profile state")
	}
	current, err := profile.Checkpoint(ctx, update.From.Scope())
	if err != nil {
		return protocol.StateEventOutcome{}, err
	}
	if !current.Equal(update.From) {
		return protocol.StateEventOutcome{}, protocol.ErrStaleState
	}
	checked, err := protocol.VerifyLifecycleStatement(ctx, item, v.trust, v.lookup, services, update.From.Scope())
	if err != nil {
		return protocol.StateEventOutcome{}, err
	}
	result, err := profile.AdvanceState(ctx, protocol.StateAdvanceRequest{
		Update: update.Clone(), Statement: cloneStatement(item.SignedStatement), ObservedOccurrence: checked.ObservedOccurrence,
		Check: checked.Check, Authority: checked.Authority, Profile: checked.Profile,
	})
	if err != nil {
		return protocol.StateEventOutcome{}, err
	}
	if !result.Retained.Equal(update.To) {
		return protocol.StateEventOutcome{}, errors.New("native progression did not retain its required endpoint")
	}
	if _, verified := checked.Check.Verified(); !verified && result.EventFailure == nil {
		return protocol.StateEventOutcome{}, errors.New("native progression accepted rejected lifecycle evidence")
	}
	if err := result.EventFailure.Validate(); err != nil {
		return protocol.StateEventOutcome{}, err
	}
	if result.EventFailure != nil {
		if result.EventFailure.Code != protocol.FailureRejected {
			return protocol.StateEventOutcome{}, errors.New("native event outcome is not a semantic rejection")
		}
		copy := *result.EventFailure
		result.EventFailure = &copy
	}
	v.stateVersion++
	return protocol.StateEventOutcome{Statement: update.Statement, Failure: result.EventFailure}, nil
}

func (v *Verifier) stateOwner(state protocol.ProfileStateID) (protocol.ProfileStateTarget, bool) {
	scope := state.Scope
	authority, err := v.trust.Authority(scope.Source.PrincipalAuthority)
	if err != nil {
		return nil, false
	}
	configured := false
	for _, profile := range authority.ProvenanceProfiles {
		if profile.ProvenanceType == state.ProvenanceType && profile.StateLineage == scope.Lineage {
			configured = true
			break
		}
	}
	if !configured {
		return nil, false
	}
	target, installed := v.lookup(state.ProvenanceType)
	if !installed || target == nil || target.ProvenanceType() != state.ProvenanceType {
		return nil, false
	}
	stateful, ok := target.(protocol.ProfileStateTarget)
	return stateful, ok
}

func (v *Verifier) progressLocked(ctx context.Context, pkg protocol.AgentPackage) protocol.AgentProgressReport {
	// Retained cursors are bounded local reads. Cancellation of verification
	// must not erase the recovery vector for an already committed prefix.
	ctx = context.WithoutCancel(ctx)
	var report protocol.AgentProgressReport
	logs := make(map[protocol.LogDomainID]struct{})
	for _, update := range pkg.EvidenceLogs {
		if _, seen := logs[update.Domain]; seen {
			continue
		}
		logs[update.Domain] = struct{}{}
		report.Logs = append(report.Logs, protocol.LogCheckpoint{Domain: update.Domain, Checkpoint: v.checkpointLocked(update.Domain)})
	}
	states, _ := pkg.StateScopes() // The package was bounded and validated first.
	for _, state := range states {
		if owner, ok := v.stateOwner(state); ok {
			if checkpoint, err := owner.Checkpoint(ctx, state.Scope); err == nil && checkpoint.StateID() == state && checkpoint.Validate() == nil {
				report.Profiles = append(report.Profiles, checkpoint)
			}
		}
	}
	return report
}

func cloneStatement(statement protocol.SignedStatement) protocol.SignedStatement {
	return clonePackageItem(protocol.Item{SignedStatement: statement}).SignedStatement
}
