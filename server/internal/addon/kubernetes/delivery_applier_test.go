package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	k8stesting "k8s.io/client-go/testing"
	"k8s.io/utils/keymutex"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/sqlite"
)

func newTestApplier(t *testing.T, objects ...runtime.Object) *applier {
	t.Helper()
	scheme := runtime.NewScheme()
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"}, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMapList"}, &unstructured.UnstructuredList{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Namespace"}, &unstructured.Unstructured{})
	scheme.AddKnownTypeWithName(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "NamespaceList"}, &unstructured.UnstructuredList{})

	client := dynamicfake.NewSimpleDynamicClient(scheme, objects...)

	apiGroupResources := []*restmapper.APIGroupResources{
		{
			Group: metav1.APIGroup{
				Name: "",
				Versions: []metav1.GroupVersionForDiscovery{
					{GroupVersion: "v1", Version: "v1"},
				},
			},
			VersionedResources: map[string][]metav1.APIResource{
				"v1": {
					{
						Name:       "configmaps",
						Kind:       "ConfigMap",
						Namespaced: true,
						Group:      "",
						Version:    "v1",
					},
					{
						Name:       "namespaces",
						Kind:       "Namespace",
						Namespaced: false,
						Group:      "",
						Version:    "v1",
					},
				},
			},
		},
	}

	mapper := restmapper.NewDiscoveryRESTMapper(apiGroupResources)
	return &applier{
		client: client, mapper: mapper, store: &sqlite.Store{DB: sqlite.OpenTestDB(t)},
		locks: keymutex.NewHashed(0), targetID: "t1", deliveryID: "creator:t1",
	}
}

func TestApplier_Delete(t *testing.T) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"})
	obj.SetNamespace("default")
	obj.SetName("test-cm")
	obj.SetResourceVersion("12")

	ap := newOwnedTestApplier(t, obj.DeepCopy())

	raw, _ := json.Marshal(obj)
	if left, err := ap.deleteObject(t.Context(), raw, false); err != nil || left != "" {
		t.Fatalf("delete: %q, %v", left, err)
	}
	actions := ap.client.(*dynamicfake.FakeDynamicClient).Actions()
	opts := actions[len(actions)-1].(k8stesting.DeleteAction).GetDeleteOptions()
	if opts.Preconditions == nil || opts.Preconditions.UID == nil || *opts.Preconditions.UID != "uid-test-cm" ||
		opts.Preconditions.ResourceVersion == nil || *opts.Preconditions.ResourceVersion != "12" {
		t.Fatalf("delete did not require the UID and version checked: %+v", opts.Preconditions)
	}
}

func TestApplier_NoRemovalAfterAnotherOwnerClaimsTheObject(t *testing.T) {
	for _, owner := range []string{"application", "controller"} {
		t.Run(owner, func(t *testing.T) {
			raw, obj := configMapManifest("claimed")
			if owner == "application" {
				obj.SetManagedFields([]metav1.ManagedFieldsEntry{
					{Manager: fieldManager, Operation: metav1.ManagedFieldsOperationApply},
					{Manager: "another-applier", Operation: metav1.ManagedFieldsOperationApply},
				})
			} else {
				obj.SetOwnerReferences([]metav1.OwnerReference{{APIVersion: "v1", Kind: "ConfigMap", Name: "other", UID: "other"}})
			}
			ap := newOwnedTestApplier(t, obj)
			if left, err := ap.deleteObject(t.Context(), raw, false); err != nil || left == "" {
				t.Fatalf("removing a claimed object = %q, %v", left, err)
			}
		})
	}
}

func TestApplier_Delete_NotFound(t *testing.T) {
	ap := newTestApplier(t) // no objects

	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"})
	obj.SetNamespace("default")
	obj.SetName("nonexistent")

	raw, _ := json.Marshal(obj)
	if _, err := ap.deleteObject(t.Context(), raw, false); err != nil {
		t.Fatalf("delete of non-existent resource should not error: %v", err)
	}
}

func TestApplier_SharedManagerDoesNotAuthorizeRemoval(t *testing.T) {
	for _, stored := range []bool{false, true} {
		raw, obj := configMapManifest("shared")
		obj.SetUID("created-by-another-delivery")
		obj.SetResourceVersion("17")
		obj.SetManagedFields([]metav1.ManagedFieldsEntry{{
			Manager: "resource-manager", Operation: metav1.ManagedFieldsOperationApply,
		}})
		ap := newTestApplier(t, obj)
		left, err := ap.deleteObject(t.Context(), raw, stored)
		if err != nil || left == "" {
			t.Errorf("stored=%v: removal = %q, %v; want the unowned object left in place", stored, left, err)
		}
		if _, err := ap.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}).
			Namespace("default").Get(t.Context(), "shared", metav1.GetOptions{}); err != nil {
			t.Errorf("stored=%v: the other delivery's object was not preserved: %v", stored, err)
		}
	}
}

func TestApplier_Delete_DefaultsEmptyNamespace(t *testing.T) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"})
	obj.SetName("no-ns-cm")
	// Namespace intentionally unset — delete should treat it as "default".

	seeded := obj.DeepCopy()
	seeded.SetNamespace("default")
	ap := newOwnedTestApplier(t, seeded)

	raw, _ := json.Marshal(obj)
	if left, err := ap.deleteObject(t.Context(), raw, false); err != nil || left != "" {
		t.Fatalf("delete with empty namespace: %q, %v", left, err)
	}
}

func TestApplier_Delete_ClusterScoped(t *testing.T) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Namespace"})
	obj.SetName("team-a")

	ap := newOwnedTestApplier(t, obj.DeepCopy())
	raw, _ := json.Marshal(obj)
	if left, err := ap.deleteObject(t.Context(), raw, false); err != nil || left != "" {
		t.Fatalf("delete cluster-scoped: %q, %v", left, err)
	}
}

func TestApplier_Delete_InvalidJSON(t *testing.T) {
	ap := newTestApplier(t)
	_, err := ap.deleteObject(t.Context(), json.RawMessage(`{not-json`), false)
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestApplier_Delete_UnknownGVK(t *testing.T) {
	ap := newTestApplier(t)
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"})
	obj.SetName("w1")
	raw, _ := json.Marshal(obj)
	_, err := ap.deleteObject(t.Context(), raw, false)
	if err == nil {
		t.Fatal("expected error for unknown GVK")
	}
}

func TestApplier_Apply_InvalidJSON(t *testing.T) {
	ap := newTestApplier(t)
	err := ap.apply(context.Background(), json.RawMessage(`{not-json`))
	if err == nil {
		t.Fatal("expected error for invalid JSON")
	}
}

func TestApplier_Apply_UnknownGVK(t *testing.T) {
	ap := newTestApplier(t)
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "example.com", Version: "v1", Kind: "Widget"})
	obj.SetName("w1")
	raw, _ := json.Marshal(obj)
	err := ap.apply(context.Background(), raw)
	if err == nil {
		t.Fatal("expected error for unknown GVK")
	}
}

func TestApplier_ExclusiveCreationRequiredForRemoval(t *testing.T) {
	for _, tc := range []struct {
		kind, namespace, path string
	}{
		{"ConfigMap", "team", "/api/v1/namespaces/team/configmaps/item"},
		{"ConfigMap", "", "/api/v1/namespaces/default/configmaps/item"},
		{"Namespace", "", "/api/v1/namespaces/item"},
	} {
		t.Run(tc.kind+"/"+tc.namespace, func(t *testing.T) {
			raw := rawObject("v1", tc.kind, tc.namespace, "item")
			var live unstructured.Unstructured
			if err := live.UnmarshalJSON(raw); err != nil {
				t.Fatal(err)
			}
			if tc.kind == "ConfigMap" && tc.namespace == "" {
				live.SetNamespace("default")
			}
			live.SetUID("first")
			ap := newTestApplier(t, &live)
			var applied atomic.Bool
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPatch || r.URL.Path != tc.path || r.Header.Get("Content-Type") != string(types.ApplyPatchType) ||
					r.URL.Query().Get("fieldManager") != "resource-manager" || r.URL.Query().Has("force") {
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				if !applied.Swap(true) {
					w.WriteHeader(http.StatusCreated)
				}
				fmt.Fprintf(w, `{"apiVersion":"v1","kind":%q,"metadata":{"name":"item","uid":"first"}}`, tc.kind)
			}))
			t.Cleanup(server.Close)
			var err error
			ap.rest, err = rest.UnversionedRESTClientFor(dynamic.ConfigFor(&rest.Config{Host: server.URL}))
			if err != nil {
				t.Fatal(err)
			}
			if err := ap.apply(t.Context(), raw); err != nil {
				t.Fatal(err)
			}
			gvr, ns, err := ap.resolveResource(&live)
			if err != nil {
				t.Fatal(err)
			}
			if owns, err := ap.owns(t.Context(), ap.objectKey(gvr, ns, live.GetName()), live.GetUID()); err != nil || !owns {
				t.Fatalf("creation did not establish ownership: %v", err)
			}
			other := *ap
			other.deliveryID = "other:t1"
			if err := other.apply(t.Context(), raw); err != nil {
				t.Fatal(err)
			}
			for _, stored := range []bool{true, false} {
				if left, err := other.deleteObject(t.Context(), raw, stored); err != nil || left == "" {
					t.Fatalf("another delivery's removal = %q, %v", left, err)
				}
			}
			if left, err := ap.deleteObject(t.Context(), raw, false); err != nil || left == "" {
				t.Fatalf("creator's removal of a shared object = %q, %v", left, err)
			}
		})
	}
}

func TestApplier_CompetingWriteWithLostResponseCannotLeaveDeleteAuthority(t *testing.T) {
	raw, obj := configMapManifest("shared")
	ap := newOwnedTestApplier(t, obj)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The server accepted the request but the client cannot know whether it committed.
		http.Error(w, "upstream disconnected", http.StatusBadGateway)
	}))
	t.Cleanup(server.Close)
	other := *ap
	other.deliveryID = "other:t1"
	var err error
	other.rest, err = rest.UnversionedRESTClientFor(dynamic.ConfigFor(&rest.Config{Host: server.URL}))
	if err != nil {
		t.Fatal(err)
	}
	if err := other.apply(t.Context(), raw); err == nil {
		t.Fatal("expected a failed apply")
	}
	if left, err := ap.deleteObject(t.Context(), raw, false); err != nil || left == "" {
		t.Fatalf("original creator removed a possibly shared object: %q, %v", left, err)
	}
}

// configMapManifest returns a ConfigMap manifest and the object to seed
// a fake cluster with.
func configMapManifest(name string) (json.RawMessage, *unstructured.Unstructured) {
	obj := &unstructured.Unstructured{}
	obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"})
	obj.SetNamespace("default")
	obj.SetName(name)
	raw, _ := json.Marshal(obj)
	return raw, obj
}

func newOwnedTestApplier(t *testing.T, objects ...*unstructured.Unstructured) *applier {
	t.Helper()
	ap := newTestApplier(t)
	for _, obj := range objects {
		obj.SetUID(types.UID("uid-" + obj.GetName()))
		gvr, ns, err := ap.resolveResource(obj)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := ap.client.Resource(gvr).Namespace(ns).Create(t.Context(), obj, metav1.CreateOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := ap.recordCreation(t.Context(), ap.objectKey(gvr, ns, obj.GetName()), obj.GetUID()); err != nil {
			t.Fatal(err)
		}
	}
	return ap
}

// forbid makes the fake cluster refuse verb on ConfigMaps, the way a
// cluster refuses a credential that lacks the right: whether or not
// the object exists.
func forbid(ap *applier, verb string) {
	ap.client.(*dynamicfake.FakeDynamicClient).PrependReactor(verb, "configmaps", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "", errors.New("not allowed"))
	})
}

func TestApplier_DeleteWithStoredCredential(t *testing.T) {
	ctx := context.Background()

	t.Run("allowed delete removes the object", func(t *testing.T) {
		raw, obj := configMapManifest("cm")
		ap := newOwnedTestApplier(t, obj)
		unseen, err := ap.deleteObject(ctx, raw, true)
		if err != nil || unseen != "" {
			t.Fatalf("delete = %q, %v", unseen, err)
		}
		if _, err := ap.client.Resource(schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}).Namespace("default").Get(ctx, "cm", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
			t.Fatalf("object still there: %v", err)
		}
	})

	t.Run("forbidden delete of an object that is not there is nothing to remove", func(t *testing.T) {
		raw, _ := configMapManifest("never-created")
		ap := newTestApplier(t)
		forbid(ap, "delete")
		unseen, err := ap.deleteObject(ctx, raw, true)
		if err != nil || unseen != "" {
			t.Fatalf("delete = %q, %v; want success: a deployment the cluster refused at creation must be deletable", unseen, err)
		}
	})

	t.Run("a kind the credential cannot read is left and named", func(t *testing.T) {
		raw, obj := configMapManifest("out-of-reach")
		ap := newOwnedTestApplier(t, obj)
		forbid(ap, "get")
		unseen, err := ap.deleteObject(ctx, raw, true)
		if err != nil {
			t.Fatalf("delete: %v", err)
		}
		if unseen != "ConfigMap default/out-of-reach (the stored credential may neither read nor delete it)" {
			t.Fatalf("unseen = %q, want the object named with the reason", unseen)
		}
	})

	t.Run("forbidden delete of an object that is there and readable is an error", func(t *testing.T) {
		raw, obj := configMapManifest("present")
		ap := newOwnedTestApplier(t, obj)
		forbid(ap, "delete")
		unseen, err := ap.deleteObject(ctx, raw, true)
		if !apierrors.IsForbidden(err) || unseen != "" {
			t.Fatalf("delete = %q, %v; want the cluster's refusal", unseen, err)
		}
		if deliveryStateForError(err) != domain.DeliveryStateAuthFailed {
			t.Errorf("the refusal is not reported as an authorization failure")
		}
	})

	t.Run("with a caller's credential a forbidden read stays an error", func(t *testing.T) {
		raw, obj := configMapManifest("unreadable")
		ap := newOwnedTestApplier(t, obj)
		forbid(ap, "get")
		if _, err := ap.deleteObject(ctx, raw, false); !apierrors.IsForbidden(err) {
			t.Fatalf("delete = %v; want the refusal, so that someone with more rights can resume", err)
		}
	})

	t.Run("with a caller's credential a forbidden delete stays an error", func(t *testing.T) {
		raw, obj := configMapManifest("present")
		ap := newOwnedTestApplier(t, obj)
		forbid(ap, "delete")
		if _, err := ap.deleteObject(ctx, raw, false); !apierrors.IsForbidden(err) {
			t.Fatalf("delete = %v; want the refusal, so that someone with more rights can resume", err)
		}
	})
}

// A removal can be dispatched for a delivery that failed before it
// applied anything. Its manifest then names an object another manager
// wrote, and deleting it by name would take that object away: the
// removal leaves it, and says so.
func TestApplier_Delete_LeavesAnObjectWrittenByAnotherManager(t *testing.T) {
	raw, obj := configMapManifest("shared")
	obj.SetManagedFields([]metav1.ManagedFieldsEntry{{
		Manager:   "work-agent",
		Operation: metav1.ManagedFieldsOperationApply,
	}})
	ap := newTestApplier(t, obj)
	gvr := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}

	if _, err := ap.deleteObject(t.Context(), raw, false); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, err := ap.client.Resource(gvr).Namespace("default").Get(context.Background(), "shared", metav1.GetOptions{}); err != nil {
		t.Fatalf("the object another manager wrote was removed: %v", err)
	}

	left, err := ap.deleteObject(t.Context(), raw, true)
	if err != nil {
		t.Fatalf("delete with the stored credential: %v", err)
	}
	if left != "ConfigMap default/shared (no exclusive creation receipt for this delivery)" {
		t.Fatalf("left = %q, want the object named with the reason", left)
	}
	if _, err := ap.client.Resource(gvr).Namespace("default").Get(context.Background(), "shared", metav1.GetOptions{}); err != nil {
		t.Fatalf("the object another manager wrote was removed: %v", err)
	}
}

// The object a removal names is described the way it reads on the
// cluster: cluster-scoped objects carry no namespace, and a namespaced
// manifest without one names the namespace it was resolved to.
func TestApplier_Delete_NamesWhatItLeaves(t *testing.T) {
	ctx := context.Background()

	t.Run("cluster-scoped", func(t *testing.T) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Namespace"})
		obj.SetName("team-b")
		obj.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "work-agent", Operation: metav1.ManagedFieldsOperationApply}})
		ap := newTestApplier(t, obj)
		raw, _ := json.Marshal(obj)
		left, err := ap.deleteObject(ctx, raw, true)
		if err != nil {
			t.Fatalf("delete: %v", err)
		}
		if left != "Namespace team-b (no exclusive creation receipt for this delivery)" {
			t.Fatalf("left = %q", left)
		}
	})

	t.Run("namespaced without a namespace names default", func(t *testing.T) {
		obj := &unstructured.Unstructured{}
		obj.SetGroupVersionKind(schema.GroupVersionKind{Group: "", Version: "v1", Kind: "ConfigMap"})
		obj.SetName("shared-cm")
		seeded := obj.DeepCopy()
		seeded.SetNamespace("default")
		seeded.SetManagedFields([]metav1.ManagedFieldsEntry{{Manager: "work-agent", Operation: metav1.ManagedFieldsOperationApply}})
		ap := newTestApplier(t, seeded)
		raw, _ := json.Marshal(obj)
		left, err := ap.deleteObject(ctx, raw, true)
		if err != nil {
			t.Fatalf("delete: %v", err)
		}
		if left != "ConfigMap default/shared-cm (no exclusive creation receipt for this delivery)" {
			t.Fatalf("left = %q", left)
		}
	})
}

func TestDeleteWithStoredCredential_GoesOnPastWhatItCannotReach(t *testing.T) {
	ctx := context.Background()
	first, firstObj := configMapManifest("first")
	second, secondObj := configMapManifest("second")
	ap := newOwnedTestApplier(t, firstObj, secondObj)
	gvr := schema.GroupVersionResource{Version: "v1", Resource: "configmaps"}
	// Only the first object is out of reach.
	ap.client.(*dynamicfake.FakeDynamicClient).PrependReactor("*", "configmaps", func(action k8stesting.Action) (bool, runtime.Object, error) {
		named, ok := action.(interface{ GetName() string })
		if ok && named.GetName() == "first" && (action.GetVerb() == "delete" || action.GetVerb() == "get") {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "configmaps"}, "first", errors.New("not allowed"))
		}
		return false, nil, nil
	})

	unseen, err := ap.deleteAll(ctx, []domain.Manifest{{Raw: first}, {Raw: second}}, true)
	if err != nil {
		t.Fatalf("deleteWithStoredCredential: %v", err)
	}
	if len(unseen) != 1 || unseen[0] != "ConfigMap default/first (the stored credential may neither read nor delete it)" {
		t.Fatalf("unseen = %v", unseen)
	}
	if _, err := ap.client.Resource(gvr).Namespace("default").Get(ctx, "second", metav1.GetOptions{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the object after the unreachable one was not removed: %v", err)
	}
}
