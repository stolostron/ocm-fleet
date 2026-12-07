package deliveryagent

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/temporal"
)

// GenerationPrecheck optionally consults application progress for a validated
// authenticated root scope. See [GenerationPrechecker]. A nil callback defers
// generation checks until the application receives the completed action.
type GenerationPrecheck func(context.Context, protocol.DeliveryScope) (completed bool, err error)

// VerifiedDelivery is the result of common delivery verification. Exactly one
// of Action, Completed, or SuiteEvent is set on success. Action requires application-owned
// generation admission and safe acceptance before acknowledgement. Completed
// means the optional precheck recognized previously completed work. SuiteEvent
// requires profile-owned apply before acknowledgement. Verification sends no ACK.
type VerifiedDelivery struct {
	Action     *AuthorizedAction
	Completed  bool
	SuiteEvent *SuiteEvent
}

// SuiteEvent carries an evaluated profile-owned event and its finalized temporal
// facts. Common evaluation produces it without applying profile state. Its
// private request cannot be replaced with an unverified caller-supplied event.
type SuiteEvent struct {
	verifier     *Verifier
	target       protocol.TargetAPI
	request      protocol.ApplyRequest
	stateVersion uint64
}

// Apply updates the selected profile's retained state using detached evaluated
// facts. Failure prevents acknowledgement; profiles own event idempotency.
func (e *SuiteEvent) Apply(ctx context.Context) error {
	if e == nil || e.verifier == nil || e.target == nil {
		return fmt.Errorf("%w: unevaluated suite event", protocol.ErrUnknownPredicateType)
	}
	e.verifier.mu.Lock()
	defer e.verifier.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return e.applyLocked(ctx)
}

func (e *SuiteEvent) applyLocked(ctx context.Context) error {
	if e.stateVersion != e.verifier.stateVersion {
		return fmt.Errorf("%w: profile state changed after suite-event evaluation", protocol.ErrStaleState)
	}
	if err := e.target.Apply(ctx, cloneApplyRequest(e.request)); err != nil {
		return err
	}
	e.verifier.stateVersion++
	return nil
}

// Verifier authenticates evidence and evaluates common predicates independently
// of ordinary target storage, application effects, and acknowledgements. It owns
// authenticated trust and the retained evidence-log checkpoint; installed native
// implementations own profile state. Verifier serializes verification state and
// is safe for concurrent use. Its mutex is not an application generation fence.
type Verifier struct {
	mu sync.Mutex

	config       Config
	trust        protocol.TrustConfiguration
	initialized  bool
	lookup       protocol.TargetLookup
	retained     map[protocol.LogDomainID]protocol.Checkpoint
	targets      map[protocol.TargetID]Config
	stateVersion uint64

	staleCheckpointResponses uint64
}

// NewVerifier constructs an uninitialized common verifier with explicitly
// installed trusted provenance implementations. No application is required.
func NewVerifier(config Config, lookup protocol.TargetLookup) (*Verifier, error) {
	targets := make(map[protocol.TargetID]Config)
	provisioned := config.Targets
	if len(provisioned) == 0 {
		provisioned = []TargetConfig{{ID: protocol.TargetID(config.TargetID), Tenant: config.Tenant, ProviderTenant: config.ProviderTenant}}
	}
	for _, target := range provisioned {
		if target.ID == "" || target.Tenant.Scheme == "" || target.Tenant.Authority == "" {
			return nil, errors.New("tenant and target are required")
		}
		if _, duplicate := targets[target.ID]; duplicate {
			return nil, errors.New("duplicate provisioned target")
		}
		targets[target.ID] = Config{Tenant: target.Tenant, ProviderTenant: target.ProviderTenant, TargetID: string(target.ID)}
	}
	defaultTarget := protocol.TargetID(config.TargetID)
	if defaultTarget == "" {
		defaultTarget = provisioned[0].ID
	}
	selected, exists := targets[defaultTarget]
	if !exists {
		return nil, errors.New("default target is not provisioned")
	}
	if config.Tenant != (protocol.Tenant{}) && config.Tenant != selected.Tenant {
		return nil, errors.New("default target tenant conflicts with provisioning")
	}
	if config.ProviderTenant != (protocol.Tenant{}) && config.ProviderTenant != selected.ProviderTenant {
		return nil, errors.New("default target provider conflicts with provisioning")
	}
	config = selected
	if lookup == nil {
		return nil, errors.New("installed verifier lookup is required")
	}
	return &Verifier{
		config:   config,
		lookup:   lookup,
		retained: make(map[protocol.LogDomainID]protocol.Checkpoint),
		targets:  targets,
	}, nil
}

// Bootstrap installs initial authenticated trust. An initialized verifier
// never returns to TOFU.
func (v *Verifier) Bootstrap(trust protocol.TrustConfiguration) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.initialized {
		return protocol.ErrAlreadyInitialized
	}
	if err := trust.Validate(); err != nil {
		return err
	}
	v.trust = trust.Clone()
	v.initialized = true
	return nil
}

// Verify snapshots and bounds the package, prepares common temporal services,
// authenticates its root, validates common scope, optionally checks completed
// application progress, and evaluates all required premises before returning an
// action or suite event. Required log/profile progression runs first, even for
// completed ordinary retries. It performs no ordinary application or ordinary
// suite Apply and does not acknowledge work. Verified checkpoint advancement remains
// independent of semantic acceptance. Inputs are detached at ingestion; outputs
// are owned by the caller. The precheck must not call back into this verifier.
// Unused supporting inclusions are structurally checked but not cryptographically
// verified. Each selected statement has independent source policy and finalized
// temporal facts; a suite event carries only its root's facts to profile apply.
// The single-target helper returns normal failures as errors. The canonical
// DeliverBatch response carries scoped recovery vectors and separate results.
func (v *Verifier) Verify(ctx context.Context, pkg protocol.DeliveryPackage, precheck GenerationPrecheck) (VerifiedDelivery, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return VerifiedDelivery{}, err
	}
	if !v.initialized {
		return VerifiedDelivery{}, protocol.ErrUninitializedVerifier
	}
	batch, err := singleAgentPackage(pkg, protocol.TargetID(v.config.TargetID))
	if err != nil {
		return VerifiedDelivery{}, err
	}
	var result VerifiedDelivery
	outcome := v.verifyAgentPackageLocked(ctx, batch, func(protocol.TargetID) (GenerationPrecheck, error) { return precheck, nil }, func(_ protocol.TargetID, verified VerifiedDelivery) error { result = verified; return nil })
	if outcome.State.Failure != nil {
		return VerifiedDelivery{}, outcome.State.Failure
	}
	if len(outcome.Targets) != 1 {
		return VerifiedDelivery{}, errors.New("single delivery returned no target outcome")
	}
	if outcome.Targets[0].Failure != nil {
		return VerifiedDelivery{}, outcome.Targets[0].Failure
	}
	return result, nil
}

func (v *Verifier) evaluateRoot(ctx context.Context, session *verificationSession, root verifiedNode, precheck GenerationPrecheck) (VerifiedDelivery, error) {
	result := root.result
	switch result.Authenticated.PredicateType {
	case protocol.PredicateTypeDeploymentV1, protocol.PredicateTypeManagedResourceV1:
		var action AuthorizedAction
		var required bool
		var err error
		if result.Authenticated.PredicateType == protocol.PredicateTypeDeploymentV1 {
			action, required, err = v.handleDeployment(ctx, session, root, precheck)
		} else {
			action, required, err = v.handleManagedResource(ctx, session, root, precheck)
		}
		if err != nil {
			return VerifiedDelivery{}, err
		}
		if !required {
			return VerifiedDelivery{Completed: true}, nil
		}
		return VerifiedDelivery{Action: &action}, nil
	case protocol.PredicateTypeFulfillmentRelationV1:
		return VerifiedDelivery{}, fmt.Errorf("%w: fulfillment-relation/v1 is supporting evidence", protocol.ErrUnknownPredicateType)
	case protocol.PredicateTypeTrustConfigUpdateV1:
		return VerifiedDelivery{}, fmt.Errorf("%w: trust-config-update/v1 is not implemented", protocol.ErrUnknownPredicateType)
	default:
		target, ok := session.catalog.lookup(result.Authenticated.ProvenanceType)
		if !ok {
			return VerifiedDelivery{}, fmt.Errorf("%w: %s", protocol.ErrUnknownProvenanceType, result.Authenticated.ProvenanceType)
		}
		if !target.Owns(result.Authenticated.PredicateType) {
			return VerifiedDelivery{}, fmt.Errorf("%w: %s", protocol.ErrUnknownPredicateType, result.Authenticated.PredicateType)
		}
		return VerifiedDelivery{SuiteEvent: &SuiteEvent{verifier: v, target: target, stateVersion: v.stateVersion, request: cloneApplyRequest(protocol.ApplyRequest{
			Authenticated: result.Authenticated,
			Assertion:     result.Assertion,
			Statement:     root.statement,
			Temporal:      result.Temporal,
		})}}, nil
	}
}

// Checkpoint returns the retained append-only evidence-log checkpoint.
func (v *Verifier) Checkpoint() protocol.Checkpoint {
	v.mu.Lock()
	defer v.mu.Unlock()
	authority, err := v.trust.Authority(v.config.Tenant.PrincipalAuthority)
	if err != nil {
		return protocol.EmptyCheckpoint()
	}
	domain, err := authority.EvidenceLog(v.config.Tenant)
	if err != nil {
		return protocol.EmptyCheckpoint()
	}
	return v.checkpointLocked(domain)
}

// LogCheckpoint reports this verifier's locally retained concrete log instance.
// RM assembly must use its own cache and delivery responses, not call this getter.
func (v *Verifier) LogCheckpoint(domain protocol.LogDomainID) protocol.Checkpoint {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.checkpointLocked(domain)
}

func (v *Verifier) checkpointLocked(domain protocol.LogDomainID) protocol.Checkpoint {
	if checkpoint, exists := v.retained[domain]; exists {
		return checkpoint
	}
	return protocol.EmptyCheckpoint()
}

// StaleCheckpointResponses reports stale-checkpoint verification responses.
func (v *Verifier) StaleCheckpointResponses() uint64 {
	v.mu.Lock()
	defer v.mu.Unlock()
	return v.staleCheckpointResponses
}

func (v *Verifier) mapLogError(err error) error {
	var stale *temporal.CheckpointStaleError
	if errors.As(err, &stale) {
		v.staleCheckpointResponses++
		return &CheckpointStaleError{checkpoint: stale.LatestCheckpoint(), cause: err}
	}
	return fmt.Errorf("%w: %w", ErrLogFork, err)
}
