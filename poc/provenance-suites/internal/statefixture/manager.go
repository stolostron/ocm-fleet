package statefixture

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

var _ protocol.ResourceManagerAPI = (*Manager)(nil)

// Manager builds a native introduction stream entirely from RM-local state.
// It has no producer or verifier reference and cannot query either role.
type Manager struct {
	mu                         sync.Mutex
	direct                     *directkey.Manager
	domain                     protocol.LogDomainID
	scope                      protocol.ProfileStateScope
	tree                       *merklelog.Tree
	records                    []introduction
	index                      map[protocol.EvidenceRef]uint64
	acknowledged               map[protocol.AgentID]protocol.Checkpoint
	pageSize                   int
	begins, assemblies, closes int
}

func NewManager(domain protocol.LogDomainID, lineage string, pageSize int) (*Manager, error) {
	if err := domain.Validate(); err != nil {
		return nil, err
	}
	scope := protocol.ProfileStateScope{Source: domain.Tenant, Lineage: lineage}
	if err := scope.Validate(); err != nil {
		return nil, err
	}
	if pageSize < 1 {
		return nil, fmt.Errorf("positive native page size is required")
	}
	return &Manager{direct: directkey.NewManager(), domain: domain, scope: scope, tree: merklelog.New(), index: make(map[protocol.EvidenceRef]uint64), acknowledged: make(map[protocol.AgentID]protocol.Checkpoint), pageSize: pageSize}, nil
}

func (*Manager) ProvenanceType() protocol.ProvenanceType { return ProvenanceType }
func (*Manager) RequiresEvidenceLog() bool               { return true }
func (*Manager) ParseHints(evidence protocol.TypedEvidence) (protocol.TentativeHints, error) {
	return parseHints(evidence)
}

func (m *Manager) CheckDelivery(evidence protocol.TypedEvidence) (protocol.TentativeHints, error) {
	direct, err := asDirect(evidence)
	if err != nil {
		return protocol.TentativeHints{}, err
	}
	return m.direct.CheckDelivery(direct)
}

func (m *Manager) DecodeAssertion(evidence protocol.TypedEvidence) (protocol.TypedAssertion, error) {
	direct, err := asDirect(evidence)
	if err != nil {
		return protocol.TypedAssertion{}, err
	}
	return m.direct.DecodeAssertion(direct)
}

// PrepareEnrollment is invoked by a test's typed admission handler inside the
// common registration unit of work. The assigned canonical occurrence is known
// before native event construction; preparation itself changes no state.
func (m *Manager) PrepareEnrollment(evidence protocol.TypedEvidence, registration protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
	direct, err := asDirect(evidence)
	if err != nil {
		return nil, err
	}
	transition, err := m.direct.PrepareEnrollment(direct)
	if err != nil {
		return nil, err
	}
	return m.prepareIntroduction(evidence, registration, &transition)
}

// PrepareUnverifiedEnrollment models a compromised RM introducing structurally
// committed bad evidence. Target verification still uses real signature checks.
func (m *Manager) PrepareUnverifiedEnrollment(evidence protocol.TypedEvidence, registration protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
	return m.prepareIntroduction(evidence, registration, nil)
}

func (m *Manager) BeginSupportAssembly(ctx context.Context, request protocol.SupportAssemblyRequest) (protocol.SupportAssemblySession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var log protocol.Checkpoint
	found := false
	for _, known := range request.Logs {
		if known.Domain == m.domain {
			log, found = known.Checkpoint, true
		}
	}
	if !found {
		return nil, fmt.Errorf("native assembly requires a committed source-log view")
	}
	end := uint64(0)
	for _, record := range m.records {
		if record.Position.Domain != m.domain || record.Position.Index >= log.Size {
			break
		}
		end++
	}
	session := &supportSession{manager: m, support: make(map[protocol.EvidenceRef]protocol.SupportMaterial), end: end}
	for _, evidence := range request.Evidence {
		if _, err := asDirect(evidence); err != nil {
			return nil, err
		}
		ref, err := evidence.Reference()
		if err != nil {
			return nil, err
		}
		session.support[ref] = protocol.SupportMaterial{MediaType: evidence.MediaType}
	}
	head, err := treeCheckpoint(m.tree, end)
	if err != nil {
		return nil, err
	}
	for i := uint64(0); i < end; i++ {
		fromHead, err := treeCheckpoint(m.tree, i)
		if err != nil {
			return nil, err
		}
		toHead, err := treeCheckpoint(m.tree, i+1)
		if err != nil {
			return nil, err
		}
		from, err := checkpoint(m.domain, m.scope, fromHead)
		if err != nil {
			return nil, err
		}
		to, err := checkpoint(m.domain, m.scope, toHead)
		if err != nil {
			return nil, err
		}
		proof, err := m.proofLocked(i, i+1, i)
		if err != nil {
			return nil, err
		}
		encoded, err := protocol.MarshalCanonical(proof)
		if err != nil {
			return nil, err
		}
		session.updates = append(session.updates, protocol.ProfileStateUpdate{From: from, To: to, Statement: m.records[i].Evidence, Proof: protocol.StateUpdateProof{MediaType: proofFormat, Bytes: encoded}})
		memberProof, err := m.proofLocked(i, end, 0)
		if err != nil {
			return nil, err
		}
		memberProof.Consistency = nil
		encoded, err = protocol.MarshalCanonical(membership{Head: head, Proof: memberProof})
		if err != nil {
			return nil, err
		}
		session.support[m.records[i].Evidence] = protocol.SupportMaterial{MediaType: supportFormat, Bytes: encoded}
	}
	m.begins++
	return session, nil
}

func (m *Manager) ObserveDelivery(ctx context.Context, feedback protocol.DeliveryFeedback) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if feedback.Attempt != feedback.Outcome.Attempt {
		return fmt.Errorf("native feedback attempt mismatch")
	}
	var candidate *protocol.ProfileCheckpoint
	if feedback.Outcome.State.Complete && len(feedback.Planned) > 0 {
		value := feedback.Planned[len(feedback.Planned)-1].To
		candidate = &value
	}
	for _, reported := range feedback.Outcome.Progress.Profiles {
		if reported.ProvenanceType() == ProvenanceType && reported.Scope() == m.scope {
			value := reported
			candidate = &value
		}
	}
	if candidate == nil {
		return nil
	}
	native, err := DecodeCheckpoint(*candidate)
	if err != nil {
		return err
	}
	if native.Log != m.domain || candidate.Scope() != m.scope {
		return fmt.Errorf("reported native scope mismatch")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	expected, err := treeCheckpoint(m.tree, native.Head.Size)
	if err != nil || expected != native.Head {
		return fmt.Errorf("reported native cursor is not on the retained branch")
	}
	previous := m.agentHeadLocked(feedback.Agent)
	if native.Head.Size >= previous.Size {
		m.acknowledged[feedback.Agent] = native.Head
	}
	return nil
}

func (m *Manager) AgentHead(agent protocol.AgentID) protocol.Checkpoint {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentHeadLocked(agent)
}
func (m *Manager) PreparationCounts() (int, int, int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.begins, m.assemblies, m.closes
}

func (m *Manager) prepareIntroduction(evidence protocol.TypedEvidence, registration protocol.EvidenceRegistration, transition *directkey.EnrollmentTransition) (protocol.PreparedLifecycleMutation, error) {
	ref, err := evidence.Reference()
	if err != nil {
		return nil, err
	}
	leaf, err := protocol.LeafHash(protocol.Digest(ref))
	if err != nil {
		return nil, err
	}
	leafDigest, _ := protocol.EncodeDigest(leaf)
	if registration.Evidence != ref || registration.Position == nil || registration.Position.Domain != m.domain || registration.LeafHash != leafDigest {
		return nil, fmt.Errorf("native admission requires the exact canonical source registration")
	}
	hints, err := parseHints(evidence)
	if err != nil {
		return nil, err
	}
	if hints.Assertion.PredicateType != directkey.PredicateTypeEnrollmentV1 {
		return nil, protocol.ErrUnknownPredicateType
	}
	record := introduction{Evidence: ref, Position: *registration.Position, LeafHash: leafDigest, Principal: protocol.Principal{Scheme: hints.Scheme, Authority: hints.Authority, TenantPartition: hints.TenantPartition, Subject: hints.Subject}}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.index[ref]; exists {
		return commitMutation(func() {}), nil
	}
	nativeEvidence, err := recordEvidence(record)
	if err != nil {
		return nil, err
	}
	identity, err := nativeEvidence.Identity()
	if err != nil {
		return nil, err
	}
	nativeLeaf, err := protocol.LeafHash(identity)
	if err != nil {
		return nil, err
	}
	pending, err := m.tree.BeginAppendHash(nativeLeaf)
	if err != nil {
		return nil, err
	}
	return commitMutation(func() {
		m.mu.Lock()
		defer m.mu.Unlock()
		// The common RM unit of work serializes every native writer between
		// prepare and commit. Violating it is a test-fixture programming error.
		if err := pending.Commit(); err != nil {
			panic(err)
		}
		m.index[ref] = uint64(len(m.records))
		m.records = append(m.records, record)
		if transition != nil {
			m.direct.CommitEnrollment(*transition)
		}
	}), nil
}

func (m *Manager) proofLocked(index, size, from uint64) (introductionProof, error) {
	inclusion, err := m.tree.InclusionProof(index, size)
	if err != nil {
		return introductionProof{}, err
	}
	consistency, err := m.tree.ConsistencyProof(from, size)
	if err != nil {
		return introductionProof{}, err
	}
	inclusionDigests, err := encodedProof(inclusion)
	if err != nil {
		return introductionProof{}, err
	}
	consistencyDigests, err := encodedProof(consistency)
	return introductionProof{Record: m.records[index], Index: index, Inclusion: inclusionDigests, Consistency: consistencyDigests}, err
}

func (m *Manager) agentHeadLocked(agent protocol.AgentID) protocol.Checkpoint {
	if head, exists := m.acknowledged[agent]; exists {
		return head
	}
	return protocol.EmptyCheckpoint()
}

type commitMutation func()

func (commit commitMutation) Commit() { commit() }

type supportSession struct {
	manager *Manager
	end     uint64
	updates []protocol.ProfileStateUpdate
	support map[protocol.EvidenceRef]protocol.SupportMaterial
	closed  bool
}

func (s *supportSession) Assemble(ctx context.Context, recipients []protocol.AssemblyRecipient) (protocol.SupportAssemblyResult, error) {
	if err := ctx.Err(); err != nil {
		return protocol.SupportAssemblyResult{}, err
	}
	if s.closed {
		return protocol.SupportAssemblyResult{}, fmt.Errorf("native assembly session is closed")
	}
	s.manager.mu.Lock()
	defer s.manager.mu.Unlock()
	s.manager.assemblies++
	var result protocol.SupportAssemblyResult
	shared := make(map[protocol.EvidenceRef]struct{})
	for _, recipient := range recipients {
		agent := protocol.AgentSupport{Agent: recipient.Agent, ProfileStates: []protocol.ProfileStateID{{ProvenanceType: ProvenanceType, Scope: s.manager.scope}}}
		start := s.manager.agentHeadLocked(recipient.Agent)
		if start.Size > s.end {
			agent.Failure = protocol.NewFailure(protocol.FailureStale, protocol.ErrAssemblyViewStale.Error(), protocol.ErrAssemblyViewStale)
			result.Agents = append(result.Agents, agent)
			continue
		}
		for _, ref := range recipient.Evidence {
			shared[ref] = struct{}{}
		}
		limit := min(s.manager.pageSize, recipient.Limits.MaxStateUpdates)
		known := make(map[protocol.EvidenceRef]struct{})
		proofBytes := 0
		cursor := start.Size
		for cursor < s.end && len(agent.Updates) < limit {
			update := s.updates[cursor]
			_, alreadyIncluded := known[update.Statement]
			if (!alreadyIncluded && len(known) == recipient.Limits.MaxStatements) || len(update.Proof.Bytes) > recipient.Limits.MaxProofBytes-proofBytes {
				break
			}
			known[update.Statement] = struct{}{}
			proofBytes += len(update.Proof.Bytes)
			agent.Updates = append(agent.Updates, update.Clone())
			agent.RequiredEvidence = append(agent.RequiredEvidence, update.Statement)
			shared[update.Statement] = struct{}{}
			cursor++
		}
		agent.MoreState = cursor < s.end
		if agent.MoreState && len(agent.Updates) == 0 && limit > 0 && recipient.Limits.MaxStatements > 0 && recipient.Limits.MaxProofBytes > 0 {
			return protocol.SupportAssemblyResult{}, fmt.Errorf("no native introduction fits the supplied page budget")
		}
		result.Agents = append(result.Agents, agent)
	}
	var refs []protocol.EvidenceRef
	for ref := range shared {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	for _, ref := range refs {
		support, exists := s.support[ref]
		if !exists {
			return protocol.SupportAssemblyResult{}, fmt.Errorf("native assembly requested unknown signing evidence")
		}
		result.Shared = append(result.Shared, protocol.EvidenceSupport{Evidence: ref, Support: protocol.SupportMaterial(protocol.Encoded(support).Clone())})
	}
	return result, nil
}

func (s *supportSession) Close() {
	if s.closed {
		return
	}
	s.manager.mu.Lock()
	s.manager.closes++
	s.manager.mu.Unlock()
	s.support, s.updates, s.closed = nil, nil, true
}
