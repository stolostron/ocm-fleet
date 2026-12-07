package resourcemanager

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"sync"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

const maxAssemblyStatements = 256

// DeliveryAssembly pins committed local log prefixes and native prepared
// sessions across bounded target batches. Close releases those sessions. Next
// is called serially; sends for distinct agents may run concurrently.
type DeliveryAssembly struct {
	mu         sync.Mutex
	manager    *Manager
	work       []assemblyWork
	cursor     int
	evidence   map[protocol.EvidenceRef]protocol.TypedEvidence
	positions  map[protocol.EvidenceRef]protocol.LogPosition
	logs       map[protocol.LogDomainID]assemblyLog
	profiles   map[protocol.ProvenanceType]protocol.SupportAssemblySession
	closed     bool
	inclusions map[protocol.EvidenceRef]protocol.EvidenceLogInclusion
}

type assemblyWork struct {
	dispatch   DispatchID
	target     protocol.TargetID
	route      *agentRoute
	root       protocol.EvidenceRef
	supporting []protocol.EvidenceRef
}

type assemblyLog struct {
	tree       *merklelog.Tree
	checkpoint protocol.Checkpoint
}

// PreparedDelivery is one agent's self-contained package and correlated outbox
// work. Failure affects this recipient only. Send drives any bounded state-only
// catch-up pages before requesting acceptance of the target operations.
type PreparedDelivery struct {
	Agent     protocol.AgentID
	Package   protocol.AgentPackage
	Failure   error
	work      []assemblyWork
	route     *agentRoute
	moreState bool
	version   uint64
}

// BeginDeliveryAssembly captures short immutable read views, then releases the
// manager mutation lock before native parsing and proof generation. It never
// contacts an agent or producer. The caller selects a ready cohort rather than
// waiting for the entire fleet.
func (m *Manager) BeginDeliveryAssembly(ctx context.Context, ids []DispatchID) (*DeliveryAssembly, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	assembly := &DeliveryAssembly{manager: m, evidence: make(map[protocol.EvidenceRef]protocol.TypedEvidence), positions: make(map[protocol.EvidenceRef]protocol.LogPosition), logs: make(map[protocol.LogDomainID]assemblyLog), profiles: make(map[protocol.ProvenanceType]protocol.SupportAssemblySession), inclusions: make(map[protocol.EvidenceRef]protocol.EvidenceLogInclusion)}
	m.mu.Lock()
	seen := make(map[DispatchID]struct{}, len(ids))
	for _, id := range ids {
		if _, duplicate := seen[id]; duplicate {
			m.mu.Unlock()
			return nil, errors.New("duplicate dispatch in assembly request")
		}
		seen[id] = struct{}{}
		dispatch, exists := m.dispatches[id]
		if !exists {
			m.mu.Unlock()
			return nil, ErrUnknownDispatch
		}
		if dispatch.State == dispatchAcknowledged {
			continue
		}
		route := m.agents[dispatch.TargetID]
		if route == nil {
			m.mu.Unlock()
			return nil, fmt.Errorf("%w for target %q", ErrAgentUnavailable, dispatch.TargetID)
		}
		stored := m.deliveries[dispatch.DeliveryID]
		work := assemblyWork{dispatch: id, target: protocol.TargetID(dispatch.TargetID), route: route, root: protocol.EvidenceRef(stored.Root)}
		refs := append([]protocol.Digest{stored.Root}, stored.Supporting...)
		for i, ref := range refs {
			evidence, err := m.lookupEvidenceLocked(ref)
			if err != nil {
				m.mu.Unlock()
				return nil, err
			}
			assembly.evidence[protocol.EvidenceRef(ref)] = evidence
			if i > 0 {
				work.supporting = append(work.supporting, protocol.EvidenceRef(ref))
			}
			if position, registered := m.logPositionByEvidenceID[ref]; registered {
				assembly.positions[protocol.EvidenceRef(ref)] = position
				if _, captured := assembly.logs[position.Domain]; !captured {
					tree := m.trees[position.Domain]
					checkpoint, err := checkpointAt(tree, tree.Size())
					if err != nil {
						m.mu.Unlock()
						return nil, err
					}
					assembly.logs[position.Domain] = assemblyLog{tree: tree, checkpoint: checkpoint}
				}
			}
		}
		assembly.work = append(assembly.work, work)
	}
	trust := m.trust.Clone()
	m.mu.Unlock()
	sort.Slice(assembly.work, func(i, j int) bool {
		a, b := assembly.work[i], assembly.work[j]
		if a.route.id != b.route.id {
			return a.route.id < b.route.id
		}
		if a.target != b.target {
			return a.target < b.target
		}
		return a.dispatch < b.dispatch
	})
	byType := make(map[protocol.ProvenanceType][]protocol.TypedEvidence)
	for _, evidence := range assembly.evidence {
		byType[evidence.ProvenanceType] = append(byType[evidence.ProvenanceType], cloneEvidence(evidence))
	}
	logs := assembly.logCheckpoints()
	for kind, evidence := range byType {
		profile, err := m.courier(kind)
		if err != nil {
			assembly.Close()
			return nil, err
		}
		session, err := profile.BeginSupportAssembly(ctx, protocol.SupportAssemblyRequest{Evidence: evidence, Trust: trust.Clone(), Logs: slices.Clone(logs)})
		if err != nil {
			assembly.Close()
			return nil, err
		}
		if session == nil {
			assembly.Close()
			return nil, errors.New("profile returned no assembly session")
		}
		assembly.profiles[kind] = session
	}
	return assembly, nil
}

// Next fills agents in order under a distinct-target count budget. A secondary
// operation/statement limit can shorten a batch. Prepared native sessions survive
// this boundary, including when one agent spans several batches.
func (a *DeliveryAssembly) Next(ctx context.Context, maxTargets int) ([]PreparedDelivery, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil, errors.New("delivery assembly is closed")
	}
	if maxTargets <= 0 || maxTargets > 256 {
		return nil, errors.New("target budget must be between 1 and 256")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if a.cursor == len(a.work) {
		return nil, nil
	}
	start := a.cursor
	count := 0
	var previous protocol.TargetID
	var agent protocol.AgentID
	statements := make(map[protocol.EvidenceRef]struct{})
	evidenceBytes := 0
	for a.cursor < len(a.work) && a.cursor-start < 256 {
		work := a.work[a.cursor]
		if agent != work.route.id {
			agent, statements, evidenceBytes = work.route.id, make(map[protocol.EvidenceRef]struct{}), 0
		}
		added := make(map[protocol.EvidenceRef]struct{})
		additionalBytes := 0
		for _, ref := range append([]protocol.EvidenceRef{work.root}, work.supporting...) {
			if _, known := statements[ref]; known {
				continue
			}
			if _, repeated := added[ref]; repeated {
				continue
			}
			added[ref] = struct{}{}
			evidence := a.evidence[ref]
			additionalBytes += len(evidence.Bytes) + len(evidence.MediaType) + len(evidence.ProvenanceType)
		}
		if len(statements) > 0 && (len(statements)+len(added) > maxAssemblyStatements || evidenceBytes+additionalBytes > 16<<20) {
			break
		}
		if work.target != previous {
			if count == maxTargets {
				break
			}
			count++
			previous = work.target
		}
		for ref := range added {
			statements[ref] = struct{}{}
		}
		evidenceBytes += additionalBytes
		a.cursor++
	}
	return a.prepare(ctx, a.work[start:a.cursor])
}

// Close discards reconstructable preparation without changing authoritative
// evidence, outbox records, or verifier state. It is safe to call repeatedly.
func (a *DeliveryAssembly) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	for _, session := range a.profiles {
		session.Close()
	}
	a.profiles = nil
	a.closed = true
}

func (a *DeliveryAssembly) logCheckpoints() []protocol.LogCheckpoint {
	logs := make([]protocol.LogCheckpoint, 0, len(a.logs))
	for domain, snapshot := range a.logs {
		logs = append(logs, protocol.LogCheckpoint{Domain: domain, Checkpoint: snapshot.checkpoint})
	}
	sort.Slice(logs, func(i, j int) bool { return logKey(logs[i].Domain) < logKey(logs[j].Domain) })
	return logs
}

func logKey(domain protocol.LogDomainID) string {
	encoded, _ := protocol.MarshalCanonical(domain)
	return string(encoded)
}

type recipientMaterial struct {
	work          []assemblyWork
	route         *agentRoute
	shared        map[protocol.EvidenceRef]protocol.SupportMaterial
	support       map[protocol.EvidenceRef]protocol.SupportMaterial
	required      map[protocol.EvidenceRef]struct{}
	stateRequired map[protocol.EvidenceRef]struct{}
	profileStates []protocol.ProfileStateID
	updates       []protocol.ProfileStateUpdate
	moreState     bool
	failure       error
	version       uint64
}

func (a *DeliveryAssembly) prepare(ctx context.Context, work []assemblyWork) ([]PreparedDelivery, error) {
	groups := make(map[protocol.AgentID]*recipientMaterial)
	shared := make(map[protocol.EvidenceRef]protocol.SupportMaterial)
	var order []protocol.AgentID
	for _, item := range work {
		group := groups[item.route.id]
		if group == nil {
			group = &recipientMaterial{route: item.route, shared: shared, support: make(map[protocol.EvidenceRef]protocol.SupportMaterial), required: make(map[protocol.EvidenceRef]struct{}), stateRequired: make(map[protocol.EvidenceRef]struct{})}
			groups[item.route.id] = group
			order = append(order, item.route.id)
		}
		group.work = append(group.work, item)
		group.required[item.root] = struct{}{}
		for _, ref := range item.supporting {
			group.required[ref] = struct{}{}
		}
	}
	var kinds []protocol.ProvenanceType
	for kind := range a.profiles {
		kinds = append(kinds, kind)
	}
	slices.Sort(kinds)
	for _, kind := range kinds {
		var recipients []protocol.AssemblyRecipient
		for _, id := range order {
			group := groups[id]
			proofBytes := 0
			for _, update := range group.updates {
				proofBytes += len(update.Proof.Bytes)
			}
			recipient := protocol.AssemblyRecipient{Agent: id, Limits: protocol.AssemblyLimits{MaxStatements: maxAssemblyStatements - len(group.stateRequired), MaxStateUpdates: min(128, maxAssemblyStatements-len(group.updates)), MaxProofBytes: min(8<<20, (16<<20)-proofBytes)}}
			targets := make(map[protocol.TargetID]struct{})
			for _, item := range group.work {
				if _, seen := targets[item.target]; !seen {
					targets[item.target] = struct{}{}
					recipient.Targets = append(recipient.Targets, item.target)
				}
			}
			for ref := range group.required {
				if evidence := a.evidence[ref]; evidence.ProvenanceType == kind {
					recipient.Evidence = append(recipient.Evidence, ref)
				}
			}
			slices.Sort(recipient.Evidence)
			if len(recipient.Evidence) > 0 {
				recipients = append(recipients, recipient)
			}
		}
		if len(recipients) == 0 {
			continue
		}
		result, err := a.profiles[kind].Assemble(ctx, recipients)
		if err != nil {
			for _, recipient := range recipients {
				groups[recipient.Agent].failure = err
			}
			continue
		}
		if len(result.Shared) > len(a.evidence)+maxAssemblyStatements || len(result.Agents) > len(recipients) {
			return nil, errors.New("profile assembly result exceeds bounds")
		}
		seenShared := make(map[protocol.EvidenceRef]struct{})
		for _, support := range result.Shared {
			if _, duplicate := seenShared[support.Evidence]; duplicate {
				return nil, errors.New("duplicate shared support value")
			}
			seenShared[support.Evidence] = struct{}{}
			if err := a.loadEvidence(support.Evidence, kind); err != nil {
				return nil, err
			}
			if len(support.Support.Bytes) > 1<<20 || len(support.Support.MediaType) > 256 {
				return nil, errors.New("assembled support exceeds bounds")
			}
			shared[support.Evidence] = cloneSupport(support.Support)
		}
		requested := make(map[protocol.AgentID]protocol.AssemblyLimits, len(recipients))
		for _, recipient := range recipients {
			requested[recipient.Agent] = recipient.Limits
		}
		seen := make(map[protocol.AgentID]struct{})
		for _, native := range result.Agents {
			limits, requestedAgent := requested[native.Agent]
			if !requestedAgent {
				return nil, errors.New("profile returned material for an unrequested agent")
			}
			group := groups[native.Agent]
			if _, duplicate := seen[native.Agent]; duplicate {
				return nil, errors.New("duplicate per-agent native result")
			}
			seen[native.Agent] = struct{}{}
			if native.Failure != nil {
				if err := native.Failure.Validate(); err != nil {
					return nil, err
				}
				copy := *native.Failure
				group.failure = &copy
				continue
			}
			if len(native.Support) > maxAssemblyStatements || len(native.RequiredEvidence) > limits.MaxStatements || len(native.Updates) > limits.MaxStateUpdates || len(native.ProfileStates) > protocol.MaxProfileStateScopes-len(group.profileStates) {
				return nil, errors.New("native recipient result exceeds bounds")
			}
			states := make(map[protocol.ProfileStateID]struct{})
			for _, state := range native.ProfileStates {
				if err := state.Validate(); err != nil {
					return nil, err
				}
				if state.ProvenanceType != kind {
					return nil, errors.New("native recovery scope belongs to another profile")
				}
				if _, duplicate := states[state]; duplicate {
					return nil, errors.New("duplicate native recovery scope")
				}
				states[state] = struct{}{}
				group.profileStates = append(group.profileStates, state)
			}
			seenSupport := make(map[protocol.EvidenceRef]struct{})
			for _, support := range native.Support {
				if _, duplicate := seenSupport[support.Evidence]; duplicate {
					return nil, errors.New("duplicate per-agent support value")
				}
				seenSupport[support.Evidence] = struct{}{}
				if err := a.loadEvidence(support.Evidence, kind); err != nil {
					return nil, err
				}
				if len(support.Support.Bytes) > 1<<20 || len(support.Support.MediaType) > 256 {
					return nil, errors.New("native support exceeds bounds")
				}
				group.support[support.Evidence] = cloneSupport(support.Support)
			}
			for _, ref := range native.RequiredEvidence {
				if err := a.loadEvidence(ref, kind); err != nil {
					return nil, err
				}
				group.required[ref] = struct{}{}
				group.stateRequired[ref] = struct{}{}
			}
			proofBytes := 0
			for _, update := range native.Updates {
				if err := update.Validate(); err != nil {
					return nil, err
				}
				if update.From.ProvenanceType() != kind {
					return nil, errors.New("native update belongs to another profile")
				}
				if err := a.loadEvidence(update.Statement, kind); err != nil {
					return nil, err
				}
				group.required[update.Statement] = struct{}{}
				group.stateRequired[update.Statement] = struct{}{}
				proofBytes += len(update.Proof.Bytes)
				group.updates = append(group.updates, update.Clone())
			}
			if len(group.stateRequired) > maxAssemblyStatements || proofBytes > limits.MaxProofBytes {
				return nil, errors.New("native state page exceeds its work budget")
			}
			if native.MoreState && len(group.updates) == 0 {
				return nil, errors.New("catch-up continuation made no progress")
			}
			group.moreState = group.moreState || native.MoreState
		}
	}
	prepared := make([]PreparedDelivery, 0, len(order))
	for _, id := range order {
		group := groups[id]
		item := PreparedDelivery{Agent: id, work: group.work, route: group.route, Failure: group.failure}
		if item.Failure == nil {
			item.Package, item.Failure = a.packageFor(group)
			item.version = group.version
			item.moreState = group.moreState
		}
		prepared = append(prepared, item)
	}
	return prepared, nil
}

func (a *DeliveryAssembly) loadEvidence(ref protocol.EvidenceRef, kind protocol.ProvenanceType) error {
	if evidence, loaded := a.evidence[ref]; loaded {
		if evidence.ProvenanceType != kind {
			return errors.New("native support references another provenance type")
		}
		return nil
	}
	a.manager.mu.Lock()
	evidence, err := a.manager.lookupEvidenceLocked(protocol.Digest(ref))
	position, registered := a.manager.logPositionByEvidenceID[protocol.Digest(ref)]
	a.manager.mu.Unlock()
	if err != nil {
		return err
	}
	if evidence.ProvenanceType != kind {
		return errors.New("native required evidence belongs to another profile")
	}
	if registered {
		snapshot, pinned := a.logs[position.Domain]
		if !pinned || position.Index >= snapshot.checkpoint.Size {
			return errors.New("native required evidence is outside the committed read view")
		}
		a.positions[ref] = position
	}
	a.evidence[ref] = evidence
	return nil
}

func (a *DeliveryAssembly) packageFor(group *recipientMaterial) (protocol.AgentPackage, error) {
	group.route.cacheMu.Lock()
	defer group.route.cacheMu.Unlock()
	group.version = group.route.version
	required := group.required
	if (group.moreState || len(required) > maxAssemblyStatements) && len(group.updates) > 0 {
		group.moreState, required = true, group.stateRequired
	}
	if len(required) > maxAssemblyStatements {
		return protocol.AgentPackage{}, errors.New("agent statement catalog exceeds bounds")
	}
	group.route.nextAttempt++
	pkg := protocol.AgentPackage{Attempt: group.route.nextAttempt, ProfileUpdates: group.updates, ProfileStates: slices.Clone(group.profileStates)}
	if _, err := pkg.StateScopes(); err != nil {
		return protocol.AgentPackage{}, err
	}
	refs := make([]protocol.EvidenceRef, 0, len(required))
	for ref := range required {
		refs = append(refs, ref)
	}
	slices.Sort(refs)
	domains := make(map[protocol.LogDomainID]struct{})
	evidenceBytes, supportBytes := 0, 0
	for _, ref := range refs {
		support, assembled := group.support[ref]
		if !assembled {
			support, assembled = group.shared[ref]
		}
		if !assembled {
			return protocol.AgentPackage{}, fmt.Errorf("profile omitted complete support for %s", ref)
		}
		evidence := a.evidence[ref]
		itemEvidenceBytes := len(evidence.Bytes) + len(evidence.ProvenanceType) + len(evidence.MediaType)
		itemSupportBytes := len(support.Bytes) + len(support.MediaType)
		if itemEvidenceBytes > 1<<20 || itemSupportBytes > 1<<20 || itemEvidenceBytes > (16<<20)-evidenceBytes || itemSupportBytes > (16<<20)-supportBytes {
			return protocol.AgentPackage{}, errors.New("assembled evidence or support catalog exceeds byte budget")
		}
		evidenceBytes += itemEvidenceBytes
		supportBytes += itemSupportBytes
		// A transport packet owns its buffers. Proof preparation and immutable
		// repository reads are shared, but a receiver cannot mutate those stores
		// through the in-process interface used to model this RPC.
		item := protocol.Item{SignedStatement: protocol.SignedStatement{Evidence: cloneEvidence(evidence), Support: cloneSupport(support)}}
		if position, registered := a.positions[ref]; registered {
			snapshot := a.logs[position.Domain]
			inclusion, cached := a.inclusions[ref]
			if !cached {
				proof, err := snapshot.tree.InclusionProof(position.Index, snapshot.checkpoint.Size)
				if err != nil {
					return protocol.AgentPackage{}, err
				}
				inclusion = protocol.EvidenceLogInclusion{Domain: position.Domain, Index: position.Index, InclusionProof: protocol.EncodeProof(proof)}
				a.inclusions[ref] = inclusion
			}
			inclusion.InclusionProof = slices.Clone(inclusion.InclusionProof)
			item.EvidenceLog = &inclusion
			domains[position.Domain] = struct{}{}
		}
		pkg.Statements = append(pkg.Statements, item)
	}
	if len(domains) > 64 {
		return protocol.AgentPackage{}, errors.New("assembled log namespace count exceeds bounds")
	}
	// Send holds this route's lock while refreshing. Next snapshots it here;
	// callers do not run Next concurrently with sends on the same assembly.
	for domain := range domains {
		snapshot := a.logs[domain]
		from, known := group.route.checkpoints[domain]
		if !known {
			from = protocol.EmptyCheckpoint()
		}
		if from.Size > snapshot.checkpoint.Size {
			return protocol.AgentPackage{}, protocol.ErrAssemblyViewStale
		}
		actual, err := checkpointAt(snapshot.tree, from.Size)
		if err != nil || actual != from {
			return protocol.AgentPackage{}, errors.New("cached agent checkpoint is outside retained branch")
		}
		proof, err := snapshot.tree.ConsistencyProof(from.Size, snapshot.checkpoint.Size)
		if err != nil {
			return protocol.AgentPackage{}, err
		}
		pkg.EvidenceLogs = append(pkg.EvidenceLogs, protocol.EvidenceLogUpdate{Domain: domain, From: from, Checkpoint: snapshot.checkpoint, ConsistencyProof: protocol.EncodeProof(proof)})
	}
	sort.Slice(pkg.EvidenceLogs, func(i, j int) bool { return logKey(pkg.EvidenceLogs[i].Domain) < logKey(pkg.EvidenceLogs[j].Domain) })
	if !group.moreState {
		for _, work := range group.work {
			pkg.Deliveries = append(pkg.Deliveries, protocol.TargetDelivery{ID: protocol.DeliveryRef(strconv.FormatUint(uint64(work.dispatch), 10)), Target: work.target, Root: work.root, Supporting: slices.Clone(work.supporting)})
		}
	}
	return pkg, nil
}

func checkpointAt(tree *merklelog.Tree, size uint64) (protocol.Checkpoint, error) {
	root, err := tree.RootAt(size)
	if err != nil {
		return protocol.Checkpoint{}, err
	}
	return protocol.NewCheckpoint(size, root)
}
