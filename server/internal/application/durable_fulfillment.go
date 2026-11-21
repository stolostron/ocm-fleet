package application

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// DurableFulfillmentWorker runs one claimed turn of the managed-resource
// prototype. A target may see multiple sends for the same delivery and
// generation, with identical manifests on each attempt.
type DurableFulfillmentWorker struct {
	Store      domain.Store
	Delivery   domain.DeliveryAgent
	Lease      time.Duration
	RetryDelay time.Duration
}

// Claim commits an available claim before returning it to the executor.
func (w DurableFulfillmentWorker) Claim(ctx context.Context) (domain.WorkClaim, error) {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return domain.WorkClaim{}, err
	}
	defer tx.RollbackOnExit()
	claim, err := tx.Work().Claim(ctx, w.Lease)
	if err != nil {
		return domain.WorkClaim{}, err
	}
	return claim, tx.Commit()
}

// RunTurn loads committed inputs, performs any external send outside the
// transaction, and applies the decision under the claim and revision fence.
func (w DurableFulfillmentWorker) RunTurn(ctx context.Context, claim domain.WorkClaim) error {
	err := w.runTurn(ctx, claim)
	if errors.Is(err, domain.ErrStaleWork) {
		// The attempt's transaction has rolled back. Preserve a newer
		// revision's due time and any replacement worker's claim.
		return w.release(ctx, claim)
	}
	return err
}

// Reconcile advances an owned fulfillment's generation and makes it due
// in the same transaction. This is the prototype's Fleet-side replan path.
func (w DurableFulfillmentWorker) Reconcile(ctx context.Context, id domain.FulfillmentID) error {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	if _, err := tx.Rollouts().Lock(ctx, id); err != nil {
		return err
	}
	f, err := tx.Fulfillments().Get(ctx, id)
	if err != nil {
		return err
	}
	now, err := tx.Work().Now(ctx)
	if err != nil {
		return err
	}
	f.Touch(now)
	checkpoint, err := f.BeginDurableRollout()
	if err != nil {
		return err
	}
	if err := tx.Fulfillments().Update(ctx, f); err != nil {
		return err
	}
	if err := tx.Rollouts().Save(ctx, id, checkpoint); err != nil {
		return err
	}
	if err := tx.Work().Supersede(ctx, id, checkpoint.Generation); err != nil {
		return err
	}
	return tx.Commit()
}

type rolloutTurn struct {
	fulfillment *domain.Fulfillment
	checkpoint  domain.RolloutCheckpoint
	delivery    domain.Delivery
	target      domain.TargetInfo
	action      domain.RolloutAction
	readyAt     time.Time
}

func (w DurableFulfillmentWorker) runTurn(ctx context.Context, claim domain.WorkClaim) error {
	turn, err := w.prepare(ctx, claim)
	if err != nil {
		return err
	}
	var dispatchErr error
	if turn.action == domain.RolloutSendDelivery {
		d := turn.delivery
		dispatchErr = w.Delivery.Deliver(ctx, turn.target, d.ID(), d.Manifests(), turn.fulfillment.Auth(), nil, d.Generation())
	}
	if err := w.commitTurn(ctx, claim, turn); err != nil {
		return err
	}
	return dispatchErr
}

func (w DurableFulfillmentWorker) prepare(ctx context.Context, claim domain.WorkClaim) (rolloutTurn, error) {
	var turn rolloutTurn
	tx, err := w.Store.BeginReadOnly(ctx)
	if err != nil {
		return turn, err
	}
	defer tx.RollbackOnExit()

	item, err := tx.Work().Get(ctx, claim.ID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && item.WorkClaim != claim {
		return turn, domain.ErrStaleWork
	}
	if err != nil {
		return turn, err
	}
	turn.checkpoint, err = tx.Rollouts().Get(ctx, claim.ID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && turn.checkpoint.Generation != claim.Generation {
		return turn, domain.ErrStaleWork
	}
	if err != nil {
		return turn, err
	}
	turn.fulfillment, err = tx.Fulfillments().Get(ctx, claim.ID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && turn.fulfillment.Generation() != claim.Generation {
		return turn, domain.ErrStaleWork
	}
	if err != nil {
		return turn, err
	}
	if turn.checkpoint.DeliveryID != "" {
		turn.delivery, err = tx.Deliveries().Get(ctx, turn.checkpoint.DeliveryID)
		if err != nil {
			return turn, err
		}
		if turn.delivery.Generation() != claim.Generation {
			return turn, domain.ErrStaleWork
		}
	}

	now, err := tx.Work().Now(ctx)
	if err != nil {
		return turn, err
	}
	turn.action = turn.fulfillment.AdvanceDurableRollout(&turn.checkpoint, turn.delivery, now)
	switch turn.action {
	case domain.RolloutPlanDelivery:
		manifests, err := domain.GenerateManagedResourceManifests(ctx, tx.ExtensionResources(), turn.fulfillment.ManifestStrategy().IntentRef)
		if err != nil {
			return turn, err
		}
		turn.delivery = turn.fulfillment.AdmitDurableDelivery(&turn.checkpoint, manifests, now)
		turn.readyAt = now
	case domain.RolloutSendDelivery:
		turn.target, err = tx.Targets().Get(ctx, turn.delivery.TargetID())
		if err != nil {
			return turn, err
		}
	}
	return turn, tx.Commit()
}

func (w DurableFulfillmentWorker) commitTurn(ctx context.Context, claim domain.WorkClaim, turn rolloutTurn) error {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	current, err := tx.Rollouts().Lock(ctx, claim.ID)
	if errors.Is(err, domain.ErrNotFound) || err == nil && current.Generation != claim.Generation {
		return domain.ErrStaleWork
	}
	if err != nil {
		return err
	}
	next := domain.WorkDisposition{DueAt: turn.checkpoint.RetryAt}
	switch turn.action {
	case domain.RolloutPlanDelivery:
		if err := tx.Deliveries().Put(ctx, turn.delivery); err != nil {
			return err
		}
		next.DueAt = &turn.readyAt
	case domain.RolloutSendDelivery:
		now, err := tx.Work().Now(ctx)
		if err != nil {
			return err
		}
		deadline := now.Add(w.RetryDelay)
		turn.checkpoint.RetryAt = &deadline
		next.DueAt = &deadline
	case domain.RolloutComplete:
		if err := tx.Fulfillments().Update(ctx, turn.fulfillment); err != nil {
			return err
		}
		next.Done = true
	}
	if err := tx.Rollouts().Save(ctx, claim.ID, turn.checkpoint); err != nil {
		return err
	}
	if err := tx.Work().Finish(ctx, claim, next); err != nil {
		return err
	}
	return tx.Commit()
}

func (w DurableFulfillmentWorker) release(ctx context.Context, claim domain.WorkClaim) error {
	tx, err := w.Store.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin claim release: %w", err)
	}
	defer tx.RollbackOnExit()
	if err := tx.Work().Release(ctx, claim); err != nil {
		return err
	}
	return tx.Commit()
}
