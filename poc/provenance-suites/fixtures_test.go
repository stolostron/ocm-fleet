package provenancesuites

import (
	"context"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/deliveryagent"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// packageForTest builds a focused fixture in the actual batch wire format.
// Its catalog keeps the root first so adversarial mutations remain readable.
func packageForTest(target protocol.TargetID, root protocol.Item, supporting []protocol.Item, logs ...protocol.EvidenceLogUpdate) protocol.AgentPackage {
	pkg := protocol.AgentPackage{
		Attempt: 1, Statements: append([]protocol.Item{root}, supporting...), EvidenceLogs: logs,
		Deliveries: []protocol.TargetDelivery{{ID: "test", Target: target}},
	}
	return bindReferencesForTest(pkg)
}

// bindReferencesForTest keeps envelope mutations focused on authentication or
// proof validation. Reference-envelope tests use DeliverBatch directly.
func bindReferencesForTest(pkg protocol.AgentPackage) protocol.AgentPackage {
	pkg.Deliveries = append([]protocol.TargetDelivery(nil), pkg.Deliveries...)
	pkg.Deliveries[0].Root, _ = pkg.Statements[0].Evidence.Reference()
	pkg.Deliveries[0].Supporting = nil
	for _, item := range pkg.Statements[1:] {
		ref, _ := item.Evidence.Reference()
		pkg.Deliveries[0].Supporting = append(pkg.Deliveries[0].Supporting, ref)
	}
	return pkg
}

func deliverForTest(agent *deliveryagent.Agent, pkg protocol.AgentPackage) error {
	return deliverContextForTest(agent, context.Background(), pkg)
}

func deliverContextForTest(agent *deliveryagent.Agent, ctx context.Context, pkg protocol.AgentPackage) error {
	out, err := agent.DeliverBatch(ctx, bindReferencesForTest(pkg))
	if err != nil {
		return err
	}
	if out.State.Failure != nil {
		return out.State.Failure
	}
	if !out.State.Complete || len(out.Targets) != 1 {
		return fmt.Errorf("incomplete fixture outcome: %+v", out)
	}
	if out.Targets[0].Failure != nil {
		return out.Targets[0].Failure
	}
	return nil
}

func verifyForTest(verifier *deliveryagent.Verifier, ctx context.Context, pkg protocol.AgentPackage, precheck deliveryagent.GenerationPrecheck) (deliveryagent.VerifiedDelivery, error) {
	out := verifier.Verify(ctx, bindReferencesForTest(pkg), precheck)
	if out.State.Failure != nil {
		return deliveryagent.VerifiedDelivery{}, out.State.Failure
	}
	if !out.State.Complete || len(out.Targets) != 1 {
		return deliveryagent.VerifiedDelivery{}, fmt.Errorf("incomplete fixture verification: %+v", out)
	}
	if out.Targets[0].Failure != nil {
		return deliveryagent.VerifiedDelivery{}, out.Targets[0].Failure
	}
	return out.Targets[0].Delivery, nil
}

// rootFirstForTest reorders a copy of the recorded catalog for focused mutations;
// the complete canonical package, its refs, and its named scopes are retained.
func rootFirstForTest(pkg protocol.AgentPackage) protocol.AgentPackage {
	if len(pkg.Deliveries) == 0 {
		return pkg
	}
	byRef := make(map[protocol.EvidenceRef]protocol.Item, len(pkg.Statements))
	for _, item := range pkg.Statements {
		ref, _ := item.Evidence.Reference()
		byRef[ref] = item
	}
	ordered := make([]protocol.Item, 0, len(pkg.Statements))
	for _, ref := range append([]protocol.EvidenceRef{pkg.Deliveries[0].Root}, pkg.Deliveries[0].Supporting...) {
		ordered = append(ordered, byRef[ref])
		delete(byRef, ref)
	}
	for _, item := range pkg.Statements {
		ref, _ := item.Evidence.Reference()
		if _, exists := byRef[ref]; exists {
			ordered = append(ordered, item)
		}
	}
	pkg.Statements = ordered
	return pkg
}
