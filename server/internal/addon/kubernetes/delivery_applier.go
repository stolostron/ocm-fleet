package kubernetes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/restmapper"
	"k8s.io/utils/keymutex"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

const fieldManager = "resource-manager"

// applier wraps a dynamic client and REST mapper for SSA.
type applier struct {
	client     dynamic.Interface
	rest       rest.Interface
	mapper     meta.RESTMapper
	store      domain.Store
	locks      keymutex.KeyMutex
	targetID   domain.TargetID
	deliveryID domain.DeliveryID
	// guard, when set, names the objects a removal leaves as they are
	// (see [DeliveryGuard]).
	guard ObjectGuard
}

// newApplier builds an applier from a REST config by creating
// a discovery client, dynamic client, and deferred REST mapper.
func (a *DeliveryAgent) newApplier(cfg *rest.Config, targetID domain.TargetID, id domain.DeliveryID) (*applier, error) {
	dc, err := discovery.NewDiscoveryClientForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("create discovery client: %w", err)
	}

	client, err := rest.UnversionedRESTClientFor(dynamic.ConfigFor(cfg))
	if err != nil {
		return nil, fmt.Errorf("create dynamic client: %w", err)
	}

	mapper := restmapper.NewDeferredDiscoveryRESTMapper(memory.NewMemCacheClient(dc))

	return &applier{
		client: dynamic.New(client), rest: client, mapper: mapper,
		store: a.ownershipStore, locks: a.objectLocks, targetID: targetID, deliveryID: id,
	}, nil
}

// resolveResource maps obj to a resource, defaulting
// namespaced resources with an empty namespace to "default" and returning
// the namespace it resolved to ("" for cluster-scoped resources).
func (a *applier) resolveResource(obj *unstructured.Unstructured) (schema.GroupVersionResource, string, error) {
	gvk := obj.GroupVersionKind()
	mapping, err := a.mapper.RESTMapping(gvk.GroupKind(), gvk.Version)
	if err != nil {
		return schema.GroupVersionResource{}, "", fmt.Errorf("resolve GVR for %s: %w", gvk, err)
	}
	if mapping.Scope.Name() == meta.RESTScopeNameNamespace {
		ns := obj.GetNamespace()
		if ns == "" {
			ns = "default"
		}
		return mapping.Resource, ns, nil
	}
	return mapping.Resource, "", nil
}

// apply delivers the given raw JSON manifest without forcing field ownership.
// Namespaced resources default to the "default" namespace when unset.
func (a *applier) apply(ctx context.Context, raw json.RawMessage) (err error) {
	obj := &unstructured.Unstructured{}
	if err := obj.UnmarshalJSON(raw); err != nil {
		return fmt.Errorf("parse manifest: %w", err)
	}

	gvr, ns, err := a.resolveResource(obj)
	if err != nil {
		return err
	}
	if a.store == nil || a.deliveryID == "" || a.targetID == "" {
		return errors.New("apply requires a target, delivery ID and ownership store")
	}
	key := a.objectKey(gvr, ns, obj.GetName())
	a.locks.LockKey(key)
	defer a.unlockObject(key, &err)

	if err := a.retireCompetingReceipt(ctx, key); err != nil {
		return err
	}

	// The dynamic Patch helper discards the HTTP status. Only a 201 proves
	// creation; a GET before apply would race another writer creating the name.
	var status int
	var applied unstructured.Unstructured
	err = a.rest.Patch(types.ApplyPatchType).
		AbsPath(dynamic.LegacyAPIPathResolverFunc(obj.GroupVersionKind()), gvr.Group, gvr.Version).
		NamespaceIfScoped(ns, ns != "").Resource(gvr.Resource).Name(obj.GetName()).
		Param("fieldManager", fieldManager).Body([]byte(raw)).
		Do(ctx).StatusCode(&status).Into(&applied)
	if err != nil {
		return fmt.Errorf("apply %s %s/%s: %w", obj.GetKind(), ns, obj.GetName(), err)
	}
	if status == http.StatusCreated {
		return a.recordCreation(ctx, key, applied.GetUID())
	}
	return nil
}

const createdObjectType domain.InventoryItemType = "kubernetes.created-object"

type creationReceipt struct {
	UID types.UID `json:"uid"`
}

// Different API versions can address the same object.
func (a *applier) objectKey(gvr schema.GroupVersionResource, ns, name string) string {
	return fmt.Sprintf("%s/%s/%s/%s", a.targetID, gvr.GroupResource(), ns, name)
}

func (a *applier) unlockObject(key string, err *error) {
	if unlockErr := a.locks.UnlockKey(key); unlockErr != nil {
		*err = errors.Join(*err, fmt.Errorf("unlock object %s: %w", key, unlockErr))
	}
}

func receiptID(key string) domain.InventoryItemID {
	return domain.InventoryItemID("kubernetes-created:" + key)
}

// Relinquish exclusive cleanup before sending another delivery's apply.
// A lost response could mean the write succeeded. Waiting until after
// the PATCH would also leave an unsafe window if the store went down.
func (a *applier) retireCompetingReceipt(ctx context.Context, key string) error {
	tx, err := a.store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin checking object ownership: %w", err)
	}
	defer tx.RollbackOnExit()
	item, err := tx.Inventory().Get(ctx, receiptID(key))
	if errors.Is(err, domain.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check creation of %s: %w", key, err)
	}
	source := item.SourceDeliveryID()
	if source == nil || *source == a.deliveryID {
		return nil
	}
	if err := tx.Inventory().DeleteIfSource(ctx, item.ID(), *source); err != nil {
		return fmt.Errorf("retire shared object receipt for %s: %w", key, err)
	}
	return tx.Commit()
}

func (a *applier) recordCreation(ctx context.Context, key string, uid types.UID) error {
	if uid == "" {
		return fmt.Errorf("created %s without a UID", key)
	}
	props, err := json.Marshal(creationReceipt{UID: uid})
	if err != nil {
		return fmt.Errorf("encode creation of %s: %w", key, err)
	}
	tx, err := a.store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin recording object ownership: %w", err)
	}
	defer tx.RollbackOnExit()
	item := domain.NewInventoryItem(receiptID(key), createdObjectType, key, props, nil, &a.deliveryID, time.Now().UTC())
	if err := tx.Inventory().CreateOrUpdate(ctx, item); err != nil {
		return fmt.Errorf("record creation of %s: %w", key, err)
	}
	return tx.Commit()
}

func (a *applier) owns(ctx context.Context, key string, uid types.UID) (bool, error) {
	if uid == "" || a.deliveryID == "" || a.targetID == "" {
		return false, nil
	}
	if a.store == nil {
		return false, errors.New("cannot check object ownership without a store")
	}
	tx, err := a.store.BeginReadOnly(ctx)
	if err != nil {
		return false, fmt.Errorf("begin checking object creation: %w", err)
	}
	defer tx.RollbackOnExit()
	item, err := tx.Inventory().Get(ctx, receiptID(key))
	if errors.Is(err, domain.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read creation of %s: %w", key, err)
	}
	source := item.SourceDeliveryID()
	if item.Type() != createdObjectType || source == nil || *source != a.deliveryID {
		return false, nil
	}
	var receipt creationReceipt
	if err := json.Unmarshal(item.Properties(), &receipt); err != nil {
		return false, fmt.Errorf("decode creation of %s: %w", key, err)
	}
	return receipt.UID == uid, nil
}

// deleteObject deletes the live UID only if this delivery created it.
// A removal can be dispatched for a delivery that failed before it
// applied anything. Even a successful apply to a pre-existing object
// grants field ownership, not permission to delete the whole object.
//
// A 404 is nothing to remove. A forbidden read with a stored credential
// leaves the object in place and names it: the credential may have been
// unable to create it in the first place. With the caller's credential
// the refusal stands, so a caller with more rights can resume.
//
// An object the guard keeps out of reach is left in place and named
// before the cluster is asked anything about it.
func (a *applier) deleteObject(ctx context.Context, raw json.RawMessage, storedCredential bool) (left string, err error) {
	obj := &unstructured.Unstructured{}
	if err := obj.UnmarshalJSON(raw); err != nil {
		return "", fmt.Errorf("parse manifest: %w", err)
	}
	if a.guard != nil {
		if guarded, ok := guardedObject(raw); ok {
			if why := a.guard(guarded); why != "" {
				return fmt.Sprintf("%s (out of reach of deliveries on this cluster: %s)", guarded, why), nil
			}
		}
	}

	gvr, ns, err := a.resolveResource(obj)
	if err != nil {
		return "", err
	}
	dr := a.client.Resource(gvr).Namespace(ns)
	key := a.objectKey(gvr, ns, obj.GetName())
	a.locks.LockKey(key)
	defer a.unlockObject(key, &err)

	gvk := obj.GroupVersionKind()
	name := fmt.Sprintf("%s %s", gvk.Kind, obj.GetName())
	if ns != "" {
		name = fmt.Sprintf("%s %s/%s", gvk.Kind, ns, obj.GetName())
	}
	current, err := dr.Get(ctx, obj.GetName(), metav1.GetOptions{})
	switch {
	case apierrors.IsNotFound(err):
		return "", nil
	case apierrors.IsForbidden(err) && storedCredential:
		return name + " (the stored credential may neither read nor delete it)", nil
	case err != nil:
		return "", fmt.Errorf("read %s: %w", name, err)
	}
	uid := current.GetUID()
	owned, err := a.owns(ctx, key, uid)
	if err != nil {
		return "", err
	}
	if !owned {
		return name + " (no exclusive creation receipt for this delivery)", nil
	}
	if len(current.GetOwnerReferences()) != 0 {
		return name + " (has an owner reference)", nil
	}
	for _, mf := range current.GetManagedFields() {
		if mf.Subresource == "" && mf.Operation == metav1.ManagedFieldsOperationApply && mf.Manager != fieldManager {
			return name + " (also applied by another field manager)", nil
		}
	}

	// Fence both a replacement and a new claim between GET and DELETE.
	version := current.GetResourceVersion()
	deleteErr := dr.Delete(ctx, obj.GetName(), metav1.DeleteOptions{
		Preconditions: &metav1.Preconditions{UID: &uid, ResourceVersion: &version},
	})
	if deleteErr == nil || apierrors.IsNotFound(deleteErr) {
		return "", nil
	}
	return "", fmt.Errorf("delete %s: %w", name, deleteErr)
}
