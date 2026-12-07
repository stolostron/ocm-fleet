package deliveryagent

import (
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

const (
	maxBatchTargets = 256
	maxBatchLogs    = 64
)

type agentCatalog struct {
	packageView protocol.AgentPackage
	statements  *evidenceCatalog
}

// snapshotAgentPackage bounds every collection and encoding before native code
// sees it, then detaches caller-owned buffers once. Per-target catalogs borrow
// this immutable snapshot without re-copying shared evidence.
func snapshotAgentPackage(pkg protocol.AgentPackage, lookup protocol.TargetLookup) (*agentCatalog, error) {
	if pkg.Attempt == 0 || len(pkg.Deliveries) > maxBatchTargets || len(pkg.ProfileUpdates) > maxPackageStatements || len(pkg.EvidenceLogs) > maxBatchLogs {
		return nil, fmt.Errorf("%w: invalid attempt or batch collection bounds", errVerificationWorkLimit)
	}
	if len(pkg.Statements) > maxPackageStatements {
		return nil, fmt.Errorf("%w: statement count exceeds %d", errVerificationWorkLimit, maxPackageStatements)
	}
	if _, err := pkg.StateScopes(); err != nil {
		return nil, err
	}
	statements, err := newEvidenceCatalog(pkg, lookup, defaultVerificationLimits())
	if err != nil {
		return nil, err
	}
	snapshot := protocol.AgentPackage{Attempt: pkg.Attempt, ProfileStates: cloneSlice(pkg.ProfileStates)}
	for _, update := range pkg.EvidenceLogs {
		if err := update.Domain.Validate(); err != nil {
			return nil, err
		}
		update.ConsistencyProof = cloneSlice(update.ConsistencyProof)
		snapshot.EvidenceLogs = append(snapshot.EvidenceLogs, update)
	}
	proofBytes := 0
	for _, update := range pkg.ProfileUpdates {
		if err := update.Validate(); err != nil {
			return nil, err
		}
		if len(update.Proof.Bytes) > maxPackageSupportBytes-proofBytes {
			return nil, fmt.Errorf("%w: aggregate state proof bytes", errVerificationWorkLimit)
		}
		proofBytes += len(update.Proof.Bytes)
		snapshot.ProfileUpdates = append(snapshot.ProfileUpdates, update.Clone())
	}
	ids := make(map[protocol.DeliveryRef]struct{}, len(pkg.Deliveries))
	for _, delivery := range pkg.Deliveries {
		if delivery.ID == "" || len(delivery.ID) > 256 || delivery.Target == "" || len(delivery.Target) > 4096 || len(delivery.Supporting) > maxPackageStatements {
			return nil, fmt.Errorf("%w: invalid target operation envelope", errVerificationWorkLimit)
		}
		if _, duplicate := ids[delivery.ID]; duplicate {
			return nil, fmt.Errorf("duplicate target operation reference")
		}
		ids[delivery.ID] = struct{}{}
		for _, ref := range append([]protocol.EvidenceRef{delivery.Root}, delivery.Supporting...) {
			if len(ref) > maxCheckpointRootBytes {
				return nil, fmt.Errorf("%w: oversized target evidence reference", errVerificationWorkLimit)
			}
			if _, err := protocol.DecodeDigest(protocol.Digest(ref)); err != nil {
				return nil, err
			}
		}
		delivery.Supporting = cloneSlice(delivery.Supporting)
		snapshot.Deliveries = append(snapshot.Deliveries, delivery)
	}
	for _, item := range statements.byID {
		if item.EvidenceLog != nil {
			if err := item.EvidenceLog.Domain.Validate(); err != nil {
				return nil, err
			}
		}
		snapshot.Statements = append(snapshot.Statements, item)
	}
	seenEvents := make(map[protocol.EvidenceRef]struct{})
	for _, update := range snapshot.ProfileUpdates {
		item, exists := statements.byID[protocol.Digest(update.Statement)]
		if !exists || item.Evidence.ProvenanceType != update.From.ProvenanceType() {
			return nil, fmt.Errorf("state update references no matching lifecycle statement")
		}
		if _, duplicate := seenEvents[update.Statement]; duplicate {
			return nil, fmt.Errorf("lifecycle statement occurs in multiple required updates")
		}
		seenEvents[update.Statement] = struct{}{}
	}
	for _, delivery := range snapshot.Deliveries {
		if _, err := statements.forDelivery(delivery); err != nil {
			return nil, err
		}
	}
	return &agentCatalog{packageView: snapshot, statements: statements}, nil
}

func (c *evidenceCatalog) forDelivery(delivery protocol.TargetDelivery) (*evidenceCatalog, error) {
	view := &evidenceCatalog{
		rootID: protocol.Digest(delivery.Root), byID: make(map[protocol.Digest]protocol.Item),
		relations: make(map[protocol.ResourceType]protocol.Digest), lookup: c.lookup, limits: c.limits,
	}
	refs := append([]protocol.EvidenceRef{delivery.Root}, delivery.Supporting...)
	for i, ref := range refs {
		item, exists := c.byID[protocol.Digest(ref)]
		if !exists {
			return nil, fmt.Errorf("%w: target references %s", errUnknownCatalogEvidence, ref)
		}
		if _, duplicate := view.byID[protocol.Digest(ref)]; duplicate {
			return nil, errDuplicateEvidenceIdentity
		}
		view.byID[protocol.Digest(ref)] = item
		if i > 0 {
			view.supporting = append(view.supporting, protocol.Digest(ref))
		}
	}
	return view, nil
}
