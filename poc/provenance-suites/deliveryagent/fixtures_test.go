package deliveryagent

import (
	"context"
	"fmt"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

// packageForTest builds a one-operation fixture using the actual batch wire
// format. Focused graph tests keep the root first for convenient mutations.
func packageForTest(target protocol.TargetID, root protocol.Item, supporting []protocol.Item, logs ...protocol.EvidenceLogUpdate) protocol.AgentPackage {
	pkg := protocol.AgentPackage{
		Attempt: 1, Statements: append([]protocol.Item{root}, supporting...), EvidenceLogs: logs,
		Deliveries: []protocol.TargetDelivery{{ID: "test", Target: target}},
	}
	return bindReferencesForTest(pkg)
}

// bindReferencesForTest lets adversarial tests change an evidence envelope and
// exercise its verification rather than an accidentally dangling catalog ref.
// Tests of the reference envelope itself call DeliverBatch directly.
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

func deliverForTest(agent *Agent, pkg protocol.AgentPackage) error {
	return deliverContextForTest(agent, context.Background(), pkg)
}

func deliverContextForTest(agent *Agent, ctx context.Context, pkg protocol.AgentPackage) error {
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

func verifyForTest(verifier *Verifier, ctx context.Context, pkg protocol.AgentPackage, precheck GenerationPrecheck) (VerifiedDelivery, error) {
	out := verifier.Verify(ctx, bindReferencesForTest(pkg), precheck)
	if out.State.Failure != nil {
		return VerifiedDelivery{}, out.State.Failure
	}
	if !out.State.Complete || len(out.Targets) != 1 {
		return VerifiedDelivery{}, fmt.Errorf("incomplete fixture verification: %+v", out)
	}
	if out.Targets[0].Failure != nil {
		return VerifiedDelivery{}, out.Targets[0].Failure
	}
	return out.Targets[0].Delivery, nil
}

func newCatalogForTest(pkg protocol.AgentPackage, lookup protocol.TargetLookup, limits verificationLimits) (*evidenceCatalog, error) {
	catalog, err := newEvidenceCatalog(pkg, lookup, limits)
	if err != nil {
		return nil, err
	}
	return catalog.forDelivery(bindReferencesForTest(pkg).Deliveries[0])
}

func targetConfigForTest() TargetConfig {
	return TargetConfig{ID: "target-test", Tenant: sessionTenant(), ProviderTenant: sessionTenant()}
}

func newSessionForTest(catalog *evidenceCatalog, trust protocol.TrustConfiguration, temporal protocol.TemporalVerificationServices) *verificationSession {
	session := newVerificationSession(catalog, trust, temporal)
	session.targetConfig = targetConfigForTest()
	return session
}
