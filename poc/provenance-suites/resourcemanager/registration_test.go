package resourcemanager

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/stolostron/ocm-fleet/poc/provenance-suites/directkey"
	"github.com/stolostron/ocm-fleet/poc/provenance-suites/protocol"
)

func TestFirstRegistrationIsInertAndLifecycleReusesItsCanonicalOccurrence(t *testing.T) {
	manager, err := New(Config{TenantID: "internal", Tenant: managerTestTenant(), Trust: managerTestTrust()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	principal := mustAliceProducer(t).Principal()
	principal.Subject = "bob"
	bob, err := directkey.NewProducer(principal)
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := bob.CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the shared registrar without authorizing a lifecycle mutation.
	// Other requests can register evidence before its introducing API call.
	manager.mu.Lock()
	_, err = manager.commitAcceptanceLocked([]protocol.TypedEvidence{evidence}, "unused-target", nil, false)
	manager.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if _, retained := manager.profile.PublicKey(principal); retained {
		t.Fatal("first log registration changed native authority")
	}
	identity, _ := evidence.Identity()
	position, found := manager.EvidenceLogPosition(identity)
	if !found || position.Index != 0 || position.Domain != protocol.TenantEvidenceLog(principal.Tenant()) {
		t.Fatalf("canonical registration = %+v, %t", position, found)
	}
	prepared := false
	_, err = manager.CommitLifecycle(context.Background(), evidence, func(registration protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
		prepared = true
		leaf, _ := protocol.LeafHash(identity)
		encoded, _ := protocol.EncodeDigest(leaf)
		if registration.Position == nil || *registration.Position != position || registration.Evidence != protocol.EvidenceRef(identity) || registration.LeafHash != encoded {
			t.Fatalf("lifecycle preparation lost canonical C/leaf: %+v", registration)
		}
		transition, err := manager.profile.PrepareEnrollment(evidence)
		if err != nil {
			return nil, err
		}
		return lifecycleCommit(func() { manager.profile.CommitEnrollment(transition) }), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	key, retained := manager.profile.PublicKey(principal)
	if !prepared || !retained || !bytes.Equal(key, bob.PublicKey()) || manager.EvidenceLogSize() != 1 {
		t.Fatal("lifecycle admission did not reuse registration while committing native authority")
	}
}

func TestFailedLifecyclePreparationCommitsNothing(t *testing.T) {
	manager, err := New(Config{TenantID: "internal", Tenant: managerTestTenant(), Trust: managerTestTrust()}, nil)
	if err != nil {
		t.Fatal(err)
	}
	alice := mustAliceProducer(t)
	evidence, err := alice.DirectKey().CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	preparationFailure := errors.New("cannot construct native successor")
	_, err = manager.CommitLifecycle(context.Background(), evidence, func(registration protocol.EvidenceRegistration) (protocol.PreparedLifecycleMutation, error) {
		if registration.Position == nil || registration.Position.Index != 0 {
			t.Fatal("preparation did not receive the assigned occurrence")
		}
		if _, err := manager.profile.PrepareEnrollment(evidence); err != nil {
			return nil, err
		}
		return nil, preparationFailure
	})
	if !errors.Is(err, preparationFailure) {
		t.Fatalf("preparation failure = %v", err)
	}
	identity, _ := evidence.Identity()
	if _, stored := manager.Evidence(identity); stored {
		t.Fatal("failed preparation stored evidence")
	}
	if _, retained := manager.profile.PublicKey(alice.Principal()); retained {
		t.Fatal("failed preparation changed native authority")
	}
	if manager.EvidenceLogSize() != 0 || len(manager.deliveries) != 0 || len(manager.dispatches) != 0 || manager.nextDeliveryID != 0 || manager.nextDispatchID != 0 {
		t.Fatal("failed preparation changed log or outbox state")
	}
}

func TestTypedEnrollmentUsesTheInstalledDirectKeyImplementation(t *testing.T) {
	native := directkey.NewManager()
	manager, err := New(Config{TenantID: "internal", Tenant: managerTestTenant(), Trust: managerTestTrust(), Profiles: func(kind protocol.ProvenanceType) (protocol.ResourceManagerAPI, bool) {
		return native, kind == native.ProvenanceType()
	}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	alice := mustAliceProducer(t)
	enrollment, err := alice.DirectKey().CreateEnrollment()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.AcceptDirectKeyEnrollment(context.Background(), alice.Principal(), enrollment); err != nil {
		t.Fatal(err)
	}
	if _, retained := native.PublicKey(alice.Principal()); !retained {
		t.Fatal("typed admission mutated a hidden implementation instead of the installed profile")
	}
}
