package resourcemanager

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/deliveryagent"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

func TestPreparedPacketDoesNotExposeRepositoryOrProofCacheBuffers(t *testing.T) {
	manager, _ := assemblyTestManager(t, "target")
	user := mustAliceProducer(t)
	enrollment, err := user.DirectKey().CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SubmitDirectKeyEnrollment(context.Background(), user.Principal(), enrollment); err != nil {
		t.Fatal(err)
	}
	evidence, err := user.SignDeployment(context.Background(), protocol.DeploymentAuthorization{DeliveryScope: protocol.DeliveryScope{TargetID: "target", FullResourceName: "//example.test/deployments/owned", Generation: 1, Action: protocol.ActionPut}})
	if err != nil {
		t.Fatal(err)
	}
	want := evidence.Encoded.Clone()
	receipt, err := manager.AcceptDelivery(context.Background(), user.Principal(), evidence)
	if err != nil {
		t.Fatal(err)
	}
	assembly, err := manager.BeginDeliveryAssembly(context.Background(), receipt.DispatchIDs)
	if err != nil {
		t.Fatal(err)
	}
	defer assembly.Close()
	batch, err := assembly.Next(context.Background(), 25)
	if err != nil || len(batch) != 1 || batch[0].Failure != nil {
		t.Fatalf("prepare: recipients=%d, error=%v", len(batch), err)
	}
	item := &batch[0].Package.Statements[0]
	proof := append([]protocol.Digest(nil), item.EvidenceLog.InclusionProof...)
	item.Evidence.Bytes[0] ^= 1
	item.EvidenceLog.InclusionProof[0] = "tampered"
	identity, _ := evidence.Identity()
	stored, found := manager.Evidence(identity)
	if !found || !bytes.Equal(stored.Bytes, want.Bytes) {
		t.Fatal("packet mutation reached immutable common storage")
	}
	refreshed, err := assembly.refresh(context.Background(), batch[0].work)
	if err != nil || !reflect.DeepEqual(refreshed.Package.Statements[0].EvidenceLog.InclusionProof, proof) {
		t.Fatal("packet mutation reached the shared inclusion cache")
	}
}

func TestAssemblyShortensAnAgentBatchAtTheStatementBound(t *testing.T) {
	manager, agent := assemblyTestManager(t, "a", "b", "c")
	user := mustAliceProducer(t)
	enrollment, err := user.DirectKey().CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SubmitDirectKeyEnrollment(context.Background(), user.Principal(), enrollment); err != nil {
		t.Fatal(err)
	}
	var pending []DispatchID
	for _, target := range []string{"a", "b", "c"} {
		var statements []protocol.TypedEvidence
		for i := range 101 {
			evidence, err := user.SignDeployment(context.Background(), protocol.DeploymentAuthorization{DeliveryScope: protocol.DeliveryScope{TargetID: target, FullResourceName: protocol.FullResourceName(fmt.Sprintf("//example.test/deployments/%s-%d", target, i)), Generation: 1, Action: protocol.ActionPut}, Manifests: []protocol.TypedManifest{{MediaType: "application/json", Bytes: []byte(`{}`)}}})
			if err != nil {
				t.Fatal(err)
			}
			statements = append(statements, evidence)
		}
		receipt, err := manager.AcceptDelivery(context.Background(), user.Principal(), statements[0], statements[1:]...)
		if err != nil {
			t.Fatal(err)
		}
		pending = append(pending, receipt.DispatchIDs...)
	}
	assembly, err := manager.BeginDeliveryAssembly(context.Background(), pending)
	if err != nil {
		t.Fatal(err)
	}
	defer assembly.Close()
	for batchNumber, count := range []int{2, 1} {
		batch, err := assembly.Next(context.Background(), 25)
		if err != nil || len(batch) != 1 {
			t.Fatalf("batch %d: recipients=%d, error=%v", batchNumber, len(batch), err)
		}
		if batch[0].Failure != nil || len(batch[0].Package.Deliveries) != count || len(batch[0].Package.Statements) != 101*count {
			t.Fatalf("batch %d: operations=%d, statements=%d, error=%v", batchNumber, len(batch[0].Package.Deliveries), len(batch[0].Package.Statements), batch[0].Failure)
		}
		if err := assembly.Send(context.Background(), batch[0]); err != nil {
			t.Fatal(err)
		}
	}
	for _, target := range []protocol.TargetID{"a", "b", "c"} {
		if _, ok := agent.AppliedFor(target, protocol.FullResourceName(fmt.Sprintf("//example.test/deployments/%s-0", target))); !ok {
			t.Fatalf("target %s was lost when shortening a batch", target)
		}
	}
}

func TestDispatchManyContinuesWithAnIndependentAvailableAgent(t *testing.T) {
	manager, agent := assemblyTestManager(t, "available")
	user := mustAliceProducer(t)
	enrollment, err := user.DirectKey().CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.SubmitDirectKeyEnrollment(context.Background(), user.Principal(), enrollment); err != nil {
		t.Fatal(err)
	}
	var pending []DispatchID
	for _, target := range []string{"missing", "available"} {
		evidence, err := user.SignDeployment(context.Background(), protocol.DeploymentAuthorization{DeliveryScope: protocol.DeliveryScope{TargetID: target, FullResourceName: "//example.test/deployments/independent", Generation: 1, Action: protocol.ActionPut}})
		if err != nil {
			t.Fatal(err)
		}
		receipt, err := manager.AcceptDelivery(context.Background(), user.Principal(), evidence)
		if err != nil {
			t.Fatal(err)
		}
		pending = append(pending, receipt.DispatchIDs...)
	}
	if err := manager.DispatchMany(context.Background(), pending, 25); !errors.Is(err, ErrAgentUnavailable) {
		t.Fatalf("unavailable agent = %v", err)
	}
	if _, ok := agent.AppliedFor("available", "//example.test/deployments/independent"); !ok {
		t.Fatal("an unavailable route blocked an independent agent")
	}
}

func assemblyTestManager(t *testing.T, targets ...protocol.TargetID) (*Manager, *deliveryagent.Agent) {
	t.Helper()
	manager, err := New(Config{TenantID: "internal", Tenant: managerTestTenant(), Trust: managerTestTrust()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var configs []deliveryagent.TargetConfig
	for _, target := range targets {
		configs = append(configs, deliveryagent.TargetConfig{ID: target, Tenant: managerTestTenant()})
	}
	agent, err := deliveryagent.New(deliveryagent.Config{Targets: configs})
	if err != nil {
		t.Fatal(err)
	}
	if err := agent.Bootstrap(managerTestTrust()); err != nil {
		t.Fatal(err)
	}
	if err := manager.RegisterDeliveryAgent("agent", targets, agent); err != nil {
		t.Fatal(err)
	}
	return manager, agent
}

func TestAssemblyFillsAgentsAndReusesPreparationAcrossTargetBatches(t *testing.T) {
	ctx := context.Background()
	manager, err := New(Config{TenantID: "internal", Tenant: managerTestTenant(), Trust: managerTestTrust()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	agents := make(map[protocol.AgentID]*deliveryagent.Agent)
	for group := range 10 {
		id := protocol.AgentID(fmt.Sprintf("agent-%02d", group))
		var targets []protocol.TargetID
		var configs []deliveryagent.TargetConfig
		for number := range 10 {
			target := protocol.TargetID(fmt.Sprintf("target-%02d-%02d", group, number))
			targets = append(targets, target)
			configs = append(configs, deliveryagent.TargetConfig{ID: target, Tenant: managerTestTenant()})
		}
		agent, err := deliveryagent.New(deliveryagent.Config{Targets: configs})
		if err != nil {
			t.Fatal(err)
		}
		if err := agent.Bootstrap(managerTestTrust()); err != nil {
			t.Fatal(err)
		}
		if err := manager.RegisterDeliveryAgent(id, targets, agent); err != nil {
			t.Fatal(err)
		}
		agents[id] = agent
	}
	user := mustAliceProducer(t)
	enrollment, err := user.DirectKey().CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := manager.SubmitDirectKeyEnrollment(ctx, user.Principal(), enrollment)
	if err != nil {
		t.Fatal(err)
	}
	if len(receipt.DispatchIDs) != 10 {
		t.Fatalf("lifecycle fanout = %d, want one per verifier", len(receipt.DispatchIDs))
	}
	var pending []DispatchID
	for group := range 10 {
		for number := range 10 {
			evidence, err := user.SignDeployment(ctx, protocol.DeploymentAuthorization{
				DeliveryScope: protocol.DeliveryScope{TargetID: fmt.Sprintf("target-%02d-%02d", group, number), FullResourceName: "//example.test/deployments/shared", Generation: uint64(number + 1), Action: protocol.ActionPut},
				Manifests:     []protocol.TypedManifest{{MediaType: "application/json", Bytes: []byte(`{}`)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			receipt, err := manager.AcceptDelivery(ctx, user.Principal(), evidence)
			if err != nil {
				t.Fatal(err)
			}
			pending = append(pending, receipt.DispatchIDs...)
		}
	}
	observed := &observedAssembly{ResourceManagerAPI: manager.profile}
	manager.lookup = func(kind protocol.ProvenanceType) (protocol.ResourceManagerAPI, bool) {
		return observed, kind == observed.ProvenanceType()
	}
	assembly, err := manager.BeginDeliveryAssembly(ctx, pending)
	if err != nil {
		t.Fatal(err)
	}
	defer assembly.Close()
	want := [][]int{{10, 10, 5}, {5, 10, 10}, {10, 10, 5}, {5, 10, 10}}
	for batchNumber, counts := range want {
		batch, err := assembly.Next(ctx, 25)
		if err != nil {
			t.Fatal(err)
		}
		var got []int
		for _, prepared := range batch {
			got = append(got, len(prepared.Package.Deliveries))
			if prepared.Failure != nil {
				t.Fatal(prepared.Failure)
			}
			if len(prepared.Package.Statements) != len(prepared.Package.Deliveries) {
				t.Fatal("agent packet includes other recipients' evidence")
			}
			if err := assembly.Send(ctx, prepared); err != nil {
				t.Fatal(err)
			}
			for _, delivery := range prepared.Package.Deliveries {
				if _, accepted := agents[prepared.Agent].AppliedFor(delivery.Target, "//example.test/deployments/shared"); !accepted {
					t.Fatalf("target %q lost its independent action", delivery.Target)
				}
			}
		}
		if !reflect.DeepEqual(got, counts) {
			t.Fatalf("batch %d = %v, want %v", batchNumber+1, got, counts)
		}
	}
	if batch, err := assembly.Next(ctx, 25); err != nil || len(batch) != 0 {
		t.Fatalf("exhausted assembly = %+v, %v", batch, err)
	}
	assembly.Close()
	if observed.begins != 1 || observed.assembles != 4 || observed.closes != 1 {
		t.Fatalf("native preparation begin/assemble/close = %d/%d/%d, want 1/4/1", observed.begins, observed.assembles, observed.closes)
	}
	if len(assembly.inclusions) != 100 {
		t.Fatalf("prepared %d distinct inclusion proofs, want 100", len(assembly.inclusions))
	}
	if manager.EvidenceLogSize() != 101 {
		t.Fatalf("dispatch appended evidence: size %d", manager.EvidenceLogSize())
	}
}

// These wrappers observe real direct-key preparation; all evidence parsing,
// verification, application, and Merkle proofs use the actual implementations.
type observedAssembly struct {
	protocol.ResourceManagerAPI
	begins, assembles, closes int
}

func (p *observedAssembly) BeginSupportAssembly(ctx context.Context, req protocol.SupportAssemblyRequest) (protocol.SupportAssemblySession, error) {
	p.begins++
	inner, err := p.ResourceManagerAPI.BeginSupportAssembly(ctx, req)
	if err != nil {
		return nil, err
	}
	return &observedAssemblySession{SupportAssemblySession: inner, owner: p}, nil
}

type observedAssemblySession struct {
	protocol.SupportAssemblySession
	owner *observedAssembly
}

func (s *observedAssemblySession) Assemble(ctx context.Context, recipients []protocol.AssemblyRecipient) (protocol.SupportAssemblyResult, error) {
	s.owner.assembles++
	return s.SupportAssemblySession.Assemble(ctx, recipients)
}
func (s *observedAssemblySession) Close() { s.owner.closes++; s.SupportAssemblySession.Close() }
