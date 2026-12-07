package protocol

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
)

const MaxProfileCheckpointBytes = 4096

// ProfileStateID selects an existing authenticated native state namespace. It
// carries neither a checkpoint nor authority to initialize or replace state.
type ProfileStateID struct {
	ProvenanceType ProvenanceType    `json:"provenance_type"`
	Scope          ProfileStateScope `json:"scope"`
}

func (s ProfileStateID) Validate() error {
	if s.ProvenanceType == "" || len(s.ProvenanceType) > 256 {
		return fmt.Errorf("invalid profile-state type")
	}
	return s.Scope.Validate()
}

// ProfileStateScope binds state to an authenticated source tenant and native
// lineage. The lineage survives ordinary configuration-digest changes. Native
// checkpoint payloads additionally bind any mechanism-specific ordering domain;
// continuity binds the configured concrete source log. Other profiles need not
// use an evidence log merely to expose state progression.
type ProfileStateScope struct {
	Source  Tenant `json:"source"`
	Lineage string `json:"lineage"`
}

func (s ProfileStateScope) Validate() error {
	if s.Lineage == "" || len(s.Lineage) > 256 || len(s.Source.Scheme)+len(s.Source.Authority)+len(s.Source.Partition) > 4096 {
		return fmt.Errorf("invalid profile-state namespace")
	}
	if _, err := (Principal{Scheme: s.Source.Scheme, Authority: s.Source.Authority, TenantPartition: s.Source.Partition, Subject: "state-scope"}).Canonicalize(); err != nil {
		return err
	}
	return nil
}

// ProfileCheckpoint is a bounded, immutable dispatch envelope. Its native payload
// still requires the installed profile's decoder and branch validation.
type ProfileCheckpoint struct {
	provenanceType ProvenanceType
	scope          ProfileStateScope
	format         MediaType
	payload        []byte
}

// NewProfileCheckpoint establishes envelope invariants, not native authenticity.
func NewProfileCheckpoint(kind ProvenanceType, scope ProfileStateScope, format MediaType, payload []byte) (ProfileCheckpoint, error) {
	checkpoint := ProfileCheckpoint{provenanceType: kind, scope: scope, format: format, payload: payload}
	if err := checkpoint.Validate(); err != nil {
		return ProfileCheckpoint{}, err
	}
	checkpoint.payload = cloneBytes(payload)
	return checkpoint, nil
}

func (c ProfileCheckpoint) ProvenanceType() ProvenanceType { return c.provenanceType }
func (c ProfileCheckpoint) Scope() ProfileStateScope       { return c.scope }
func (c ProfileCheckpoint) Format() MediaType              { return c.format }
func (c ProfileCheckpoint) Payload() []byte                { return cloneBytes(c.payload) }
func (c ProfileCheckpoint) StateID() ProfileStateID {
	return ProfileStateID{ProvenanceType: c.provenanceType, Scope: c.scope}
}

func (c ProfileCheckpoint) Equal(other ProfileCheckpoint) bool {
	return c.provenanceType == other.provenanceType && c.scope == other.scope && c.format == other.format && bytes.Equal(c.payload, other.payload)
}

func (c ProfileCheckpoint) Validate() error {
	if err := c.scope.Validate(); err != nil {
		return err
	}
	if c.provenanceType == "" || c.format == "" || len(c.provenanceType) > 256 || len(c.format) > 256 || len(c.payload) == 0 || len(c.payload) > MaxProfileCheckpointBytes {
		return fmt.Errorf("invalid profile checkpoint envelope")
	}
	return nil
}

func (c ProfileCheckpoint) MarshalJSON() ([]byte, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	return json.Marshal(checkpointEncoding{c.provenanceType, c.scope, c.format, c.payload})
}

func (c *ProfileCheckpoint) UnmarshalJSON(data []byte) error {
	if len(data) > 4*MaxProfileCheckpointBytes {
		return fmt.Errorf("profile checkpoint encoding exceeds bounds")
	}
	var encoded checkpointEncoding
	if err := json.Unmarshal(data, &encoded); err != nil {
		return err
	}
	value, err := NewProfileCheckpoint(encoded.ProvenanceType, encoded.Scope, encoded.Format, encoded.Payload)
	if err != nil {
		return err
	}
	*c = value
	return nil
}

// StateUpdateProof is native structural proof material, distinct from ordinary
// signing support and from retained checkpoints. It grants no authority by itself.
type StateUpdateProof Encoded

// ProfileStateUpdate requires one transition and one explicit fresh lifecycle
// statement. A checkpoint used only for membership is not a state-update promise.
type ProfileStateUpdate struct {
	From      ProfileCheckpoint `json:"from"`
	To        ProfileCheckpoint `json:"to"`
	Statement EvidenceRef       `json:"statement"`
	Proof     StateUpdateProof  `json:"proof"`
}

func (u ProfileStateUpdate) Validate() error {
	if err := u.From.Validate(); err != nil {
		return err
	}
	if err := u.To.Validate(); err != nil {
		return err
	}
	if u.From.ProvenanceType() != u.To.ProvenanceType() || u.From.Scope() != u.To.Scope() || u.From.Format() != u.To.Format() {
		return fmt.Errorf("state update changes its profile or namespace")
	}
	if u.From.Equal(u.To) {
		return fmt.Errorf("required state update does not change its checkpoint")
	}
	if _, err := DecodeDigest(Digest(u.Statement)); err != nil {
		return fmt.Errorf("state update statement: %v", err)
	}
	if u.Proof.MediaType == "" || len(u.Proof.MediaType) > 256 || len(u.Proof.Bytes) > 1<<20 {
		return fmt.Errorf("invalid state-update proof envelope")
	}
	return nil
}

// Clone detaches mutable proof bytes; checkpoints are already immutable values.
func (u ProfileStateUpdate) Clone() ProfileStateUpdate {
	u.Proof.Bytes = cloneBytes(u.Proof.Bytes)
	return u
}

// LifecycleCheck is a closed verification outcome. Rejection contains no
// AuthenticatedEvidence, and the zero value is not a usable result.
type LifecycleCheck struct {
	verified  *VerificationResult
	rejection *Failure
}

func VerifiedLifecycle(result VerificationResult) LifecycleCheck {
	result.ProvenanceAuthenticationResult = cloneProvenanceAuthenticationResult(result.ProvenanceAuthenticationResult)
	result.Authority = cloneAuthorityConfig(result.Authority)
	result.Profile = cloneProfileConfig(result.Profile)
	result.Policy = cloneDeliveryPolicy(result.Policy)
	result.Validity.Basis = cloneSlice(result.Validity.Basis)
	result.Validity.Window.EstablishedBy = cloneBoundaryPointer(result.Validity.Window.EstablishedBy)
	result.Validity.Window.RetiredBy = cloneBoundaryPointer(result.Validity.Window.RetiredBy)
	if result.Temporal.LogPosition != nil {
		position := *result.Temporal.LogPosition
		result.Temporal.LogPosition = &position
	}
	result.Temporal.Times = cloneSlice(result.Temporal.Times)
	return LifecycleCheck{verified: &result}
}

func RejectedLifecycle(rejection *Failure) LifecycleCheck {
	if rejection == nil {
		return LifecycleCheck{}
	}
	copy := *rejection
	return LifecycleCheck{rejection: &copy}
}

func (c LifecycleCheck) Verified() (VerificationResult, bool) {
	if c.verified == nil {
		return VerificationResult{}, false
	}
	return *VerifiedLifecycle(*c.verified).verified, true
}

func (c LifecycleCheck) Rejection() *Failure {
	if c.rejection == nil {
		return nil
	}
	copy := *c.rejection
	return &copy
}

func (c LifecycleCheck) Validate() error {
	if (c.verified == nil) == (c.rejection == nil) {
		return fmt.Errorf("lifecycle check requires exactly one verification outcome")
	}
	if c.rejection != nil && c.rejection.Code != FailureRejected {
		return fmt.Errorf("lifecycle exception requires semantic rejection")
	}
	return c.rejection.Validate()
}

// LifecycleRejection marks an eligible native semantic failure. Operational,
// configuration, cancellation, and prerequisite failures must not use it.
// The coordinator only permits quarantine when every applicable candidate
// explicitly rejected the lifecycle evidence this way.
type LifecycleRejection struct{ Cause error }

func (e *LifecycleRejection) Error() string { return fmt.Sprintf("lifecycle rejected: %v", e.Cause) }
func (e *LifecycleRejection) Unwrap() error { return e.Cause }

// StateAdvanceRequest carries common-checked inputs to the native structural
// verifier. ObservedOccurrence is an observation even when Check is rejected;
// it is never supplied to per-item Prepare or Finish.
type StateAdvanceRequest struct {
	Update             ProfileStateUpdate
	Statement          SignedStatement
	ObservedOccurrence *VerifiedEvidenceLogBinding
	Check              LifecycleCheck
	Authority          AuthorityConfig
	Profile            ProfileConfig
}

// StateAdvanceResult separates retained progress from acceptance of the event.
// A rejected check can only produce a rejected event, never accepted authority.
type StateAdvanceResult struct {
	Retained     ProfileCheckpoint
	EventFailure *Failure
}

// ProfileStateTarget is the optional state-progression facet of TargetAPI.
// AdvanceState validates native structural proofs and atomically/CAS commits
// from the expected checkpoint, including any bounded semantic exceptions.
// It must not call common verification or perform external I/O under its lock.
type ProfileStateTarget interface {
	TargetAPI
	Checkpoint(ctx context.Context, scope ProfileStateScope) (ProfileCheckpoint, error)
	AdvanceState(ctx context.Context, request StateAdvanceRequest) (StateAdvanceResult, error)
}

type checkpointEncoding struct {
	ProvenanceType ProvenanceType    `json:"provenance_type"`
	Scope          ProfileStateScope `json:"scope"`
	Format         MediaType         `json:"format"`
	Payload        []byte            `json:"payload"`
}

func cloneBoundaryPointer(in *AuthenticatedTemporalBoundary) *AuthenticatedTemporalBoundary {
	if in == nil {
		return nil
	}
	copy := cloneTemporalBoundary(*in)
	return &copy
}
