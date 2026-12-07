package protocol

import (
	"errors"
	"fmt"
)

// MaxProfileStateScopes bounds the combined explicit and update-implied recovery
// namespaces in one courier package and its response.
const MaxProfileStateScopes = 256

// AgentID identifies a verifier process and delivery destination. A verifier
// can serve several independently provisioned targets.
type AgentID string

// TargetID identifies a target served by a verifier; it is not an agent ID.
type TargetID string

// EvidenceRef names an immutable TypedEvidence identity, never a principal or key.
type EvidenceRef Digest

// Reference returns this evidence's immutable catalog identity.
func (e TypedEvidence) Reference() (EvidenceRef, error) {
	id, err := e.Identity()
	return EvidenceRef(id), err
}

// DeliveryRef correlates one target operation within a delivery attempt.
type DeliveryRef string

// AttemptID correlates the exact sent package, including refreshed proofs.
// Retrying an operation uses a new attempt even when its evidence is unchanged.
type AttemptID uint64

// AgentPackage is one self-contained courier message to one verifier. Statements
// occur once; target operations and ordered state updates refer to that catalog.
// Couriered target IDs resolve only to provisioned local target configuration.
// Published packages and every nested buffer are immutable.
// EvidenceLogs carries named consistency transitions, which establish observed
// prefixes without authorizing content. Each Item carries its own inclusion.
type AgentPackage struct {
	Attempt        AttemptID            `json:"attempt"`
	Statements     []Item               `json:"statements"`
	Deliveries     []TargetDelivery     `json:"deliveries,omitempty"`
	EvidenceLogs   []EvidenceLogUpdate  `json:"evidence_logs,omitempty"`
	ProfileUpdates []ProfileStateUpdate `json:"profile_updates,omitempty"`
	// ProfileStates names additional scopes used by ordinary native proofs so
	// failures can report their actual retained cursors even without updates.
	// These selectors promise no state progression or as-of root acceptance.
	ProfileStates []ProfileStateID `json:"profile_states,omitempty"`
}

// StateScopes returns the bounded recovery scopes named by the package. Required
// updates implicitly name their own scopes; ordinary proof-only scopes are
// explicit. Duplicate explicit selectors are malformed.
func (p AgentPackage) StateScopes() ([]ProfileStateID, error) {
	if len(p.ProfileStates) > MaxProfileStateScopes || len(p.ProfileUpdates) > MaxProfileStateScopes {
		return nil, fmt.Errorf("profile-state scope count exceeds bounds")
	}
	seen := make(map[ProfileStateID]struct{})
	var scopes []ProfileStateID
	for _, state := range p.ProfileStates {
		if err := state.Validate(); err != nil {
			return nil, err
		}
		if _, duplicate := seen[state]; duplicate {
			return nil, fmt.Errorf("duplicate explicit profile-state scope")
		}
		seen[state] = struct{}{}
		scopes = append(scopes, state)
	}
	for _, update := range p.ProfileUpdates {
		state := update.From.StateID()
		if err := state.Validate(); err != nil {
			return nil, err
		}
		if _, exists := seen[state]; !exists {
			if len(scopes) == MaxProfileStateScopes {
				return nil, fmt.Errorf("combined profile-state scopes exceed bounds")
			}
			seen[state] = struct{}{}
			scopes = append(scopes, state)
		}
	}
	return scopes, nil
}

// TargetDelivery selects a root and its permissible supporting catalog entries.
// Sharing authentication never shares tenant, semantic-use, or generation admission.
type TargetDelivery struct {
	ID         DeliveryRef   `json:"id"`
	Target     TargetID      `json:"target"`
	Root       EvidenceRef   `json:"root"`
	Supporting []EvidenceRef `json:"supporting,omitempty"`
}

// LogCheckpoint is a checkpoint bound to a concrete source-tenant log instance.
type LogCheckpoint struct {
	Domain     LogDomainID `json:"domain"`
	Checkpoint Checkpoint  `json:"checkpoint"`
}

// AgentProgressReport reports locally retained state for the relevant scopes.
// It is a proof-selection hint to the sender and never a grant of authority.
type AgentProgressReport struct {
	Logs     []LogCheckpoint     `json:"logs,omitempty"`
	Profiles []ProfileCheckpoint `json:"profiles,omitempty"`
}

// FailureCode is the bounded wire classification of a delivery outcome.
type FailureCode string

const (
	FailureRejected FailureCode = "rejected"
	FailureStale    FailureCode = "stale-state"
	FailureInvalid  FailureCode = "invalid-package"
	FailureAborted  FailureCode = "aborted"
)

var ErrStaleState = errors.New("sender used stale verifier state")

// Failure is a serializable delivery failure. Its private cause preserves Go
// error identity for the in-process PoC; wire peers use Code and bounded Message.
type Failure struct {
	Code    FailureCode `json:"code"`
	Message string      `json:"message"`
	cause   error
}

// NewFailure constructs a bounded diagnostic without serializing internal errors.
func NewFailure(code FailureCode, message string, cause error) *Failure {
	if len(message) > 2048 {
		message = message[:2048]
	}
	return &Failure{Code: code, Message: message, cause: cause}
}

func (f *Failure) Error() string {
	if f == nil {
		return ""
	}
	return fmt.Sprintf("%s: %s", f.Code, f.Message)
}

func (f *Failure) Unwrap() error {
	if f == nil {
		return nil
	}
	if f.cause != nil {
		return f.cause
	}
	if f.Code == FailureStale {
		return ErrStaleState
	}
	return nil
}

// Validate rejects unsupported wire classifications and unbounded diagnostics.
func (f *Failure) Validate() error {
	if f == nil {
		return nil
	}
	switch f.Code {
	case FailureRejected, FailureStale, FailureInvalid, FailureAborted:
	default:
		return fmt.Errorf("invalid failure code")
	}
	if len(f.Message) > 2048 {
		return fmt.Errorf("failure diagnostic exceeds bounds")
	}
	return nil
}

// StatePhaseOutcome describes required progression separately from target work.
// Complete guarantees all couriered log and profile endpoints were retained.
// Event rejections can accompany complete structural/semantic progression.
type StatePhaseOutcome struct {
	Complete bool                `json:"complete"`
	Events   []StateEventOutcome `json:"events,omitempty"`
	Failure  *Failure            `json:"failure,omitempty"`
}

// StateEventOutcome records whether a lifecycle operation was accepted. A nil
// Failure means acceptance; rejection does not imply that state failed to advance.
type StateEventOutcome struct {
	Statement EvidenceRef `json:"statement"`
	Failure   *Failure    `json:"failure,omitempty"`
}

// TargetDeliveryOutcome reports safe acceptance or rejection of one operation.
// A nil Failure acknowledges evaluated, safely retained work or a completed retry.
type TargetDeliveryOutcome struct {
	ID      DeliveryRef `json:"id"`
	Failure *Failure    `json:"failure,omitempty"`
}

// DeliveryOutcome is the normal response to an agent package, including rejected
// work. A transport error means no usable response. Progress is required when a
// state phase is incomplete; a completed phase can imply the exact sent endpoints.
type DeliveryOutcome struct {
	Attempt  AttemptID               `json:"attempt"`
	State    StatePhaseOutcome       `json:"state"`
	Targets  []TargetDeliveryOutcome `json:"targets,omitempty"`
	Progress AgentProgressReport     `json:"progress"`
}
