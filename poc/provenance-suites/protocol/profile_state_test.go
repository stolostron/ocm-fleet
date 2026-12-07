package protocol

import (
	"encoding/json"
	"fmt"
	"testing"
)

func TestRecoveryScopeSelectorsBoundTheCombinedNamespaces(t *testing.T) {
	state := ProfileStateID{ProvenanceType: "state-test/v1", Scope: ProfileStateScope{Source: testLogDomain().Tenant, Lineage: "initial"}}
	checkpoint, err := NewProfileCheckpoint(state.ProvenanceType, state.Scope, "application/test-root", []byte("root"))
	if err != nil {
		t.Fatal(err)
	}
	pkg := AgentPackage{ProfileStates: []ProfileStateID{state}, ProfileUpdates: []ProfileStateUpdate{{From: checkpoint}}}
	scopes, err := pkg.StateScopes()
	if err != nil || len(scopes) != 1 || scopes[0] != state {
		t.Fatalf("explicit and implied scope = %+v, %v", scopes, err)
	}
	pkg.ProfileStates = append(pkg.ProfileStates, state)
	if _, err := pkg.StateScopes(); err == nil {
		t.Fatal("accepted duplicate explicit recovery selectors")
	}
	pkg.ProfileStates = nil
	for i := range MaxProfileStateScopes {
		other := state
		other.Scope.Lineage = fmt.Sprintf("lineage-%d", i)
		pkg.ProfileStates = append(pkg.ProfileStates, other)
	}
	if _, err := pkg.StateScopes(); err == nil {
		t.Fatal("separate explicit and update lists bypassed the combined scope budget")
	}
	pkg.ProfileUpdates = nil
	if scopes, err := pkg.StateScopes(); err != nil || len(scopes) != MaxProfileStateScopes {
		t.Fatal("rejected the supported scope bound")
	}
}

func TestProfileCheckpointOwnsItsBoundedPayload(t *testing.T) {
	scope := ProfileStateScope{Source: testLogDomain().Tenant, Lineage: "initial"}
	payload := []byte("root")
	checkpoint, err := NewProfileCheckpoint("state-test/v1", scope, "application/test-root", payload)
	if err != nil {
		t.Fatal(err)
	}
	payload[0] = 'X'
	returned := checkpoint.Payload()
	returned[0] = 'Y'
	if string(checkpoint.Payload()) != "root" {
		t.Fatal("checkpoint payload aliases caller-owned bytes")
	}
	encoded, err := json.Marshal(checkpoint)
	if err != nil {
		t.Fatal(err)
	}
	var roundtrip ProfileCheckpoint
	if err := json.Unmarshal(encoded, &roundtrip); err != nil || !checkpoint.Equal(roundtrip) {
		t.Fatalf("roundtrip = %+v, %v", roundtrip, err)
	}
	if _, err := NewProfileCheckpoint("state-test/v1", scope, "application/test-root", make([]byte, MaxProfileCheckpointBytes+1)); err == nil {
		t.Fatal("accepted an oversized checkpoint")
	}
	if err := json.Unmarshal([]byte(`{"provenance_type":"state-test/v1","payload":"cm9vdA=="}`), &roundtrip); err == nil {
		t.Fatal("accepted an unscoped wire checkpoint")
	}
}

func TestRejectedLifecycleCheckCannotExposeAuthenticatedEvidence(t *testing.T) {
	check := RejectedLifecycle(NewFailure(FailureRejected, "invalid enrollment", nil))
	if _, ok := check.Verified(); ok || check.Rejection() == nil {
		t.Fatal("rejected lifecycle check exposes an authenticated result")
	}
	if err := (LifecycleCheck{}).Validate(); err == nil {
		t.Fatal("accepted an uninitialized lifecycle outcome")
	}
	if err := RejectedLifecycle(NewFailure(FailureAborted, "store unavailable", nil)).Validate(); err == nil {
		t.Fatal("operational abort became a semantic exception candidate")
	}
}

func TestRequiredProfileStateUpdateMustChangeCheckpoint(t *testing.T) {
	scope := ProfileStateScope{Source: testLogDomain().Tenant, Lineage: "initial"}
	checkpoint, err := NewProfileCheckpoint("state-test/v1", scope, "application/test-root", []byte("root"))
	if err != nil {
		t.Fatal(err)
	}
	update := ProfileStateUpdate{From: checkpoint, To: checkpoint, Statement: EvidenceRef(DigestBytes([]byte("event"))), Proof: StateUpdateProof{MediaType: "application/test-proof"}}
	if err := update.Validate(); err == nil {
		t.Fatal("required update can promise progress without changing state")
	}
}
