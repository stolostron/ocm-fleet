package deliveryagent

import (
	"context"
	"errors"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

func TestVerifierEvaluatesCanonicalBatchWithoutApplicationAcceptance(t *testing.T) {
	user := testProducer(t, "alice")
	native := directkey.NewTarget()
	enrollTestTarget(t, native, user)
	verifier, err := NewVerifier(Config{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}, {ID: "b", Tenant: sessionTenant()}}}, catalogLookup(map[protocol.ProvenanceType]protocol.TargetAPI{native.ProvenanceType(): native}))
	if err != nil {
		t.Fatal(err)
	}
	trust := sessionTestTrust()
	for i := range trust.AuthorityRegistry[0].DeliveryPolicies {
		trust.AuthorityRegistry[0].DeliveryPolicies[i].RequireEvidenceLog = false
	}
	if err := verifier.Bootstrap(trust); err != nil {
		t.Fatal(err)
	}
	application := NewMemoryApplication()
	agent, err := NewAgent(verifier, application)
	if err != nil {
		t.Fatal(err)
	}
	pkg := protocol.AgentPackage{Attempt: 1}
	for _, target := range []protocol.TargetID{"a", "b"} {
		evidence := batchDeployment(t, user, string(target), 1)
		ref, _ := evidence.Reference()
		pkg.Statements = append(pkg.Statements, protocol.Item{SignedStatement: protocol.SignedStatement{Evidence: evidence}})
		pkg.Deliveries = append(pkg.Deliveries, protocol.TargetDelivery{ID: protocol.DeliveryRef(target), Target: target, Root: ref})
	}
	verified := agent.Verifier.Verify(context.Background(), pkg, nil)
	if !verified.State.Complete || len(verified.Targets) != 2 {
		t.Fatalf("batch verification = %+v", verified)
	}
	for i, target := range verified.Targets {
		if target.Failure != nil || target.Delivery.Action == nil || target.Delivery.Action.Scope.TargetID != string(pkg.Deliveries[i].Target) {
			t.Fatalf("target verification = %+v", target)
		}
		if _, accepted := application.AppliedFor(sessionTenant(), pkg.Deliveries[i].Target, target.Delivery.Action.Scope.FullResourceName); accepted {
			t.Fatal("verification performed application acceptance")
		}
	}
}

func TestBatchVerificationCorrelatesRepeatedTargetOperations(t *testing.T) {
	agent, err := New(Config{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}}})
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
	user := testProducer(t, "alice")
	enrollTestTarget(t, agent.profile, user)
	pkg := protocol.AgentPackage{Attempt: 1}
	for i, target := range []string{"a", "elsewhere", "a"} {
		evidence := batchDeployment(t, user, target, uint64(i+1))
		ref, _ := evidence.Reference()
		pkg.Statements = append(pkg.Statements, protocol.Item{SignedStatement: protocol.SignedStatement{Evidence: evidence}})
		pkg.Deliveries = append(pkg.Deliveries, protocol.TargetDelivery{ID: protocol.DeliveryRef(target), Target: "a", Root: ref})
	}
	pkg.Deliveries[2].ID = "last"
	result := agent.Verifier.Verify(context.Background(), pkg, nil)
	if !result.State.Complete || len(result.Targets) != 3 {
		t.Fatalf("verification = %+v", result)
	}
	for i, target := range result.Targets {
		if target.ID != pkg.Deliveries[i].ID {
			t.Fatalf("operation %d lost correlation", i)
		}
		if i == 1 {
			if !errors.Is(target.Failure, protocol.ErrPolicyReevaluation) || target.Delivery.Action != nil {
				t.Fatalf("wrong-scope operation = %+v", target)
			}
		} else if target.Failure != nil || target.Delivery.Action == nil || target.Delivery.Action.Scope.Generation != uint64(i+1) {
			t.Fatalf("independent operation %d = %+v", i, target)
		}
	}
}

func TestBatchVerificationReturnsEachSharedSuiteEvent(t *testing.T) {
	agent, err := New(Config{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}, {ID: "b", Tenant: sessionTenant()}}})
	if err != nil {
		t.Fatal(err)
	}
	trust := sessionTestTrust()
	policy := sessionPolicy(directkey.PredicateTypeEnrollmentV1, trust.AuthorityRegistry[0].ProvenanceProfiles[0])
	policy.RequireEvidenceLog = false
	trust.AuthorityRegistry[0].DeliveryPolicies = append(trust.AuthorityRegistry[0].DeliveryPolicies, policy)
	if err := agent.Bootstrap(trust); err != nil {
		t.Fatal(err)
	}
	user := testProducer(t, "alice")
	evidence, err := user.CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	ref, _ := evidence.Reference()
	pkg := protocol.AgentPackage{Attempt: 1, Statements: []protocol.Item{{SignedStatement: protocol.SignedStatement{Evidence: evidence}}}, Deliveries: []protocol.TargetDelivery{
		{ID: "first", Target: "a", Root: ref}, {ID: "second", Target: "b", Root: ref},
	}}
	verified := agent.Verifier.Verify(context.Background(), pkg, nil)
	if !verified.State.Complete || len(verified.Targets) != 2 {
		t.Fatalf("verification = %+v", verified)
	}
	for _, target := range verified.Targets {
		if target.Failure != nil || target.Delivery.SuiteEvent == nil {
			t.Fatalf("missing evaluated event: %+v", target)
		}
	}
	if _, retained := agent.PublicKey(user.Principal()); retained {
		t.Fatal("verification applied suite authority")
	}
	out, err := agent.DeliverBatch(context.Background(), pkg)
	if err != nil || !out.State.Complete || len(out.Targets) != 2 {
		t.Fatalf("delivery = %+v, %v", out, err)
	}
	for _, target := range out.Targets {
		if target.Failure != nil {
			t.Fatal(target.Failure)
		}
	}
	if agent.SuiteApplyCount() != 1 {
		t.Fatal("shared suite event was not applied exactly once")
	}
}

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
	agent, err := New(Config{Targets: []TargetConfig{{ID: "target", Tenant: sessionTenant()}}})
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
		verified, err := verifyForTest(agent.Verifier, context.Background(), packageForTest("target", protocol.Item{SignedStatement: protocol.SignedStatement{Evidence: evidence}}, nil), nil)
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
	agent, err := New(Config{Targets: []TargetConfig{{ID: "target", Tenant: sessionTenant()}}})
	if err != nil {
		t.Fatal(err)
	}
	out, err := agent.DeliverBatch(context.Background(), protocol.AgentPackage{Attempt: 1, EvidenceLogs: []protocol.EvidenceLogUpdate{{Domain: protocol.TenantEvidenceLog(sessionTenant())}}})
	if err != nil || !errors.Is(out.State.Failure, protocol.ErrUninitializedVerifier) || len(out.Progress.Logs) != 0 || len(out.Progress.Profiles) != 0 {
		t.Fatalf("uninitialized outcome = %+v, %v", out, err)
	}
}

func TestBatchUsesProvisionedTargetAndExplicitLogScope(t *testing.T) {
	agent, err := New(Config{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}, {ID: "b", Tenant: sessionTenant()}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Bootstrap(sessionTestTrust()); err != nil {
		t.Fatal(err)
	}
	user := testProducer(t, "alice")
	enrollTestTarget(t, agent.profile, user)
	pkg := loggedTestPackage(t, batchDeployment(t, user, "b", 1))
	pkg.Deliveries[0].Target = "b"
	out, err := agent.DeliverBatch(context.Background(), pkg)
	if err != nil || !out.State.Complete || len(out.Targets) != 1 || out.Targets[0].Failure != nil {
		t.Fatalf("delivery = %+v, %v", out, err)
	}
	if agent.LogCheckpoint(protocol.TenantEvidenceLog(sessionTenant())).Size != 1 {
		t.Fatal("scoped observation lost the source tenant")
	}
	if _, ok := agent.AppliedFor("b", "//example.test/deployments/shared"); !ok {
		t.Fatal("non-first provisioned target was not applied")
	}
	unknown := protocol.AgentPackage{Attempt: 2, Statements: pkg.Statements, Deliveries: []protocol.TargetDelivery{{ID: "unknown", Target: "unknown", Root: pkg.Deliveries[0].Root}}}
	out, err = agent.DeliverBatch(context.Background(), unknown)
	if err != nil || !out.State.Complete || len(out.Targets) != 1 || !errors.Is(out.Targets[0].Failure, protocol.ErrTenantMismatch) {
		t.Fatalf("unprovisioned target = %+v, %v", out, err)
	}
}

func TestVerifierRequiresExplicitTargetProvisioning(t *testing.T) {
	for _, config := range []Config{
		{},
		{Targets: []TargetConfig{{ID: "target"}}},
		{Targets: []TargetConfig{{Tenant: sessionTenant()}}},
		{Targets: []TargetConfig{{ID: "a", Tenant: sessionTenant()}, {ID: "a", Tenant: sessionTenant()}}},
	} {
		if _, err := New(config); err == nil {
			t.Fatalf("accepted invalid provisioning: %+v", config)
		}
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
