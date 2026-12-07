package deliveryagent

import (
	"context"
	"errors"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

func TestBatchSeparatesTargetAdmissionAndFencesGenerationsByTarget(t *testing.T) {
	user := testProducer(t, "alice")
	agent, err := New(Config{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}, {ID: "b", Tenant: sessionTenant()}}})
	if err != nil {
		t.Fatal(err)
	}
	trust := sessionTestTrust()
	for i := range trust.AuthorityRegistry[0].DeliveryPolicies {
		trust.AuthorityRegistry[0].DeliveryPolicies[i].RequireEvidenceLog = false
	}
	if err := agent.Bootstrap(trust); err != nil {
		t.Fatal(err)
	}
	enrollTestTarget(t, agent.profile, user)
	a := batchDeployment(t, user, "a", 9)
	b := batchDeployment(t, user, "b", 1)
	aRef, _ := a.Reference()
	bRef, _ := b.Reference()
	out, err := agent.DeliverBatch(context.Background(), protocol.AgentPackage{
		Attempt: 7, Statements: []protocol.Item{{SignedStatement: protocol.SignedStatement{Evidence: a}}, {SignedStatement: protocol.SignedStatement{Evidence: b}}},
		Deliveries: []protocol.TargetDelivery{{ID: "a", Target: "a", Root: aRef}, {ID: "b", Target: "b", Root: bRef}, {ID: "retarget", Target: "b", Root: aRef}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !out.State.Complete || len(out.Targets) != 3 || out.Targets[0].Failure != nil || out.Targets[1].Failure != nil {
		t.Fatalf("independent target acceptance = %+v", out)
	}
	if !errors.Is(out.Targets[2].Failure, protocol.ErrPolicyReevaluation) {
		t.Fatalf("retargeted cached authentication = %v", out.Targets[2].Failure)
	}
}

func TestDelayedSuiteApplyRejectsAChangedVerifierState(t *testing.T) {
	agent, err := New(Config{Tenant: sessionTenant(), TargetID: "target"})
	if err != nil {
		t.Fatal(err)
	}
	trust := sessionTestTrust()
	profile := trust.AuthorityRegistry[0].ProvenanceProfiles[0]
	trust.AuthorityRegistry[0].DeliveryPolicies = append(trust.AuthorityRegistry[0].DeliveryPolicies, sessionPolicy(directkey.PredicateTypeEnrollmentV1, profile))
	for i := range trust.AuthorityRegistry[0].DeliveryPolicies {
		trust.AuthorityRegistry[0].DeliveryPolicies[i].RequireEvidenceLog = false
	}
	if err := agent.Bootstrap(trust); err != nil {
		t.Fatal(err)
	}
	alice, bob := testProducer(t, "alice"), testProducer(t, "bob")
	verifyEnrollment := func(user *directkey.Producer) VerifiedDelivery {
		t.Helper()
		evidence, err := user.CreateEnrollment()
		if err != nil {
			t.Fatal(err)
		}
		verified, err := agent.Verifier.Verify(context.Background(), protocol.DeliveryPackage{Root: protocol.Item{SignedStatement: protocol.SignedStatement{Evidence: evidence}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		return verified
	}
	first, delayed := verifyEnrollment(alice), verifyEnrollment(bob)
	if err := first.SuiteEvent.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := delayed.SuiteEvent.Apply(context.Background()); !errors.Is(err, protocol.ErrStaleState) {
		t.Fatalf("delayed suite Apply = %v", err)
	}
	if _, retained := agent.PublicKey(bob.Principal()); retained {
		t.Fatal("stale event mutated native authority")
	}
	refreshed := verifyEnrollment(bob)
	if err := refreshed.SuiteEvent.Apply(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestUninitializedBatchDoesNotReportUnvalidatedScopes(t *testing.T) {
	agent, err := New(Config{Tenant: sessionTenant(), TargetID: "target"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := agent.DeliverBatch(context.Background(), protocol.AgentPackage{Attempt: 1, EvidenceLogs: []protocol.EvidenceLogUpdate{{Domain: protocol.TenantEvidenceLog(sessionTenant())}}})
	if err != nil || !errors.Is(out.State.Failure, protocol.ErrUninitializedVerifier) || len(out.Progress.Logs) != 0 || len(out.Progress.Profiles) != 0 {
		t.Fatalf("uninitialized outcome = %+v, %v", out, err)
	}
}

func TestDefaultTargetUsesItsProvisionedTenantForCheckpointObservation(t *testing.T) {
	agent, err := New(Config{TargetID: "b", Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}, {ID: "b", Tenant: sessionTenant()}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Bootstrap(sessionTestTrust()); err != nil {
		t.Fatal(err)
	}
	user := testProducer(t, "alice")
	enrollTestTarget(t, agent.profile, user)
	if err := agent.Deliver(loggedTestPackage(t, batchDeployment(t, user, "b", 1))); err != nil {
		t.Fatal(err)
	}
	if agent.Checkpoint().Size != 1 {
		t.Fatal("default observation lost the provisioned target's source tenant")
	}
	if _, err := New(Config{TargetID: "unknown", Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}}}); err == nil {
		t.Fatal("accepted an unprovisioned default target")
	}
}

func TestBatchAuthenticatesSharedProviderRelationOnce(t *testing.T) {
	user, addon := testProducer(t, "alice"), testProducer(t, "provider-addon")
	native := directkey.NewTarget()
	enrollTestTarget(t, native, user)
	enrollTestTarget(t, native, addon)
	counted := &countedTarget{delegate: native}
	verifier, err := NewVerifier(Config{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant(), ProviderTenant: sessionTenant()}, {ID: "b", Tenant: sessionTenant(), ProviderTenant: sessionTenant()}}}, catalogLookup(map[protocol.ProvenanceType]protocol.TargetAPI{counted.ProvenanceType(): counted}))
	if err != nil {
		t.Fatal(err)
	}
	trust := sessionTestTrust()
	trust.AuthorityRegistry[0].DeliveryPolicies = append(trust.AuthorityRegistry[0].DeliveryPolicies, sessionPolicy(protocol.PredicateTypeManagedResourceV1, trust.AuthorityRegistry[0].ProvenanceProfiles[0]))
	for i := range trust.AuthorityRegistry[0].DeliveryPolicies {
		trust.AuthorityRegistry[0].DeliveryPolicies[i].RequireEvidenceLog = false
	}
	if err := verifier.Bootstrap(trust); err != nil {
		t.Fatal(err)
	}
	agent, err := NewAgent(verifier, NewMemoryApplication())
	if err != nil {
		t.Fatal(err)
	}
	relation := lookupRelationItem(t, addon, "kind.example/Cluster", "application/json")
	relationRef, _ := relation.Evidence.Reference()
	pkg := protocol.AgentPackage{Attempt: 1, Statements: []protocol.Item{relation}}
	resourceType, err := protocol.ParseResourceType("kind.example/Cluster")
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []protocol.TargetID{"a", "b"} {
		assertion, err := (protocol.ManagedResourceAuthorization{DeliveryScope: protocol.DeliveryScope{Tenant: sessionTenant(), TargetID: string(target), FullResourceName: "//example.test/clusters/shared", Generation: 1, Action: protocol.ActionPut}, ResourceType: resourceType, Spec: []byte(`{"region":"east"}`)}).Assertion()
		if err != nil {
			t.Fatal(err)
		}
		evidence, err := user.CreateEvidence(context.Background(), assertion)
		if err != nil {
			t.Fatal(err)
		}
		ref, _ := evidence.Reference()
		pkg.Statements = append(pkg.Statements, protocol.Item{SignedStatement: protocol.SignedStatement{Evidence: evidence}})
		pkg.Deliveries = append(pkg.Deliveries, protocol.TargetDelivery{ID: protocol.DeliveryRef(target), Target: target, Root: ref, Supporting: []protocol.EvidenceRef{relationRef}})
	}
	out, err := agent.DeliverBatch(context.Background(), pkg)
	if err != nil || len(out.Targets) != 2 || out.Targets[0].Failure != nil || out.Targets[1].Failure != nil {
		t.Fatalf("shared relation batch = %+v, %v", out, err)
	}
	if counted.beginCalls != 3 || counted.finishCalls != 3 {
		t.Fatalf("profile attempts = %d/%d, want two roots and one shared relation", counted.beginCalls, counted.finishCalls)
	}
}

func batchDeployment(t *testing.T, user *directkey.Producer, target string, generation uint64) protocol.TypedEvidence {
	t.Helper()
	assertion, err := (protocol.DeploymentAuthorization{
		DeliveryScope: protocol.DeliveryScope{Tenant: user.Principal().Tenant(), TargetID: target, FullResourceName: "//example.test/deployments/shared", Generation: generation, Action: protocol.ActionPut},
		Manifests:     []protocol.TypedManifest{{MediaType: "application/json", Bytes: []byte(`{"replicas":1}`)}},
	}).Assertion()
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := user.CreateEvidence(context.Background(), assertion)
	if err != nil {
		t.Fatal(err)
	}
	return evidence
}
