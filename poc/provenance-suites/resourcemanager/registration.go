package resourcemanager

import (
	"context"
	"errors"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/merklelog"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// LifecyclePreparation is a trusted RM-local lifecycle transaction participant.
// It receives registration facts before constructing its event/history/map
// update. Preparation must not mutate retained state or perform external I/O.
type LifecyclePreparation func(protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error)

// CommitLifecycle is shared internal infrastructure for a typed profile-owned
// lifecycle handler, not a public enrollment endpoint. The handler must first
// authorize its own operation and caller. This method coordinates canonical
// evidence registration, native state, and dispatch records in one mutation.
func (m *Manager) CommitLifecycle(ctx context.Context, evidence protocol.TypedEvidence, prepare LifecyclePreparation) (DeliveryReceipt, error) {
	if err := ctx.Err(); err != nil {
		return DeliveryReceipt{}, err
	}
	if prepare == nil {
		return DeliveryReceipt{}, errors.New("lifecycle preparation is required")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.commitAcceptanceLocked([]protocol.TypedEvidence{evidence}, "", prepare, false)
}

// EvidenceLogPosition exposes the complete canonical registration coordinate.
// It is assigned on first registration, independently of deliveries and retries.
func (m *Manager) EvidenceLogPosition(identity protocol.Digest) (protocol.LogPosition, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	position, exists := m.logPositionByEvidenceID[identity]
	return position, exists
}

// EvidenceLogSizeFor reports one concrete log's size; aggregate size is only a
// metric and is never an ordering coordinate.
func (m *Manager) EvidenceLogSizeFor(domain protocol.LogDomainID) uint64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	if tree := m.trees[domain]; tree != nil {
		return tree.Size()
	}
	return 0
}

func (m *Manager) commitEnrollmentLocked(evidence protocol.TypedEvidence) (DeliveryReceipt, error) {
	courier, err := m.courier(protocol.ProvenanceTypeDirectKeyV1)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	admission, installed := courier.(interface {
		PrepareEnrollment(protocol.TypedEvidence) (directkey.EnrollmentTransition, error)
		CommitEnrollment(directkey.EnrollmentTransition)
	})
	if !installed {
		return DeliveryReceipt{}, errors.New("installed direct-key implementation has no typed enrollment handler")
	}
	return m.commitAcceptanceLocked([]protocol.TypedEvidence{evidence}, "", func(protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
		transition, err := admission.PrepareEnrollment(evidence)
		if err != nil {
			return nil, err
		}
		return lifecycleCommit(func() { admission.CommitEnrollment(transition) }), nil
	}, false)
}

type lifecycleCommit func()

func (commit lifecycleCommit) Commit() { commit() }

func (m *Manager) commitAcceptanceLocked(ordered []protocol.TypedEvidence, targetID string, prepare LifecyclePreparation, forceLog bool) (DeliveryReceipt, error) {
	planned, err := m.planEvidenceLocked(ordered, forceLog)
	if err != nil {
		return DeliveryReceipt{}, err
	}
	type logAppend struct {
		domain  protocol.LogDomainID
		tree    *merklelog.Tree
		pending *merklelog.PendingAppend
	}
	groups := make(map[protocol.LogDomainID][][]byte)
	for _, item := range planned {
		if item.registerLog {
			groups[item.domain] = append(groups[item.domain], item.leafHash)
		}
	}
	appends := make([]logAppend, 0, len(groups))
	for domain, hashes := range groups {
		tree := m.trees[domain]
		if tree == nil {
			tree = merklelog.New()
		}
		pending, err := tree.BeginAppendHashes(hashes)
		if err != nil {
			return DeliveryReceipt{}, err
		}
		appends = append(appends, logAppend{domain: domain, tree: tree, pending: pending})
	}
	var mutation protocol.PreparedLifecycleMutation
	if prepare != nil {
		root := planned[0]
		leaf, err := protocol.EncodeDigest(root.leafHash)
		if err != nil {
			return DeliveryReceipt{}, err
		}
		registration := protocol.EvidenceRegistration{Evidence: protocol.EvidenceRef(root.identity), LeafHash: leaf}
		if root.registerLog {
			registration.Position = &protocol.LogPosition{Domain: root.domain, Index: root.index}
		} else if position, exists := m.logPositionByEvidenceID[root.identity]; exists {
			copy := position
			registration.Position = &copy
		}
		mutation, err = prepare(registration)
		if err != nil {
			return DeliveryReceipt{}, err
		}
		if mutation == nil {
			return DeliveryReceipt{}, errors.New("lifecycle preparation returned no mutation")
		}
	}
	// The trees are private to this manager and every writer holds m.mu. All
	// fallible preparation precedes this short commit, so no append can become
	// stale between planning and commit. A durable implementation would enlist
	// these writes and the native mutation in its storage transaction.
	for _, append := range appends {
		if err := append.pending.Commit(); err != nil {
			return DeliveryReceipt{}, fmt.Errorf("serialized evidence-log commit: %w", err)
		}
		m.trees[append.domain] = append.tree
	}
	for _, item := range planned {
		if item.isNew {
			m.evidenceByID[item.identity] = cloneEvidence(item.evidence)
		}
		if item.registerLog {
			m.logPositionByEvidenceID[item.identity] = protocol.LogPosition{Domain: item.domain, Index: item.index}
		}
	}
	if mutation != nil {
		mutation.Commit()
	}

	rootID := planned[0].identity
	supportingIDs := make([]protocol.Digest, 0, len(planned)-1)
	for _, item := range planned[1:] {
		supportingIDs = append(supportingIDs, item.identity)
	}
	m.nextDeliveryID++
	deliveryID := m.nextDeliveryID
	m.deliveries[deliveryID] = storedDelivery{ID: deliveryID, Root: rootID, Supporting: supportingIDs}
	targets := m.dispatchTargetsLocked(targetID)
	dispatchIDs := make([]DispatchID, 0, len(targets))
	for _, target := range targets {
		m.nextDispatchID++
		id := m.nextDispatchID
		m.dispatches[id] = storedDispatch{ID: id, DeliveryID: deliveryID, TargetID: target, State: dispatchPending}
		dispatchIDs = append(dispatchIDs, id)
	}
	return DeliveryReceipt{DeliveryID: deliveryID, DispatchIDs: dispatchIDs}, nil
}

func (m *Manager) planEvidenceLocked(ordered []protocol.TypedEvidence, forceLog bool) ([]plannedEvidence, error) {
	if len(ordered) == 0 {
		return nil, errors.New("evidence root is required")
	}
	planned := make([]plannedEvidence, 0, len(ordered))
	next := make(map[protocol.LogDomainID]uint64)
	for _, evidence := range ordered {
		identity, err := evidence.Identity()
		if err != nil {
			return nil, err
		}
		leafHash, err := protocol.LeafHash(identity)
		if err != nil {
			return nil, err
		}
		item := plannedEvidence{evidence: evidence, identity: identity, leafHash: leafHash}
		if existing, ok := m.evidenceByID[identity]; ok {
			if !sameEnvelope(existing, evidence) {
				return nil, fmt.Errorf("%w: %s", ErrEvidenceCollision, identity)
			}
		} else {
			item.isNew = true
		}
		required := forceLog
		if !forceLog {
			required, err = m.requiresEvidenceLog(evidence)
			if err != nil {
				return nil, err
			}
		}
		courier, err := m.courier(evidence.ProvenanceType)
		if err != nil {
			return nil, err
		}
		hints, err := courier.ParseHints(cloneEvidence(evidence))
		if err != nil {
			return nil, err
		}
		item.domain, err = m.sourceLog(protocol.Tenant{PrincipalAuthority: protocol.PrincipalAuthority{Scheme: hints.Scheme, Authority: hints.Authority}, Partition: hints.TenantPartition})
		if err != nil {
			return nil, err
		}
		position, logged := m.logPositionByEvidenceID[identity]
		if logged {
			if position.Domain != item.domain {
				return nil, errors.New("registered evidence log lineage changed without migration")
			}
			item.index = position.Index
		}
		item.registerLog = required && !logged
		if item.registerLog {
			index, initialized := next[item.domain]
			if !initialized {
				if tree := m.trees[item.domain]; tree != nil {
					index = tree.Size()
				}
			}
			item.index = index
			next[item.domain] = index + 1
		}
		planned = append(planned, item)
	}
	return planned, nil
}

func (m *Manager) sourceLog(tenant protocol.Tenant) (protocol.LogDomainID, error) {
	authority, err := m.trust.Authority(tenant.PrincipalAuthority)
	if err != nil {
		return protocol.LogDomainID{}, err
	}
	return authority.EvidenceLog(tenant)
}
