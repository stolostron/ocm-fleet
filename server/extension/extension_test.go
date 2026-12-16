package extension_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/stolostron/ocm-fleet/server/extension"
)

// TestAssemblyValueShapes constructs an add-on assembly entirely from the
// public surface. If the extension package stops exposing a symbol an
// out-of-tree assembly needs, this stops compiling.
func TestAssemblyValueShapes(t *testing.T) {
	var assembly extension.AddonAssemblyFunc = func(_ context.Context, deps extension.AddonDeps) ([]extension.AddonSpec, error) {
		_ = deps.Store
		_ = deps.Vault
		_ = deps.InventoryReporter
		_ = deps.DeliveryReporter
		_ = deps.Indexing.Runtime

		spec := extension.AddonSpec{
			Descriptor: extension.AddonDescriptor{
				ID:   extension.AddonID("aws.openshift.open-cluster-management.io"),
				Name: "OpenShift on AWS",
				Capabilities: []extension.Capability{
					extension.InventoryResourceCapability{
						ResourceType: extension.ResourceType("aws.openshift.open-cluster-management.io/Cluster"),
					},
				},
			},
			Connect: extension.ConnectInput{
				Schemas: []extension.ExtensionResourceSchema{{
					ResourceType: extension.ResourceType("aws.openshift.open-cluster-management.io/Cluster"),
					ProtoPackage: "aws.openshift.v1alpha",
					Version:      "v1alpha",
					CollectionID: "clusters",
					Singular:     "Cluster",
					Plural:       "Clusters",
					Inventory:    &extension.InventorySchema{},
				}},
			},
			HTTPMounts: []extension.HTTPMount{{
				Prefix:  "/api/aws-openshift/",
				Handler: http.NotFoundHandler(),
			}},
		}
		return []extension.AddonSpec{spec}, nil
	}
	if assembly == nil {
		t.Fatal("assembly must be constructible from the public surface")
	}
}

func TestTargetServiceConstruction(t *testing.T) {
	svc := extension.NewTargetService(nil)
	if svc == nil {
		t.Fatal("NewTargetService returned nil")
	}
}

func TestKubernetesIndexingSurface(t *testing.T) {
	targetID, err := extension.NewTargetID("aws-openshift-demo")
	if err != nil {
		t.Fatalf("NewTargetID: %v", err)
	}
	target := extension.NewTargetInfo(
		targetID,
		extension.KubernetesTargetType,
		"Demo cluster",
		extension.TargetStateInitializing,
		nil,
		map[string]string{
			extension.PropAPIServer:      "https://api.example:6443",
			extension.PropIndexAllowList: `[{"apiGroups":[""],"resources":["nodes"]}]`,
		},
		[]extension.ManifestType{extension.KubernetesManifestManifestType},
	)
	config, err := extension.IndexConfigFromTarget(target)
	if err != nil {
		t.Fatalf("IndexConfigFromTarget: %v", err)
	}
	if len(config.AllowList) != 1 || len(config.AllowList[0].Resources) != 1 {
		t.Fatalf("AllowList = %#v, want a single nodes entry", config.AllowList)
	}
}
