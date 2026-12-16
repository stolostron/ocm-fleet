package application_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stolostron/ocm-fleet/server/internal/application"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/sqlite"
)

func TestTargetServiceMarkReadyPreservesRegisteredTargetMetadata(t *testing.T) {
	store := &sqlite.Store{DB: sqlite.OpenTestDB(t)}
	service := &application.TargetService{Store: store}
	target := domain.NewTargetInfo(
		"cluster-target",
		"kubernetes",
		"cluster-a",
		domain.TargetStateInitializing,
		map[string]string{"provider": "aws"},
		map[string]string{"api_server": "https://api.cluster-a.example.com:6443"},
		[]domain.ManifestType{"kubernetes.resource"},
	)
	if err := service.Register(context.Background(), target); err != nil {
		t.Fatalf("Register: %v", err)
	}

	if err := service.MarkReady(context.Background(), target.ID()); err != nil {
		t.Fatalf("MarkReady: %v", err)
	}
	got, err := service.Get(context.Background(), target.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.State() != domain.TargetStateReady ||
		got.Name() != target.Name() ||
		got.Type() != target.Type() ||
		got.Properties()["api_server"] != target.Properties()["api_server"] ||
		got.Labels()["provider"] != "aws" {
		t.Fatalf("updated target = %#v, want original metadata with Ready state", got)
	}
}

func TestTargetServiceRegisterOrUpdateReconcilesDriftedDeclaration(t *testing.T) {
	store := &sqlite.Store{DB: sqlite.OpenTestDB(t)}
	service := &application.TargetService{Store: store}
	existing := domain.NewTargetInfo(
		"cluster-target",
		"kubernetes",
		"cluster-a",
		domain.TargetStateReady,
		map[string]string{"provider": "aws"},
		map[string]string{
			"api_server":       "https://api.cluster-a.example.com:6443",
			"index_allow_list": `[{"apiGroups":[""],"resources":["nodes"]}]`,
		},
		[]domain.ManifestType{"kubernetes.resource"},
	)
	if err := service.Register(context.Background(), existing); err != nil {
		t.Fatalf("Register: %v", err)
	}

	// The registrar redeclares the target with a widened inventory
	// allow-list and an added label, but has not observed the stored
	// state, so its declaration still carries Initializing.
	redeclared := domain.NewTargetInfo(
		existing.ID(),
		existing.Type(),
		existing.Name(),
		domain.TargetStateInitializing,
		map[string]string{"provider": "aws", "aws.region": "us-west-2"},
		map[string]string{
			"api_server":       "https://api.cluster-a.example.com:6443",
			"index_allow_list": `[{"apiGroups":[""],"resources":["nodes","pods","namespaces"]}]`,
		},
		[]domain.ManifestType{"kubernetes.resource"},
	)
	created, err := service.RegisterOrUpdate(context.Background(), redeclared)
	if err != nil {
		t.Fatalf("RegisterOrUpdate: %v", err)
	}
	if created {
		t.Fatal("RegisterOrUpdate reported a new target for an existing one")
	}

	got, err := service.Get(context.Background(), existing.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.State() != domain.TargetStateReady {
		t.Fatalf("reconciled state = %q, want Ready preserved", got.State())
	}
	if got.Properties()["index_allow_list"] != redeclared.Properties()["index_allow_list"] {
		t.Fatalf("reconciled allow list = %q, want the redeclared one", got.Properties()["index_allow_list"])
	}
	if got.Labels()["aws.region"] != "us-west-2" {
		t.Fatalf("reconciled labels = %#v, want the redeclared labels", got.Labels())
	}

	tx, err := store.BeginReadOnly(context.Background())
	if err != nil {
		t.Fatalf("BeginReadOnly: %v", err)
	}
	defer tx.RollbackOnExit()
	item, err := tx.Inventory().Get(context.Background(), got.InventoryItemID())
	if err != nil {
		t.Fatalf("get registrar-derived inventory item: %v", err)
	}
	if !strings.Contains(string(item.Properties()), "pods") {
		t.Fatalf("inventory item properties = %s, want the reconciled declaration", item.Properties())
	}
}

func TestTargetServiceRegisterOrUpdateRejectsIdentityDrift(t *testing.T) {
	store := &sqlite.Store{DB: sqlite.OpenTestDB(t)}
	service := &application.TargetService{Store: store}
	existing := domain.NewTargetInfo(
		"cluster-target",
		"kubernetes",
		"cluster-a",
		domain.TargetStateReady,
		nil,
		map[string]string{"api_server": "https://api.cluster-a.example.com:6443"},
		nil,
	)
	if err := service.Register(context.Background(), existing); err != nil {
		t.Fatalf("Register: %v", err)
	}

	renamed := domain.NewTargetInfo(
		existing.ID(),
		existing.Type(),
		"cluster-b",
		existing.State(),
		existing.Labels(),
		existing.Properties(),
		nil,
	)
	if _, err := service.RegisterOrUpdate(context.Background(), renamed); err == nil {
		t.Fatal("RegisterOrUpdate accepted a target name change")
	}

	got, err := service.Get(context.Background(), existing.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Name() != "cluster-a" {
		t.Fatalf("target name = %q, want the unchanged identity", got.Name())
	}
}
