// Package resourcemanager models the platform's resource manager role. It
// authenticates callers, performs primary authorization, stores immutable
// TypedEvidence, assigns evidence-log positions at acceptance, and couriers
// evidence to targets. Delivery and outbox records are a separate dispatch
// identity from those log positions. It is not a signing authority for user
// provenance.
package resourcemanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

var _ protocol.ResourceManagerAPI = (*directkey.Manager)(nil)

const (
	ActionEnroll  = "enroll"
	ActionDeliver = "deliver"
)

var (
	ErrUnauthorized      = errors.New("resource-manager authorization denied")
	ErrAgentUnavailable  = errors.New("delivery agent is unavailable")
	ErrUnknownDispatch   = errors.New("unknown dispatch")
	ErrEvidenceCollision = errors.New("typed evidence identity collision")
	errUnknownDelivery   = errors.New("unknown delivery")
	errUnknownEvidence   = errors.New("unknown evidence identity")
)

// AuthorizationRequest is the RM's ordinary permission check. Provenance
// does not reproduce this policy at the target. TenantID is local to the RM;
// Caller retains the authenticated external identity.
type AuthorizationRequest struct {
	TenantID string
	Caller   protocol.Principal
	Action   string
	TargetID string
}

// Authorizer is the platform permission hook.
type Authorizer func(AuthorizationRequest) error

// DeliveryID identifies one accepted delivery. It is not an evidence-log
// index and is not a retry handle.
type DeliveryID uint64

// DispatchID identifies one outbox record for a delivery to one target.
type DispatchID uint64

// DeliveryReceipt is returned when the RM has atomically accepted evidence,
// assigned any new evidence-log positions, and enqueued outbox work.
type DeliveryReceipt struct {
	DeliveryID  DeliveryID
	DispatchIDs []DispatchID
}

// StoredDelivery is the test-observable delivery record: evidence identities,
// not duplicate bytes or reconstructable proofs.
type StoredDelivery struct {
	ID         DeliveryID
	Root       protocol.Digest
	Supporting []protocol.Digest
}

// DeliveryPackage names the single-target convenience adapter in [protocol].
// Normal manager dispatch uses protocol.AgentPackage.
type DeliveryPackage = protocol.DeliveryPackage

// DeliveryAgent is the entire manager-side transport boundary to one verifier.
// A nil transport error supplies a normal outcome, including separate state
// progress and target failures. Stale recovery is part of this same response;
// no checkpoint query is available here.
type DeliveryAgent interface {
	DeliverBatch(ctx context.Context, pkg protocol.AgentPackage) (protocol.DeliveryOutcome, error)
}

type dispatchState int

const (
	dispatchPending dispatchState = iota
	dispatchAcknowledged
)

type storedDelivery struct {
	ID         DeliveryID
	Root       protocol.Digest
	Supporting []protocol.Digest
}

type storedDispatch struct {
	ID         DispatchID
	DeliveryID DeliveryID
	TargetID   string
	State      dispatchState
}

type plannedEvidence struct {
	evidence    protocol.TypedEvidence
	identity    protocol.Digest
	leafHash    []byte
	index       uint64
	domain      protocol.LogDomainID
	isNew       bool
	registerLog bool
}

type agentRoute struct {
	mu      sync.Mutex
	cacheMu sync.Mutex

	agent       DeliveryAgent
	id          protocol.AgentID
	checkpoints map[protocol.LogDomainID]protocol.Checkpoint
	nextAttempt protocol.AttemptID
	version     uint64
}

// Manager is the resource-manager role.
type Manager struct {
	mu sync.Mutex

	// Tenant is a POC stand-in default for a caller's tenant
	tenantID   string
	tenant     protocol.Tenant
	trust      protocol.TrustConfiguration
	lookup     protocol.ResourceManagerLookup
	authorizer Authorizer
	profile    *directkey.Manager
	trees      map[protocol.LogDomainID]*merklelog.Tree

	evidenceByID            map[protocol.Digest]protocol.TypedEvidence
	logPositionByEvidenceID map[protocol.Digest]protocol.LogPosition
	deliveries              map[DeliveryID]storedDelivery
	dispatches              map[DispatchID]storedDispatch
	nextDeliveryID          DeliveryID
	nextDispatchID          DispatchID
	agents                  map[string]*agentRoute
	routes                  map[protocol.AgentID]*agentRoute
}

// Config binds an external tenant identity to an RM-local routing ID.
// Producers and delivery agents receive only the external identity.
type Config struct {
	TenantID string
	Tenant   protocol.Tenant
	Trust    protocol.TrustConfiguration
	// Profiles resolves trusted installed RM implementations. Nil installs
	// this PoC's direct-key profile. It never loads courier-supplied code.
	Profiles protocol.ResourceManagerLookup
}

// New constructs a manager for one internal resource-routing tenant using
// authenticated policy shared with its delivery agents. Profiles establish
// external identities; policy decides evidence-log registration per assertion.
func New(config Config, authorizer Authorizer) (*Manager, error) {
	if config.TenantID == "" || config.Tenant.Scheme == "" || config.Tenant.Authority == "" {
		return nil, errors.New("routing tenant and external tenant identity are required")
	}
	if err := config.Trust.Validate(); err != nil {
		return nil, err
	}
	if authorizer == nil {
		authorizer = func(AuthorizationRequest) error { return nil }
	}
	manager := &Manager{
		trust:                   config.Trust.Clone(),
		tenantID:                config.TenantID,
		tenant:                  config.Tenant,
		authorizer:              authorizer,
		profile:                 directkey.NewManager(),
		trees:                   make(map[protocol.LogDomainID]*merklelog.Tree),
		evidenceByID:            make(map[protocol.Digest]protocol.TypedEvidence),
		logPositionByEvidenceID: make(map[protocol.Digest]protocol.LogPosition),
		deliveries:              make(map[DeliveryID]storedDelivery),
		dispatches:              make(map[DispatchID]storedDispatch),
		agents:                  make(map[string]*agentRoute),
		routes:                  make(map[protocol.AgentID]*agentRoute),
	}
	manager.lookup = func(pt protocol.ProvenanceType) (protocol.ResourceManagerAPI, bool) {
		return manager.profile, pt == manager.profile.ProvenanceType()
	}
	if config.Profiles != nil {
		manager.lookup = config.Profiles
	}
	return manager, nil
}

// RegisterAgent installs the delivery route for one target. The manager starts
// with an empty acknowledged checkpoint; an already-running agent can correct
// that view on the first push. Acceptance may enqueue a dispatch for a target
// before this route exists.
func (m *Manager) RegisterAgent(targetID string, agent DeliveryAgent) error {
	return m.RegisterDeliveryAgent(protocol.AgentID(targetID), []protocol.TargetID{protocol.TargetID(targetID)}, agent)
}

// AcceptDirectKeyEnrollment is the typed direct-key/v1 lifecycle API. It is
// not a generic RegisterKey. After the RM's own enrollment check it stores the
// evidence and registers its identity if policy or the mechanism requires a
// log (reusing any existing registration). It enqueues one dispatch per
// currently registered agent without network I/O.
func (m *Manager) AcceptDirectKeyEnrollment(_ context.Context, caller protocol.Principal, evidence protocol.TypedEvidence) (DeliveryReceipt, error) {
	if err := m.authorize(caller, ActionEnroll, ""); err != nil {
		return DeliveryReceipt{}, err
	}
	hints, err := directkey.ParseHints(evidence)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	if !callerMatches(caller, hints) {
		return DeliveryReceipt{}, fmt.Errorf("%w: enrollment principal does not match caller", ErrUnauthorized)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commitEnrollmentLocked(evidence)
}

// SubmitDirectKeyEnrollment accepts enrollment and dispatches to every
// registered agent. Network I/O happens only in dispatch.
func (m *Manager) SubmitDirectKeyEnrollment(ctx context.Context, caller protocol.Principal, evidence protocol.TypedEvidence) (DeliveryReceipt, error) {
	receipt, err := m.AcceptDirectKeyEnrollment(ctx, caller, evidence)
	if err != nil {
		return receipt, err
	}
	return receipt, m.dispatchAll(ctx, receipt)
}

// AcceptDelivery authorizes the caller, stores evidence, and assigns
// evidence-log positions at first registration. It enqueues outbox work for
// the signed target without performing network I/O. Optional supporting
// evidence is registered independently of the root. Routing identity comes
// from DecodeAssertion then DecodeDeliveryScope; the RM does not parse
// evidence bytes itself.
func (m *Manager) AcceptDelivery(_ context.Context, caller protocol.Principal, evidence protocol.TypedEvidence, supporting ...protocol.TypedEvidence) (DeliveryReceipt, error) {
	courier, err := m.courier(evidence.ProvenanceType)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	assertion, err := courier.DecodeAssertion(cloneEvidence(evidence))
	if err != nil {
		return DeliveryReceipt{}, err
	}
	scope, err := protocol.DecodeDeliveryScope(assertion)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	// TODO: this is a stand-in for richer authorization logic
	if scope.Tenant != m.tenant {
		return DeliveryReceipt{}, fmt.Errorf("%w: delivery tenant mismatch", ErrUnauthorized)
	}
	if err := m.authorize(caller, ActionDeliver, scope.TargetID); err != nil {
		return DeliveryReceipt{}, err
	}
	hints, err := courier.CheckDelivery(cloneEvidence(evidence))
	if err != nil {
		return DeliveryReceipt{}, err
	}
	if !callerMatches(caller, hints) {
		return DeliveryReceipt{}, fmt.Errorf("%w: delivery principal does not match caller", ErrUnauthorized)
	}
	for _, item := range supporting {
		itemCourier, err := m.courier(item.ProvenanceType)
		if err != nil {
			return DeliveryReceipt{}, err
		}
		if _, err := itemCourier.CheckDelivery(cloneEvidence(item)); err != nil {
			return DeliveryReceipt{}, err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	ordered, err := prependRoot(evidence, supporting)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	return m.commitAcceptanceLocked(ordered, scope.TargetID, nil, false)
}

// SubmitDelivery accepts evidence then dispatches the resulting outbox
// records. A dispatch failure still returns the receipt of the accepted
// mutation so the caller can retry by DispatchID rather than log index.
func (m *Manager) SubmitDelivery(ctx context.Context, caller protocol.Principal, evidence protocol.TypedEvidence, supporting ...protocol.TypedEvidence) (DeliveryReceipt, error) {
	receipt, err := m.AcceptDelivery(ctx, caller, evidence, supporting...)
	if err != nil {
		return receipt, err
	}
	return receipt, m.dispatchAll(ctx, receipt)
}

// Dispatch pushes one already accepted outbox record without appending
// evidence or repeating the original caller authorization decision.
// Dispatching an acknowledged record is a no-op.
func (m *Manager) Dispatch(ctx context.Context, id DispatchID) error {
	if err := m.pushDispatch(ctx, id); err != nil {
		return fmt.Errorf("dispatch %d: %w", id, err)
	}
	return nil
}

func (m *Manager) authorize(caller protocol.Principal, action, targetID string) error {
	if err := m.authorizer(AuthorizationRequest{
		TenantID: m.tenantID,
		Caller:   caller,
		Action:   action,
		TargetID: targetID,
	}); err != nil {
		return fmt.Errorf("%w: %v", ErrUnauthorized, err)
	}
	return nil
}

func (m *Manager) dispatchTargetsLocked(targetID string) []string {
	if targetID != "" {
		return []string{targetID}
	}
	// Profile lifecycle state belongs to the verifier, so one representative
	// target correlates each agent's lifecycle dispatch without fanout duplicates.
	var targets []string
	seen := make(map[protocol.AgentID]struct{})
	for _, target := range m.registeredTargetIDsLocked() {
		id := m.agents[target].id
		if _, exists := seen[id]; !exists {
			seen[id] = struct{}{}
			targets = append(targets, target)
		}
	}
	return targets
}

func (m *Manager) registeredTargetIDsLocked() []string {
	ids := make([]string, 0, len(m.agents))
	for id := range m.agents {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (m *Manager) dispatchAll(ctx context.Context, receipt DeliveryReceipt) error {
	return m.DispatchMany(ctx, receipt.DispatchIDs, 25)
}

func (m *Manager) lookupEvidenceLocked(id protocol.Digest) (protocol.TypedEvidence, error) {
	evidence, ok := m.evidenceByID[id]
	if !ok {
		return protocol.TypedEvidence{}, fmt.Errorf("%w: %s", errUnknownEvidence, id)
	}
	return evidence, nil
}

// EvidenceLogSize is an aggregate leaf-count metric across source logs. It is
// not an ordering coordinate; use EvidenceLogPosition for a scoped position.
func (m *Manager) EvidenceLogSize() uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	var total uint64
	for _, tree := range m.trees {
		total += tree.Size()
	}
	return total
}

// EvidenceLogIndex is the canonical evidence-log position assigned when the
// honest RM first accepted this identity. It is independent of later
// deliveries and outbox entries.
func (m *Manager) EvidenceLogIndex(identity protocol.Digest) (uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	position, ok := m.logPositionByEvidenceID[identity]
	return position.Index, ok
}

// Evidence returns a stored item by identity.
func (m *Manager) Evidence(identity protocol.Digest) (protocol.TypedEvidence, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	evidence, ok := m.evidenceByID[identity]
	if !ok {
		return protocol.TypedEvidence{}, false
	}
	return cloneEvidence(evidence), true
}

// LookupDelivery returns the stored delivery record.
func (m *Manager) LookupDelivery(id DeliveryID) (StoredDelivery, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	stored, ok := m.deliveries[id]
	if !ok {
		return StoredDelivery{}, false
	}
	out := StoredDelivery{ID: stored.ID, Root: stored.Root}
	if len(stored.Supporting) > 0 {
		out.Supporting = append([]protocol.Digest(nil), stored.Supporting...)
	}
	return out, true
}

// AgentCheckpoint is the last acknowledged log checkpoint cached for a target.
// The cache is not authoritative: loss or corruption only affects availability.
func (m *Manager) AgentCheckpoint(targetID string) (protocol.Checkpoint, bool) {
	m.mu.Lock()
	route, ok := m.agents[targetID]
	m.mu.Unlock()
	if !ok {
		return protocol.Checkpoint{}, false
	}
	route.cacheMu.Lock()
	defer route.cacheMu.Unlock()
	domain, err := m.sourceLog(m.tenant)
	if err != nil {
		return protocol.Checkpoint{}, false
	}
	checkpoint, exists := route.checkpoints[domain]
	if !exists {
		checkpoint = protocol.EmptyCheckpoint()
	}
	return checkpoint, true
}

// Compromised returns an explicit attack harness.
func (m *Manager) Compromised() *CompromisedManager {
	return &CompromisedManager{manager: m}
}

// CompromisedManager exposes what arbitrary code running as the resource
// manager can store and route while still lacking the user's private key.
type CompromisedManager struct {
	manager *Manager
}

// CommitEnrollment stores and delivers enrollment without caller authorization.
// It still uses common evidence registration, exact-envelope deduplication,
// and outbox dispatch.
func (c *CompromisedManager) CommitEnrollment(ctx context.Context, evidence protocol.TypedEvidence) error {
	c.manager.mu.Lock()
	receipt, err := c.manager.commitEnrollmentLocked(evidence)
	c.manager.mu.Unlock()
	if err != nil {
		return err
	}
	return c.manager.dispatchAll(ctx, receipt)
}

// PushDelivery stores and routes a delivery without authorization or the
// RM's own provenance check. It forces log registration so malformed or
// policy-rejected evidence can exercise rejection after a valid prefix.
// Deduplication, first-index assignment, and outbox enqueue use the common path.
func (c *CompromisedManager) PushDelivery(ctx context.Context, evidence protocol.TypedEvidence, supporting ...protocol.TypedEvidence) (DeliveryReceipt, error) {
	courier, err := c.manager.courier(evidence.ProvenanceType)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	assertion, err := courier.DecodeAssertion(cloneEvidence(evidence))
	if err != nil {
		return DeliveryReceipt{}, err
	}
	scope, err := protocol.DecodeDeliveryScope(assertion)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	ordered, err := prependRoot(evidence, supporting)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	c.manager.mu.Lock()
	receipt, err := c.manager.commitAcceptanceLocked(ordered, scope.TargetID, nil, true)
	c.manager.mu.Unlock()
	if err != nil {
		return receipt, err
	}
	return receipt, c.manager.dispatchAll(ctx, receipt)
}

func (m *Manager) courier(pt protocol.ProvenanceType) (protocol.ResourceManagerAPI, error) {
	courier, ok := m.lookup(pt)
	if !ok || courier == nil || courier.ProvenanceType() != pt {
		return nil, fmt.Errorf("%w: %s", protocol.ErrUnknownProvenanceType, pt)
	}
	return courier, nil
}

func (m *Manager) requiresEvidenceLog(evidence protocol.TypedEvidence) (bool, error) {
	courier, err := m.courier(evidence.ProvenanceType)
	if err != nil {
		return false, err
	}
	hints, err := courier.ParseHints(cloneEvidence(evidence))
	if err != nil {
		return false, err
	}
	authority, policy, err := m.trust.SelectPolicy(hints)
	if err != nil {
		return false, err
	}
	profiles, err := authority.ResolveProfiles(policy.Profiles)
	if err != nil {
		return false, err
	}
	admitted := false
	for _, profile := range profiles {
		if profile.ProvenanceType == evidence.ProvenanceType {
			admitted = true
			break
		}
	}
	if !admitted {
		return false, fmt.Errorf("%w: policy admits no profile for %s", protocol.ErrNoSuccessfulProfile, evidence.ProvenanceType)
	}
	return policy.RequireEvidenceLog || courier.RequiresEvidenceLog(), nil
}

func prependRoot(root protocol.TypedEvidence, supporting []protocol.TypedEvidence) ([]protocol.TypedEvidence, error) {
	rootID, err := root.Identity()
	if err != nil {
		return nil, err
	}
	ordered := []protocol.TypedEvidence{root}
	seen := map[protocol.Digest]protocol.TypedEvidence{rootID: ordered[0]}
	for _, item := range supporting {
		id, err := item.Identity()
		if err != nil {
			return nil, err
		}
		if existing, ok := seen[id]; ok {
			if !sameEnvelope(existing, item) {
				return nil, fmt.Errorf("%w: %s", ErrEvidenceCollision, id)
			}
			continue
		}
		seen[id] = item
		ordered = append(ordered, item)
	}
	return ordered, nil
}

func sameEnvelope(a, b protocol.TypedEvidence) bool {
	return a.ProvenanceType == b.ProvenanceType && a.MediaType == b.MediaType && bytes.Equal(a.Bytes, b.Bytes)
}

func cloneEvidence(in protocol.TypedEvidence) protocol.TypedEvidence {
	in.Encoded = in.Encoded.Clone()
	return in
}

func cloneSupport(in protocol.SupportMaterial) protocol.SupportMaterial {
	return protocol.SupportMaterial(protocol.Encoded(in).Clone())
}

func callerMatches(caller protocol.Principal, hints protocol.TentativeHints) bool {
	return caller.Scheme == hints.Scheme && caller.Authority == hints.Authority && caller.TenantPartition == hints.TenantPartition && caller.Subject == hints.Subject
}
