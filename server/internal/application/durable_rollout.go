package application

import (
	"context"
	"errors"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// DurableRolloutWorker advances a claimed Rollout for one turn. A target may
// see multiple sends for the same committed delivery operation.
type DurableRolloutWorker struct {
	Store      domain.Store
	Delivery   domain.DeliveryAgent
	Lease      time.Duration
	RetryDelay time.Duration
}

// Claim commits the lease before returning the detached Rollout to the worker.
func (w DurableRolloutWorker) Claim(ctx context.Context, skip ...domain.RolloutID) (*domain.Rollout, domain.RolloutClaim, error) {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return nil, domain.RolloutClaim{}, err
	}
	defer tx.RollbackOnExit()
	rollout, claim, err := tx.Rollouts().Claim(ctx, domain.ClaimOptions{Lease: w.Lease, Skip: skip})
	if err != nil {
		return nil, domain.RolloutClaim{}, err
	}
	if err := tx.Commit(); err != nil {
		return nil, domain.RolloutClaim{}, err
	}
	return rollout, claim, nil
}

// RunTurn reads the evidence for the detached Rollout, performs any send
// outside its transactions, and saves the decision under the original claim.
func (w DurableRolloutWorker) RunTurn(ctx context.Context, rollout *domain.Rollout, claim domain.RolloutClaim) error {
	err := w.runTurn(ctx, rollout, claim)
	if errors.Is(err, domain.ErrStaleRollout) {
		return w.release(ctx, claim)
	}
	return err
}

// Replan changes the desired Fulfillment and wakes the Rollout in one commit.
func (w DurableRolloutWorker) Replan(ctx context.Context, id domain.FulfillmentID, change domain.FulfillmentReplan) error {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	rolloutID := domain.RolloutID(id)
	owned, err := tx.Rollouts().Owns(ctx, rolloutID)
	if err != nil {
		return err
	}
	if !owned {
		return domain.ErrNotFound
	}
	f, err := tx.Fulfillments().Get(ctx, id)
	if err != nil {
		return err
	}
	now, err := tx.Rollouts().Now(ctx)
	if err != nil {
		return err
	}
	if err := f.ReplanRollout(change, now); err != nil {
		return err
	}
	if err := tx.Fulfillments().Update(ctx, f); err != nil {
		return err
	}
	woke, err := tx.Rollouts().Wake(ctx, rolloutID)
	if err != nil {
		return err
	}
	if !woke {
		return domain.ErrNotFound
	}
	return tx.Commit()
}

type rolloutDispatch struct {
	delivery domain.Delivery
	target   domain.TargetInfo
	auth     domain.DeliveryAuth
}

func (w DurableRolloutWorker) runTurn(ctx context.Context, rollout *domain.Rollout, claim domain.RolloutClaim) error {
	admissions, dispatch, err := w.prepare(ctx, rollout)
	if err != nil {
		return err
	}
	var dispatchErr error
	if dispatch != nil {
		d := dispatch.delivery
		dispatchErr = w.Delivery.Deliver(ctx, dispatch.target, d.ID(), d.Manifests(), dispatch.auth, nil, d.Generation())
	}
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	if dispatch != nil {
		now, err := tx.Rollouts().Now(ctx)
		if err != nil {
			return err
		}
		rollout.RetryDispatchAt(now.Add(w.RetryDelay))
	}
	if err := tx.Rollouts().Update(ctx, rollout, claim); err != nil {
		return err
	}
	for _, d := range admissions {
		if err := tx.Deliveries().Admit(ctx, d); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return dispatchErr
}

func (w DurableRolloutWorker) prepare(ctx context.Context, rollout *domain.Rollout) ([]domain.Delivery, *rolloutDispatch, error) {
	tx, err := w.Store.BeginReadOnly(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer tx.RollbackOnExit()
	fid := domain.FulfillmentID(rollout.ID())
	desired, err := tx.Fulfillments().GetDesired(ctx, fid)
	if errors.Is(err, domain.ErrNotFound) {
		return nil, nil, domain.ErrStaleRollout
	}
	if err != nil {
		return nil, nil, err
	}
	outcomes, err := tx.Deliveries().ListOutcomes(ctx, rollout.ID())
	if err != nil {
		return nil, nil, err
	}
	now, err := tx.Rollouts().Now(ctx)
	if err != nil {
		return nil, nil, err
	}
	effects, err := rollout.Advance(domain.RolloutTurnInputs{
		Now: now, DesiredGeneration: desired.Generation, Deliveries: outcomes,
		LoadDesired: func() (*domain.Fulfillment, error) { return tx.Fulfillments().Get(ctx, fid) },
		LoadManifests: func(ref domain.IntentRef) ([]domain.Manifest, error) {
			return domain.GenerateManagedResourceManifests(ctx, tx.ExtensionResources(), ref)
		},
	})
	if err != nil {
		return nil, nil, err
	}
	if effects.Dispatch == nil {
		return effects.Admissions, nil, tx.Commit()
	}
	d, err := tx.Deliveries().Get(ctx, effects.Dispatch.ID)
	if err != nil {
		return nil, nil, err
	}
	if d.Generation() != effects.Dispatch.Generation {
		return nil, nil, domain.ErrStaleRollout
	}
	if d.State() != domain.DeliveryStatePending {
		// Acceptance arrived after the sample. Its committed wake makes
		// another turn due, and there is no send to retry.
		return nil, nil, tx.Commit()
	}
	target, err := tx.Targets().Get(ctx, d.TargetID())
	if err != nil {
		return nil, nil, err
	}
	return nil, &rolloutDispatch{delivery: d, target: target, auth: desired.Auth}, tx.Commit()
}

func (w DurableRolloutWorker) release(ctx context.Context, claim domain.RolloutClaim) error {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	if err := tx.Rollouts().Release(ctx, claim); err != nil {
		return err
	}
	return tx.Commit()
}
