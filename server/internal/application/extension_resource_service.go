package application

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// ExtensionResourceService manages the lifecycle of extension resource
// instances: create, read, list, delete, and resume. Spec validation is
// handled at the transport layer via protovalidate before reaching this
// service.
//
// Type definitions are read from [domain.ExtensionResourceRepository],
// and management metadata (fulfillment relation, attestation) lives on
// the type rather than being a separate concept.
type ExtensionResourceService struct {
	store         domain.Store
	createWF      domain.CreateManagedResourceWorkflow
	deleteWF      domain.DeleteManagedResourceWorkflow
	resumeWF      domain.ResumeManagedResourceWorkflow
	provenanceSvc *domain.ProvenanceService
	now           func() time.Time
	durableType   domain.ResourceType
	durable       *DurableExecutor
}

// ExtensionResourceServiceOption configures an
// [ExtensionResourceService].
type ExtensionResourceServiceOption func(*ExtensionResourceService)

// WithExtensionResourceClock overrides the wall-clock used for
// timestamps. Defaults to [time.Now].
func WithExtensionResourceClock(fn func() time.Time) ExtensionResourceServiceOption {
	return func(s *ExtensionResourceService) {
		if fn != nil {
			s.now = fn
		}
	}
}

// WithDurableManagedResource enables the prototype for a registered type
// whose target uses platform authorization and returns no managed outputs.
func WithDurableManagedResource(rt domain.ResourceType, executor *DurableExecutor) ExtensionResourceServiceOption {
	return func(s *ExtensionResourceService) {
		s.durableType = rt
		s.durable = executor
	}
}

// NewExtensionResourceService creates a service with the given store,
// workflows, and options.
func NewExtensionResourceService(
	store domain.Store,
	createWF domain.CreateManagedResourceWorkflow,
	deleteWF domain.DeleteManagedResourceWorkflow,
	resumeWF domain.ResumeManagedResourceWorkflow,
	provenanceSvc *domain.ProvenanceService,
	opts ...ExtensionResourceServiceOption,
) *ExtensionResourceService {
	s := &ExtensionResourceService{
		store:         store,
		createWF:      createWF,
		deleteWF:      deleteWF,
		resumeWF:      resumeWF,
		provenanceSvc: provenanceSvc,
		now:           time.Now,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

// CreateExtensionResourceInput carries the fields needed to create an
// extension resource instance.
type CreateExtensionResourceInput struct {
	ResourceType  domain.ResourceType
	Name          domain.ResourceName
	Spec          json.RawMessage
	Labels        map[string]string
	Provenance    *domain.Provenance
	UserSignature []byte
	ValidUntil    time.Time
}

// Create persists a pre-validated extension resource, derives
// fulfillment strategies from the type's management relation, and
// starts durable advancement. Spec validation is handled at the
// transport layer via protovalidate before reaching this method.
func (s *ExtensionResourceService) Create(ctx context.Context, in CreateExtensionResourceInput) (domain.ExtensionResourceView, error) {
	if len(in.Spec) == 0 {
		return domain.ExtensionResourceView{}, fmt.Errorf("%w: spec is required", domain.ErrInvalidArgument)
	}

	if s.durable != nil && in.ResourceType == s.durableType {
		return s.createDurable(ctx, in)
	}

	tx, err := s.store.BeginReadOnly(ctx)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()
	prepared, err := s.prepareCreate(ctx, tx, in)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("commit read tx: %w", err)
	}
	exec, err := s.createWF.Start(ctx, prepared)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("start create workflow: %w", err)
	}
	return exec.AwaitResult(ctx)
}

func (s *ExtensionResourceService) createDurable(ctx context.Context, in CreateExtensionResourceInput) (domain.ExtensionResourceView, error) {
	if in.Provenance != nil || len(in.UserSignature) != 0 {
		return domain.ExtensionResourceView{}, fmt.Errorf("%w: durable prototype requires unsigned intent", domain.ErrInvalidArgument)
	}

	lease, handoff := s.durable.reserve()
	var committed *domain.WorkClaim
	if handoff != nil {
		defer func() { handoff(committed) }()
	}

	tx, err := s.store.Begin(ctx)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	defer tx.RollbackOnExit()
	prepared, err := s.prepareCreate(ctx, tx, in)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	// The selected target acts with platform authorization.
	prepared.Auth.Token = ""
	view, err := domain.PersistManagedResource(ctx, tx, prepared, s.now())
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	checkpoint, err := view.Fulfillment.BeginDurableRollout()
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	id := view.Fulfillment.ID()
	if err := tx.Rollouts().Create(ctx, id, checkpoint); err != nil {
		return domain.ExtensionResourceView{}, err
	}
	claim, err := tx.Work().Enqueue(ctx, id, checkpoint.Generation, lease)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	if err := tx.Commit(); err != nil {
		return domain.ExtensionResourceView{}, err
	}
	if handoff != nil {
		committed = &claim
	} else {
		s.durable.Notify()
	}
	return view, nil
}

func (s *ExtensionResourceService) prepareCreate(ctx context.Context, tx domain.Tx, in CreateExtensionResourceInput) (domain.CreateManagedResourceInput, error) {
	typeDef, err := tx.ExtensionResources().GetType(ctx, in.ResourceType)
	if err != nil {
		return domain.CreateManagedResourceInput{}, fmt.Errorf("lookup type %q: %w", in.ResourceType, err)
	}
	if typeDef.Management() == nil {
		return domain.CreateManagedResourceInput{}, fmt.Errorf(
			"%w: type %q has no management metadata; cannot create managed instance",
			domain.ErrInvalidArgument, in.ResourceType)
	}
	ac := AuthFromContext(ctx)
	var auth domain.DeliveryAuth
	if ac != nil && ac.Subject != nil {
		auth = domain.DeliveryAuth{Caller: ac.Subject, Audience: ac.Audience, Token: ac.Token}
	}
	provenance := in.Provenance
	if len(in.UserSignature) > 0 {
		if auth.Caller == nil {
			return domain.CreateManagedResourceInput{}, fmt.Errorf(
				"%w: signing a resource requires an authenticated caller", domain.ErrInvalidArgument)
		}
		provenance, err = s.provenanceSvc.BuildManagedResourceProvenance(
			ctx, tx.SignerEnrollments(), auth.Caller, in.ResourceType, in.Name,
			in.Spec, 1, in.UserSignature, in.ValidUntil,
		)
		if err != nil {
			return domain.CreateManagedResourceInput{}, fmt.Errorf("build provenance: %w", err)
		}
	}
	return domain.CreateManagedResourceInput{
		ResourceType: in.ResourceType, Name: in.Name, Spec: in.Spec, Labels: in.Labels,
		TypeDef: typeDef, Provenance: provenance, Auth: auth,
	}, nil
}

// Get retrieves an extension resource view by type and name.
func (s *ExtensionResourceService) Get(ctx context.Context, rt domain.ResourceType, name domain.ResourceName) (domain.ExtensionResourceView, error) {
	tx, err := s.store.BeginReadOnly(ctx)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	fullName := rt.FullName(name)
	view, err := tx.ExtensionResources().GetView(ctx, fullName)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	return view, tx.Commit()
}

// List returns all extension resource views for a given type.
func (s *ExtensionResourceService) List(ctx context.Context, rt domain.ResourceType) ([]domain.ExtensionResourceView, error) {
	tx, err := s.store.BeginReadOnly(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.RollbackOnExit()

	views, err := tx.ExtensionResources().ListViewsByType(ctx, rt)
	if err != nil {
		return nil, err
	}
	return views, tx.Commit()
}

// Delete starts the delete workflow for an extension resource.
func (s *ExtensionResourceService) Delete(ctx context.Context, rt domain.ResourceType, name domain.ResourceName) (domain.ExtensionResourceView, error) {
	var auth domain.DeliveryAuth
	ac := AuthFromContext(ctx)
	if ac != nil && ac.Subject != nil {
		auth = domain.DeliveryAuth{
			Caller:   ac.Subject,
			Audience: ac.Audience,
			Token:    ac.Token,
		}
	}

	tx, err := s.store.BeginReadOnly(ctx)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("begin read tx: %w", err)
	}
	defer tx.RollbackOnExit()

	typeDef, err := tx.ExtensionResources().GetType(ctx, rt)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("lookup type %q: %w", rt, err)
	}
	if typeDef.Management() == nil {
		return domain.ExtensionResourceView{}, fmt.Errorf(
			"%w: type %q has no management metadata; cannot delete managed instance",
			domain.ErrInvalidArgument, rt)
	}

	// Instance-level check before starting the durable workflow. For types
	// that are both managed and inventory-capable, inventory reporting can
	// resolve-or-create a row without managed state — for example after a
	// custom Deployment materializes a resource the addon also manages.
	// Those must fail here rather than retry forever in mr-mutate-to-deleting.
	fullName := rt.FullName(name)
	er, err := tx.ExtensionResources().Get(ctx, fullName)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	if er.Managed() == nil {
		return domain.ExtensionResourceView{}, fmt.Errorf(
			"%w: extension resource %s has no managed state",
			domain.ErrInvalidArgument, fullName)
	}
	if err := requireWorkflowOwner(ctx, tx, er.Managed().FulfillmentID()); err != nil {
		return domain.ExtensionResourceView{}, err
	}

	if err := tx.Commit(); err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("commit read tx: %w", err)
	}

	exec, err := s.deleteWF.Start(ctx, domain.DeleteManagedResourceInput{
		ResourceType: rt,
		Name:         name,
		Auth:         auth,
		TypeDef:      typeDef,
	})
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("start delete workflow: %w", err)
	}

	return exec.AwaitResult(ctx)
}

// ResumeExtensionResourceInput carries the fields needed to resume a
// paused extension resource.
type ResumeExtensionResourceInput struct {
	ResourceType       domain.ResourceType
	Name               domain.ResourceName
	UserSignature      []byte
	ValidUntil         time.Time
	Etag               domain.Etag
	ExpectedGeneration domain.Generation
}

// Resume resumes an extension resource that is paused for
// authentication by starting a durable resume workflow. The workflow
// updates auth/provenance, bumps the generation, and guarantees
// orchestration converges the resumed state.
func (s *ExtensionResourceService) Resume(ctx context.Context, in ResumeExtensionResourceInput) (domain.ExtensionResourceView, error) {
	ac := AuthFromContext(ctx)
	if ac == nil || ac.Subject == nil {
		return domain.ExtensionResourceView{}, fmt.Errorf(
			"%w: resuming a resource requires an authenticated caller",
			domain.ErrInvalidArgument)
	}

	tx, err := s.store.BeginReadOnly(ctx)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("begin read tx: %w", err)
	}
	defer tx.RollbackOnExit()

	fullName := in.ResourceType.FullName(in.Name)
	er, err := tx.ExtensionResources().Get(ctx, fullName)
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	managed := er.Managed()
	if managed == nil {
		return domain.ExtensionResourceView{}, fmt.Errorf(
			"%w: extension resource %s has no managed state",
			domain.ErrInvalidArgument, fullName)
	}
	if err := requireWorkflowOwner(ctx, tx, managed.FulfillmentID()); err != nil {
		return domain.ExtensionResourceView{}, err
	}
	f, err := tx.Fulfillments().Get(ctx, managed.FulfillmentID())
	if err != nil {
		return domain.ExtensionResourceView{}, err
	}
	currentGen := f.Generation()
	if err := tx.Commit(); err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("commit read tx: %w", err)
	}

	exec, err := s.resumeWF.Start(ctx, domain.ResumeManagedResourceInput{
		ResourceType: in.ResourceType,
		Name:         in.Name,
		Auth: domain.DeliveryAuth{
			Caller:   ac.Subject,
			Audience: ac.Audience,
			Token:    ac.Token,
		},
		UserSignature:      in.UserSignature,
		ValidUntil:         in.ValidUntil,
		Etag:               in.Etag,
		ExpectedGeneration: in.ExpectedGeneration,
	}, currentGen)
	if err != nil {
		return domain.ExtensionResourceView{}, fmt.Errorf("start resume workflow: %w", err)
	}

	return exec.AwaitResult(ctx)
}

func requireWorkflowOwner(ctx context.Context, tx domain.Tx, id domain.FulfillmentID) error {
	_, err := tx.Rollouts().Get(ctx, id)
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return nil
	case err != nil:
		return err
	default:
		return fmt.Errorf("%w: this operation requires a workflow-owned managed resource", domain.ErrUnimplemented)
	}
}
