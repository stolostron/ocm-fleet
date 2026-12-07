package protocol

import (
	"context"
	"errors"
)

// ErrAssemblyViewStale asks the common driver to repin only the affected
// recipient's committed view. It never authorizes resetting verifier state.
var ErrAssemblyViewStale = errors.New("agent progressed beyond the prepared assembly view")

// SupportAssemblyRequest pins immutable evidence, authenticated configuration,
// and committed log prefixes. A native implementation selects compatible
// versioned profile state from its RM-local store and retains reusable work in
// the returned session. It must not query a producer or delivery agent.
type SupportAssemblyRequest struct {
	Evidence []TypedEvidence
	Trust    TrustConfiguration
	Logs     []LogCheckpoint
}

// AssemblyRecipient describes one agent's part of a bounded target batch.
// Evidence references identify exactly the signing material needed by its work.
// A profile can load its last-known agent checkpoints from its own local store.
type AssemblyRecipient struct {
	Agent    AgentID
	Targets  []TargetID
	Evidence []EvidenceRef
	Limits   AssemblyLimits
}

// AssemblyLimits bounds native catch-up independently of the target-count budget.
// MoreState allows an agent's work to continue through state-only package pages.
type AssemblyLimits struct {
	// MaxStatements counts the distinct additional statement references needed
	// by the native state phase, including introducing statements. Common code
	// may send them on a state-only page before a full ordinary catalog.
	MaxStatements   int
	MaxStateUpdates int
	MaxProofBytes   int
}

// EvidenceSupport is a complete replaceable support value for one exact object.
// Per-agent entries replace shared entries; common code never merges byte blobs.
type EvidenceSupport struct {
	Evidence EvidenceRef
	Support  SupportMaterial
}

// AgentSupport adds native material and required fresh lifecycle statements for
// one verifier. RequiredEvidence names already registered immutable objects
// needed by the state phase, in addition to each update's introducing statement.
// Signing chains used only by ordinary verification remain native Support.
type AgentSupport struct {
	Agent   AgentID
	Support []EvidenceSupport
	// ProfileStates names ordinary-proof scopes for coordinated recovery even
	// when this agent needs no new lifecycle transition. Updates name theirs
	// implicitly. Selectors are not state initialization or root promises.
	ProfileStates    []ProfileStateID
	RequiredEvidence []EvidenceRef
	Updates          []ProfileStateUpdate
	Failure          *Failure
	MoreState        bool
}

// SupportAssemblyResult shares preparation across recipients while preserving
// independent recipient failures. All returned buffers are immutable until the
// session closes; the common driver detaches them at the profile boundary.
type SupportAssemblyResult struct {
	Shared []EvidenceSupport
	Agents []AgentSupport
}

// SupportAssemblySession reuses parsing, object reads, and proof preparation
// across bounded batches. Assemble may refresh an affected agent's plan after
// feedback without discarding preparation tied to unchanged immutable views.
// A session is called serially and must release its snapshot/resources on Close.
type SupportAssemblySession interface {
	Assemble(ctx context.Context, recipients []AssemblyRecipient) (SupportAssemblyResult, error)
	Close()
}

// DeliveryFeedback binds the exact native state-update plan to its sent attempt
// and normal delivery outcome. Complete required progression can imply planned
// endpoints; reported native cursors require branch/scope validation before the
// profile updates its own RM-local acknowledgement cache. Delayed reports must
// not regress that cache.
type DeliveryFeedback struct {
	Agent   AgentID
	Attempt AttemptID
	Planned []ProfileStateUpdate
	Outcome DeliveryOutcome
}
