package provenancesuites

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/deliveryagent"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/internal/statefixture"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/resourcemanager"
)

func TestProfileStateProgressSeparatesExceptionsFromTargetAcceptance(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	carol := stateProducer(t, "carol")
	bad := stateEnrollment(t, carol)
	var body directkey.EnrollmentBody
	if err := json.Unmarshal(bad.Bytes, &body); err != nil {
		t.Fatal(err)
	}
	body.ProofOfPossession[0] ^= 1
	bad.Bytes, _ = protocol.MarshalCanonical(body)
	badReceipt := s.acceptEnrollment(t, bad, true)
	alice := stateProducer(t, "alice")
	s.acceptEnrollment(t, stateEnrollment(t, alice), false)
	work := s.acceptWork(t, alice, "good-work")
	if err := s.manager.DispatchMany(context.Background(), work.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.agent.AppliedFor(testTarget, deploymentName("good-work")); !ok {
		t.Fatal("unrelated target work was blocked by Carol's exception")
	}
	if s.nativeTarget.ExceptionCount() != 1 || s.nativeTarget.HasKey(carol.Principal()) || !s.nativeTarget.HasKey(alice.Principal()) {
		t.Fatal("state progress granted authority to rejected enrollment or lost accepted enrollment")
	}
	head := s.head(t)
	if head.Size != 2 {
		t.Fatalf("retained native head = %+v, want two introductions", head)
	}
	outcomes := s.wire.outcomes()
	if len(outcomes) != 1 || !outcomes[0].State.Complete || len(outcomes[0].State.Events) != 2 || outcomes[0].State.Events[0].Failure == nil || outcomes[0].State.Events[1].Failure != nil || outcomes[0].Targets[0].Failure != nil {
		t.Fatalf("independent state/event/target results = %+v", outcomes)
	}
	if err := s.manager.DispatchMany(context.Background(), badReceipt.DispatchIDs, 25); err == nil {
		t.Fatal("quarantined lifecycle operation was acknowledged")
	}
	if s.head(t) != head {
		t.Fatal("a rejected retry changed retained native state")
	}
}

func TestProfileStateLostAcknowledgementRecoversBothCursors(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	alice := stateProducer(t, "alice")
	receipt := s.acceptEnrollment(t, stateEnrollment(t, alice), false)
	s.agent.LoseNextAcknowledgement()
	if err := s.manager.DispatchMany(context.Background(), receipt.DispatchIDs, 25); !errors.Is(err, deliveryagent.ErrAcknowledgementLost) {
		t.Fatalf("lost ACK = %v", err)
	}
	acknowledged, _ := s.manager.AgentLogCheckpoint("verifier-east", protocol.TenantEvidenceLog(testTenantIdentity()))
	if s.head(t).Size != 1 || acknowledged.Size != 0 {
		t.Fatal("lost response changed the RM's cache or lost verifier progress")
	}
	if err := s.manager.DispatchMany(context.Background(), receipt.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	outcomes := s.wire.outcomes()
	if len(outcomes) != 3 {
		t.Fatalf("delivery attempts = %d, want initial loss, stale response, retry", len(outcomes))
	}
	stale := outcomes[1]
	if stale.State.Complete || stale.State.Failure == nil || stale.State.Failure.Code != protocol.FailureStale || len(stale.Progress.Logs) != 1 || len(stale.Progress.Profiles) != 1 {
		t.Fatalf("stale response did not carry a coordinated cursor vector: %+v", stale)
	}
	if stale.Progress.Logs[0].Checkpoint.Size != 1 {
		t.Fatal("stale report lost the common-log cursor")
	}
	native, err := statefixture.DecodeCheckpoint(stale.Progress.Profiles[0])
	if err != nil || native.Head.Size != 1 {
		t.Fatalf("native cursor = %+v, %v", native, err)
	}
	if s.manager.EvidenceLogSize() != 1 || s.nativeTarget.AdvanceCount() != 1 {
		t.Fatal("retry re-registered evidence or repeated the native transition")
	}
	if s.nativeManager.AgentHead("verifier-east") != s.head(t) {
		t.Fatal("opaque native feedback was not dispatched to its owner")
	}
}

func TestProfileStateRecoveryIncludesScopesWithoutRequiredUpdates(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	alice := stateProducer(t, "alice")
	aliceEvidence := stateEnrollment(t, alice)
	initial := s.acceptEnrollment(t, aliceEvidence, false)
	if err := s.manager.DispatchMany(context.Background(), initial.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	bobEvidence := stateEnrollment(t, stateProducer(t, "bob"))
	// First registration is inert. Both assembly snapshots can now use the
	// same common-log prefix even though the native introduction happens later.
	_, err := s.manager.CommitLifecycle(context.Background(), bobEvidence, func(protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
		return inertRegistration{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	warm := s.acceptEnrollment(t, aliceEvidence, false)
	if err := s.manager.DispatchMany(context.Background(), warm.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	retry := s.acceptEnrollment(t, aliceEvidence, false)
	assembly, err := s.manager.BeginDeliveryAssembly(context.Background(), retry.DispatchIDs)
	if err != nil {
		t.Fatal(err)
	}
	defer assembly.Close()
	batch, err := assembly.Next(context.Background(), 25)
	if err != nil || len(batch) != 1 || len(batch[0].Package.ProfileUpdates) != 0 {
		t.Fatalf("prepared ordinary retry = %+v, %v", batch, err)
	}
	bob := s.acceptEnrollment(t, bobEvidence, false)
	s.agent.LoseNextAcknowledgement()
	if err := s.manager.DispatchMany(context.Background(), bob.DispatchIDs, 25); !errors.Is(err, deliveryagent.ErrAcknowledgementLost) {
		t.Fatalf("lost introducing response = %v", err)
	}
	if err := assembly.Send(context.Background(), batch[0]); !errors.Is(err, protocol.ErrAssemblyViewStale) {
		t.Fatalf("stale ordinary proofs should repin the affected view: %v", err)
	}
	responses := s.wire.outcomes()
	stale := responses[len(responses)-1]
	if !stale.State.Complete || len(stale.Targets) != 1 || stale.Targets[0].Failure == nil || stale.Targets[0].Failure.Code != protocol.FailureStale || len(stale.Progress.Logs) != 1 || len(stale.Progress.Profiles) != 1 {
		t.Fatalf("ordinary stale response omitted its coordinated recovery vector: %+v", stale)
	}
	native, err := statefixture.DecodeCheckpoint(stale.Progress.Profiles[0])
	if err != nil || native.Head != s.head(t) || native.Head.Size != 2 || stale.Progress.Logs[0].Checkpoint.Size != 2 {
		t.Fatalf("recovery vector = %+v, %v", stale.Progress, err)
	}
	if s.nativeManager.AgentHead("verifier-east") != s.head(t) {
		t.Fatal("ordinary stale response did not reach the native feedback handler")
	}
	if err := s.manager.DispatchMany(context.Background(), retry.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	if s.manager.EvidenceLogSize() != 2 || s.nativeTarget.AdvanceCount() != 2 {
		t.Fatal("recovery repeated a canonical registration or native introduction")
	}
}

func TestProfileStateFeedbackRejectsForksAndDoesNotRegress(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	for _, subject := range []string{"alice", "bob"} {
		receipt := s.acceptEnrollment(t, stateEnrollment(t, stateProducer(t, subject)), false)
		if err := s.manager.DispatchMany(context.Background(), receipt.DispatchIDs, 25); err != nil {
			t.Fatal(err)
		}
	}
	packages, outcomes := s.wire.packages(), s.wire.outcomes()
	latest := s.nativeManager.AgentHead("verifier-east")
	delayed := protocol.DeliveryFeedback{Agent: "verifier-east", Attempt: packages[0].Attempt, Planned: packages[0].ProfileUpdates, Outcome: outcomes[0]}
	if err := s.nativeManager.ObserveDelivery(context.Background(), delayed); err != nil {
		t.Fatal(err)
	}
	if s.nativeManager.AgentHead("verifier-east") != latest || latest.Size != 2 {
		t.Fatal("delayed successful feedback regressed the native cursor")
	}
	last := packages[1].ProfileUpdates[0].To
	fork, err := statefixture.DecodeCheckpoint(last)
	if err != nil {
		t.Fatal(err)
	}
	fork.Head.Root = protocol.DigestBytes([]byte("a different branch at the same revision"))
	encoded, err := protocol.MarshalCanonical(fork)
	if err != nil {
		t.Fatal(err)
	}
	checkpoint, err := protocol.NewProfileCheckpoint(last.ProvenanceType(), last.Scope(), last.Format(), encoded)
	if err != nil {
		t.Fatal(err)
	}
	reported := protocol.DeliveryFeedback{Agent: "verifier-east", Attempt: 100, Outcome: protocol.DeliveryOutcome{Attempt: 100, Progress: protocol.AgentProgressReport{Profiles: []protocol.ProfileCheckpoint{checkpoint}}}}
	if err := s.nativeManager.ObserveDelivery(context.Background(), reported); err == nil {
		t.Fatal("native feedback trusted a same-revision root from another branch")
	}
	if s.nativeManager.AgentHead("verifier-east") != latest {
		t.Fatal("rejected branch changed the native cache")
	}
}

func TestProfileStateCatchupKeepsPreparedSessionAcrossBoundedPages(t *testing.T) {
	s := newStateScenario(t, 1, 8)
	for _, subject := range []string{"alice", "bob", "carol"} {
		p := stateProducer(t, subject)
		s.acceptEnrollment(t, stateEnrollment(t, p), false)
		if subject == "alice" {
			s.user = p
		}
	}
	work := s.acceptWork(t, s.user, "after-catchup")
	if err := s.manager.DispatchMany(context.Background(), work.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	packages := s.wire.packages()
	if len(packages) != 3 {
		t.Fatalf("pages = %d, want 3", len(packages))
	}
	for i, pkg := range packages {
		if len(pkg.ProfileUpdates) != 1 || (i < 2 && len(pkg.Deliveries) != 0) || (i == 2 && len(pkg.Deliveries) != 1) {
			t.Fatalf("page %d = %+v", i, pkg)
		}
	}
	begin, assemble, close := s.nativeManager.PreparationCounts()
	if begin != 1 || assemble != 3 || close != 1 {
		t.Fatalf("prepared session counts = %d/%d/%d", begin, assemble, close)
	}
	if s.head(t).Size != 3 || s.nativeTarget.AdvanceCount() != 3 {
		t.Fatal("catchup did not process every introducing event once")
	}
	if _, ok := s.agent.AppliedFor(testTarget, deploymentName("after-catchup")); !ok {
		t.Fatal("ordinary work did not follow catchup")
	}
}

func TestProfileStateCatchupCanPrecedeAFullOrdinaryCatalog(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	alice := stateProducer(t, "alice")
	s.acceptEnrollment(t, stateEnrollment(t, alice), false)
	var pending []resourcemanager.DispatchID
	for i := range 256 {
		work := s.acceptWork(t, alice, fmt.Sprintf("full-catalog-%d", i))
		pending = append(pending, work.DispatchIDs...)
	}
	if err := s.manager.DispatchMany(context.Background(), pending, 25); err != nil {
		t.Fatal(err)
	}
	packages := s.wire.packages()
	if len(packages) != 2 || len(packages[0].Deliveries) != 0 || len(packages[0].Statements) != 1 || len(packages[1].Deliveries) != 256 || len(packages[1].Statements) != 256 {
		t.Fatalf("full-catalog catchup did not use a separate bounded state page: pages=%d", len(packages))
	}
	if s.nativeTarget.AdvanceCount() != 1 {
		t.Fatal("full ordinary catalog stalled or repeated native progression")
	}
}

func TestProfileStateStructuralFailureKeepsVerifiedPrefix(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	for _, subject := range []string{"alice", "bob"} {
		p := stateProducer(t, subject)
		s.acceptEnrollment(t, stateEnrollment(t, p), false)
		if subject == "alice" {
			s.user = p
		}
	}
	work := s.acceptWork(t, s.user, "pending")
	s.wire.corruptUpdate = 2
	if err := s.manager.DispatchMany(context.Background(), work.DispatchIDs, 25); err == nil {
		t.Fatal("invalid native proof was accepted")
	}
	if s.head(t).Size != 1 || s.nativeTarget.AdvanceCount() != 1 {
		t.Fatal("structural failure installed the invalid successor or rolled back the verified prefix")
	}
	if _, ok := s.agent.AppliedFor(testTarget, deploymentName("pending")); ok {
		t.Fatal("ordinary target work ran after an incomplete state phase")
	}
	out := s.wire.outcomes()[0]
	if out.State.Complete || len(out.State.Events) != 1 || len(out.Progress.Logs) != 1 || len(out.Progress.Profiles) != 1 {
		t.Fatalf("partial-state result = %+v", out)
	}
	if out.Progress.Logs[0].Checkpoint.Size != 3 || s.nativeManager.AgentHead("verifier-east").Size != 1 {
		t.Fatal("failure feedback conflated log and native progression")
	}
	s.wire.corruptUpdate = 0
	if err := s.manager.DispatchMany(context.Background(), work.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	if s.head(t).Size != 2 || s.nativeTarget.AdvanceCount() != 2 {
		t.Fatal("retry did not resume at the verified prefix")
	}
}

func TestProfileStateExceptionCapacityFailureDoesNotInstallSuccessor(t *testing.T) {
	s := newStateScenario(t, 8, 0)
	carol := stateProducer(t, "carol")
	bad := stateEnrollment(t, carol)
	var body directkey.EnrollmentBody
	if err := json.Unmarshal(bad.Bytes, &body); err != nil {
		t.Fatal(err)
	}
	body.ProofOfPossession[0] ^= 1
	bad.Bytes, _ = protocol.MarshalCanonical(body)
	receipt := s.acceptEnrollment(t, bad, true)
	if err := s.manager.DispatchMany(context.Background(), receipt.DispatchIDs, 25); err == nil {
		t.Fatal("state progression ignored exhausted exception capacity")
	}
	if s.head(t).Size != 0 || s.nativeTarget.ExceptionCount() != 0 || s.nativeTarget.AdvanceCount() != 0 {
		t.Fatal("capacity failure installed native state without a matching exception")
	}
	out := s.wire.outcomes()[0]
	if out.State.Complete || len(out.State.Events) != 0 || len(out.Targets) != 0 || out.Progress.Logs[0].Checkpoint.Size != 1 {
		t.Fatalf("capacity failure = %+v", out)
	}
}

func TestProfileStateProgressPrecedesCompletedTargetRetry(t *testing.T) {
	s := newStateScenario(t, 8, 8)
	alice := stateProducer(t, "alice")
	enrollment := s.acceptEnrollment(t, stateEnrollment(t, alice), false)
	if err := s.manager.DispatchMany(context.Background(), enrollment.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	if s.agent.SuiteApplyCount() != 0 || s.nativeTarget.AdvanceCount() != 1 {
		t.Fatal("fresh lifecycle root was applied again after the state phase")
	}
	work := s.acceptWork(t, alice, "completed")
	if err := s.manager.DispatchMany(context.Background(), work.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	bob := stateProducer(t, "bob")
	s.acceptEnrollment(t, stateEnrollment(t, bob), false)
	retry := s.acceptWork(t, alice, "completed")
	if err := s.manager.DispatchMany(context.Background(), retry.DispatchIDs, 25); err != nil {
		t.Fatal(err)
	}
	if s.head(t).Size != 2 || !s.nativeTarget.HasKey(bob.Principal()) {
		t.Fatal("completed ordinary work skipped required state progression")
	}
}

type stateScenario struct {
	manager       *resourcemanager.Manager
	agent         *deliveryagent.Agent
	nativeManager *statefixture.Manager
	nativeTarget  *statefixture.Target
	wire          *stateWire
	user          *directkey.Producer
}

// inertRegistration exercises common registration without admitting authority.
type inertRegistration struct{}

func (inertRegistration) Commit() {}

func newStateScenario(t *testing.T, pageSize, exceptionCapacity int) *stateScenario {
	t.Helper()
	tenant := testTenantIdentity()
	domain := protocol.TenantEvidenceLog(tenant)
	profile := protocol.ProfileConfig{ProvenanceType: statefixture.ProvenanceType, StateLineage: "initial"}
	digest, _ := profile.Digest()
	authority := protocol.AuthorityConfig{PrincipalAuthority: tenant.PrincipalAuthority, ProvenanceProfiles: []protocol.ProfileConfig{profile}}
	for _, predicate := range []protocol.PredicateType{directkey.PredicateTypeEnrollmentV1, protocol.PredicateTypeDeploymentV1} {
		authority.DeliveryPolicies = append(authority.DeliveryPolicies, protocol.DeliveryPolicy{Match: protocol.PolicyMatch{PredicateType: predicate}, Provenance: protocol.RequirementRequired, LiveCredential: protocol.RequirementNone, RequireEvidenceLog: true, Profiles: []protocol.Digest{digest}})
	}
	trust := protocol.TrustConfiguration{AuthorityRegistry: []protocol.AuthorityConfig{authority}}
	nativeManager, err := statefixture.NewManager(domain, profile.StateLineage, pageSize)
	if err != nil {
		t.Fatal(err)
	}
	nativeTarget, err := statefixture.NewTarget(domain, profile.StateLineage, exceptionCapacity)
	if err != nil {
		t.Fatal(err)
	}
	verifier, err := deliveryagent.NewVerifier(deliveryagent.Config{Targets: []deliveryagent.TargetConfig{{ID: protocol.TargetID(testTarget), Tenant: tenant}}}, func(kind protocol.ProvenanceType) (protocol.TargetAPI, bool) {
		return nativeTarget, kind == statefixture.ProvenanceType
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.Bootstrap(trust); err != nil {
		t.Fatal(err)
	}
	agent, err := deliveryagent.NewAgent(verifier, deliveryagent.NewMemoryApplication())
	if err != nil {
		t.Fatal(err)
	}
	manager, err := resourcemanager.New(resourcemanager.Config{TenantID: testInternalTenant, Tenant: tenant, Trust: trust, Profiles: func(kind protocol.ProvenanceType) (protocol.ResourceManagerAPI, bool) {
		return nativeManager, kind == statefixture.ProvenanceType
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	wire := &stateWire{agent: agent}
	if err := manager.RegisterDeliveryAgent("verifier-east", []protocol.TargetID{testTarget}, wire); err != nil {
		t.Fatal(err)
	}
	return &stateScenario{manager: manager, agent: agent, nativeManager: nativeManager, nativeTarget: nativeTarget, wire: wire}
}

func (s *stateScenario) acceptEnrollment(t *testing.T, evidence protocol.TypedEvidence, compromised bool) resourcemanager.DeliveryReceipt {
	t.Helper()
	receipt, err := s.manager.CommitLifecycle(context.Background(), evidence, func(registration protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
		if compromised {
			return s.nativeManager.PrepareUnverifiedEnrollment(evidence, registration)
		}
		return s.nativeManager.PrepareEnrollment(evidence, registration)
	})
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func (s *stateScenario) acceptWork(t *testing.T, user *directkey.Producer, name string) resourcemanager.DeliveryReceipt {
	t.Helper()
	assertion, err := (protocol.DeploymentAuthorization{DeliveryScope: protocol.DeliveryScope{Tenant: user.Principal().Tenant(), TargetID: testTarget, FullResourceName: deploymentName(name), Generation: 1, Action: protocol.ActionPut}, Manifests: []protocol.TypedManifest{{MediaType: testReplicasMediaType, Bytes: []byte(`{"replicas":3}`)}}}).Assertion()
	if err != nil {
		t.Fatal(err)
	}
	signed, err := user.CreateEvidence(context.Background(), assertion)
	if err != nil {
		t.Fatal(err)
	}
	evidence := statefixture.Evidence(signed)
	receipt, err := s.manager.AcceptDelivery(context.Background(), user.Principal(), evidence)
	if err != nil {
		t.Fatal(err)
	}
	return receipt
}

func (s *stateScenario) head(t *testing.T) protocol.Checkpoint {
	t.Helper()
	checkpoint, err := s.nativeTarget.Checkpoint(context.Background(), protocol.ProfileStateScope{Source: testTenantIdentity(), Lineage: "initial"})
	if err != nil {
		t.Fatal(err)
	}
	native, err := statefixture.DecodeCheckpoint(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	return native.Head
}

func stateProducer(t *testing.T, subject string) *directkey.Producer {
	t.Helper()
	tenant := testTenantIdentity()
	producer, err := directkey.NewProducer(protocol.Principal{Scheme: tenant.Scheme, Authority: tenant.Authority, TenantPartition: tenant.Partition, Subject: protocol.Subject(subject)})
	if err != nil {
		t.Fatal(err)
	}
	return producer
}

func stateEnrollment(t *testing.T, producer *directkey.Producer) protocol.TypedEvidence {
	t.Helper()
	evidence, err := producer.CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	return statefixture.Evidence(evidence)
}

// stateWire is a transport observer around the real verifier. JSON roundtrips
// exercise the wire contract, including errors whose private Go cause is lost.
// It exposes no checkpoint query or producer communication to the RM.
type stateWire struct {
	mu            sync.Mutex
	agent         *deliveryagent.Agent
	requests      []protocol.AgentPackage
	responses     []protocol.DeliveryOutcome
	corruptUpdate int
}

func (w *stateWire) DeliverBatch(ctx context.Context, pkg protocol.AgentPackage) (protocol.DeliveryOutcome, error) {
	raw, err := json.Marshal(pkg)
	if err != nil {
		return protocol.DeliveryOutcome{}, err
	}
	var incoming protocol.AgentPackage
	if err := json.Unmarshal(raw, &incoming); err != nil {
		return protocol.DeliveryOutcome{}, err
	}
	w.mu.Lock()
	w.requests = append(w.requests, incoming)
	corrupt := w.corruptUpdate
	w.mu.Unlock()
	if corrupt > 0 && len(incoming.ProfileUpdates) >= corrupt {
		incoming.ProfileUpdates[corrupt-1].Proof.Bytes = []byte(`{}`)
	}
	outcome, deliveryErr := w.agent.DeliverBatch(ctx, incoming)
	raw, err = json.Marshal(outcome)
	if err != nil {
		return protocol.DeliveryOutcome{}, err
	}
	var outgoing protocol.DeliveryOutcome
	if err := json.Unmarshal(raw, &outgoing); err != nil {
		return protocol.DeliveryOutcome{}, err
	}
	w.mu.Lock()
	w.responses = append(w.responses, outgoing)
	w.mu.Unlock()
	return outgoing, deliveryErr
}

func (w *stateWire) packages() []protocol.AgentPackage {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]protocol.AgentPackage(nil), w.requests...)
}
func (w *stateWire) outcomes() []protocol.DeliveryOutcome {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]protocol.DeliveryOutcome(nil), w.responses...)
}
