package statefixture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

var _ protocol.ProfileStateTarget = (*Target)(nil)

// Target retains one explicitly provisioned stream and a bounded exception
// index. The delegated real key store gives the fixture real cryptographic
// verification without pretending to be continuity's minimum-state verifier.
type Target struct {
	mu         sync.Mutex
	direct     *directkey.Target
	domain     protocol.LogDomainID
	scope      protocol.ProfileStateScope
	retained   protocol.ProfileCheckpoint
	exceptions map[protocol.Principal]protocol.LogPosition
	capacity   int
	advances   int
}

func NewTarget(domain protocol.LogDomainID, lineage string, exceptionCapacity int) (*Target, error) {
	if err := domain.Validate(); err != nil {
		return nil, err
	}
	if exceptionCapacity < 0 {
		return nil, fmt.Errorf("negative exception capacity")
	}
	scope := protocol.ProfileStateScope{Source: domain.Tenant, Lineage: lineage}
	initial, err := checkpoint(domain, scope, protocol.EmptyCheckpoint())
	if err != nil {
		return nil, err
	}
	return &Target{direct: directkey.NewTarget(), domain: domain, scope: scope, retained: initial, exceptions: make(map[protocol.Principal]protocol.LogPosition), capacity: exceptionCapacity}, nil
}

func (*Target) ProvenanceType() protocol.ProvenanceType { return ProvenanceType }
func (*Target) RequiresEvidenceLog() bool               { return true }
func (*Target) Owns(predicate protocol.PredicateType) bool {
	return predicate == directkey.PredicateTypeEnrollmentV1
}
func (*Target) ParseHints(evidence protocol.TypedEvidence) (protocol.TentativeHints, error) {
	return parseHints(evidence)
}

func (t *Target) Checkpoint(ctx context.Context, scope protocol.ProfileStateScope) (protocol.ProfileCheckpoint, error) {
	if err := ctx.Err(); err != nil {
		return protocol.ProfileCheckpoint{}, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if scope != t.scope {
		return protocol.ProfileCheckpoint{}, fmt.Errorf("state scope was not provisioned")
	}
	return t.retained, nil
}

func (t *Target) BeginVerification(ctx context.Context, request protocol.VerifyRequest) (protocol.ProvenanceVerificationSession, error) {
	hints, err := parseHints(request.Statement.Evidence)
	if err != nil {
		return nil, err
	}
	if request.ProfileConfig.ProvenanceType != ProvenanceType || request.ProfileConfig.StateLineage != t.scope.Lineage {
		return nil, protocol.ErrUnknownProvenanceType
	}
	digest, err := request.ProfileConfig.Digest()
	if err != nil {
		return nil, err
	}
	request.Statement.Evidence, err = asDirect(request.Statement.Evidence)
	if err != nil {
		return nil, err
	}
	request.ProfileConfig.ProvenanceType = protocol.ProvenanceTypeDirectKeyV1
	principal := protocol.Principal{Scheme: hints.Scheme, Authority: hints.Authority, TenantPartition: hints.TenantPartition, Subject: hints.Subject}
	t.mu.Lock()
	defer t.mu.Unlock()
	_, blocked := t.exceptions[principal]
	session, err := t.direct.BeginVerification(ctx, request)
	if err != nil {
		return nil, err
	}
	return &verificationSession{ProvenanceVerificationSession: session, profile: digest, enrollment: hints.Assertion.PredicateType == directkey.PredicateTypeEnrollmentV1, blocked: blocked}, nil
}

func (t *Target) AdvanceState(ctx context.Context, request protocol.StateAdvanceRequest) (protocol.StateAdvanceResult, error) {
	if err := ctx.Err(); err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	if err := request.Update.Validate(); err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	if err := request.Check.Validate(); err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	from, err := DecodeCheckpoint(request.Update.From)
	if err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	to, err := DecodeCheckpoint(request.Update.To)
	if err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	configuredLog, err := request.Authority.EvidenceLog(t.scope.Source)
	if err != nil || configuredLog != t.domain || from.Log != t.domain || to.Log != t.domain || request.Update.From.Scope() != t.scope || request.Profile.StateLineage != t.scope.Lineage {
		return protocol.StateAdvanceResult{}, fmt.Errorf("native update changed its configured namespace")
	}
	if request.Update.Proof.MediaType != proofFormat || to.Head.Size != from.Head.Size+1 {
		return protocol.StateAdvanceResult{}, fmt.Errorf("native update is not one introduction")
	}
	var proof introductionProof
	if err := json.Unmarshal(request.Update.Proof.Bytes, &proof); err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	if proof.Index != from.Head.Size {
		return protocol.StateAdvanceResult{}, fmt.Errorf("introduction has wrong native position")
	}
	if err := protocol.VerifyEvidenceLogUpdate(from.Head, protocol.EvidenceLogUpdate{Checkpoint: to.Head, ConsistencyProof: proof.Consistency}); err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	if err := verifyIntroduction(to.Head, proof); err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	identity, err := request.Statement.Evidence.Identity()
	if err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	leaf, err := protocol.LeafHash(identity)
	if err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	leafDigest, _ := protocol.EncodeDigest(leaf)
	observed := request.ObservedOccurrence
	if observed == nil || observed.Evidence != identity || observed.Position.Domain != t.domain || proof.Record.Position != observed.Position || proof.Record.Evidence != protocol.EvidenceRef(identity) || request.Update.Statement != proof.Record.Evidence || proof.Record.LeafHash != leafDigest {
		return protocol.StateAdvanceResult{}, fmt.Errorf("native introduction does not bind the independently verified occurrence")
	}
	hints, err := parseHints(request.Statement.Evidence)
	if err != nil {
		return protocol.StateAdvanceResult{}, err
	}
	claimed := protocol.Principal{Scheme: hints.Scheme, Authority: hints.Authority, TenantPartition: hints.TenantPartition, Subject: hints.Subject}
	if claimed != proof.Record.Principal || !t.Owns(hints.Assertion.PredicateType) {
		return protocol.StateAdvanceResult{}, fmt.Errorf("introduction changed its claimed principal or predicate")
	}

	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.retained.Equal(request.Update.From) {
		return protocol.StateAdvanceResult{}, protocol.ErrStaleState
	}
	failure := request.Check.Rejection()
	verified, authenticated := request.Check.Verified()
	_, blocked := t.exceptions[claimed]
	if authenticated {
		body, err := directkey.DecodeEnrollmentAssertion(verified.Assertion)
		if err != nil {
			return protocol.StateAdvanceResult{}, err
		}
		if body.Principal != claimed || verified.Authenticated.Principal != claimed {
			return protocol.StateAdvanceResult{}, protocol.ErrPolicyReevaluation
		}
		existing, retained := t.direct.PublicKey(claimed)
		if blocked || (retained && !bytes.Equal(existing, body.PublicKey)) {
			failure = protocol.NewFailure(protocol.FailureRejected, "principal has an unresolved or conflicting introduction", protocol.ErrVerificationFailed)
		}
	}
	if failure != nil && !blocked && len(t.exceptions) == t.capacity {
		return protocol.StateAdvanceResult{}, fmt.Errorf("native exception capacity exhausted")
	}
	if failure == nil {
		directStatement := request.Statement
		directStatement.Evidence, _ = asDirect(directStatement.Evidence)
		if err := t.direct.Apply(ctx, protocol.ApplyRequest{Authenticated: verified.Authenticated, Assertion: verified.Assertion, Statement: directStatement, Temporal: verified.Temporal}); err != nil {
			return protocol.StateAdvanceResult{}, err
		}
	} else {
		t.exceptions[claimed] = observed.Position
	}
	t.retained = request.Update.To
	t.advances++
	return protocol.StateAdvanceResult{Retained: t.retained, EventFailure: failure}, nil
}

// Apply only reacknowledges an already introduced lifecycle event, for example
// after its ACK was lost or a state-only catchup page processed it. Membership
// under the retained native root is required; this path cannot enroll a key.
func (t *Target) Apply(ctx context.Context, request protocol.ApplyRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !t.Owns(request.Authenticated.PredicateType) {
		return protocol.ErrUnknownPredicateType
	}
	if request.Statement.Support.MediaType != supportFormat {
		return fmt.Errorf("lifecycle acceptance requires retained introduction proof")
	}
	var support membership
	if err := json.Unmarshal(request.Statement.Support.Bytes, &support); err != nil {
		return err
	}
	ref, err := request.Statement.Evidence.Reference()
	if err != nil {
		return err
	}
	if support.Proof.Record.Evidence != ref || support.Proof.Record.Principal != request.Authenticated.Principal {
		return protocol.ErrPolicyReevaluation
	}
	if err := verifyIntroduction(support.Head, support.Proof); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	current, err := DecodeCheckpoint(t.retained)
	if err != nil {
		return err
	}
	if support.Head != current.Head {
		return protocol.ErrStaleState
	}
	if _, blocked := t.exceptions[request.Authenticated.Principal]; blocked {
		return protocol.ErrVerificationFailed
	}
	return nil
}

func (t *Target) ExceptionCount() int { t.mu.Lock(); defer t.mu.Unlock(); return len(t.exceptions) }
func (t *Target) AdvanceCount() int   { t.mu.Lock(); defer t.mu.Unlock(); return t.advances }
func (t *Target) HasKey(principal protocol.Principal) bool {
	_, ok := t.direct.PublicKey(principal)
	return ok
}

type verificationSession struct {
	protocol.ProvenanceVerificationSession
	profile    protocol.Digest
	enrollment bool
	blocked    bool
}

func (s *verificationSession) Finish(ctx context.Context, inputs protocol.VerifiedProvenanceTemporalInputs) (protocol.ProvenanceAuthenticationResult, error) {
	result, err := s.ProvenanceVerificationSession.Finish(ctx, inputs)
	if err == nil && s.blocked {
		err = fmt.Errorf("%w: unresolved principal exception", protocol.ErrVerificationFailed)
	}
	if err != nil {
		if s.enrollment && errors.Is(err, protocol.ErrVerificationFailed) {
			return protocol.ProvenanceAuthenticationResult{}, &protocol.LifecycleRejection{Cause: err}
		}
		return protocol.ProvenanceAuthenticationResult{}, err
	}
	result.Authenticated.ProvenanceType = ProvenanceType
	result.Authenticated.ProfileConfigDigest = s.profile
	return result, nil
}
