package domain

import (
	"context"
	"fmt"
	"time"
)

// RolloutCheckpoint is the durable state of a fulfillment's immediate
// rollout. Its presence also identifies which engine owns the fulfillment.
type RolloutCheckpoint struct {
	Generation    Generation
	DeliveryID    DeliveryID
	RetryAt       *time.Time
	ResultMessage string
	Complete      bool
}

// RolloutRepository persists rollout checkpoints in the caller's transaction.
type RolloutRepository interface {
	Create(ctx context.Context, id FulfillmentID, checkpoint RolloutCheckpoint) error
	Get(ctx context.Context, id FulfillmentID) (RolloutCheckpoint, error)
	// Lock serializes decisions, generation changes and reports for this
	// aggregate. Acquire it before writing delivery or scheduler rows.
	Lock(ctx context.Context, id FulfillmentID) (RolloutCheckpoint, error)
	Save(ctx context.Context, id FulfillmentID, checkpoint RolloutCheckpoint) error
}

// RolloutAction is the next turn of an immediate managed-resource rollout.
type RolloutAction uint8

const (
	RolloutPlanDelivery RolloutAction = iota
	RolloutSendDelivery
	RolloutWait
	RolloutComplete
)

// BeginDurableRollout starts a checkpoint for the current generation. The
// prototype supports a single registered target acting with its own identity.
func (f *Fulfillment) BeginDurableRollout() (RolloutCheckpoint, error) {
	if f.manifestStrategy.Type != ManifestStrategyManagedResource ||
		f.placementStrategy.Type != PlacementStrategyStatic || len(f.placementStrategy.Targets) != 1 ||
		f.rolloutStrategy == nil || f.rolloutStrategy.Type != RolloutStrategyImmediate ||
		f.provenance != nil || f.auth.Token != "" || f.state == FulfillmentStateDeleting {
		return RolloutCheckpoint{}, fmt.Errorf("%w: durable rollout requires an unsigned immediate managed resource with one target", ErrInvalidArgument)
	}
	return RolloutCheckpoint{Generation: f.generation}, nil
}

// AcceptsReport checks that the report belongs to the current outstanding
// delivery. The delivery's own lifecycle validates the requested transition.
func (c RolloutCheckpoint) AcceptsReport(d Delivery) bool {
	return !c.Complete && c.DeliveryID == d.ID() && c.Generation == d.Generation()
}

// AdmitDurableDelivery records the identity and immutable dispatch inputs
// for this generation before the worker can send them to the target.
func (f *Fulfillment) AdmitDurableDelivery(c *RolloutCheckpoint, manifests []Manifest, now time.Time) Delivery {
	target := f.placementStrategy.Targets[0]
	c.DeliveryID = deliveryIDFor(f.id, target)
	return NewDelivery(c.DeliveryID, f.id, target, manifests, c.Generation, now)
}

// AdvanceDurableRollout decides what a worker can do with the persisted
// delivery. A send only stops repeating once the target reports acceptance.
func (f *Fulfillment) AdvanceDurableRollout(c *RolloutCheckpoint, d Delivery, now time.Time) RolloutAction {
	switch {
	case c.DeliveryID == "":
		return RolloutPlanDelivery
	case d.State().IsTerminal():
		f.completeDurableRollout(c, d, now)
		return RolloutComplete
	case d.State() != DeliveryStatePending:
		c.RetryAt = nil
		return RolloutWait
	case c.RetryAt != nil && now.Before(*c.RetryAt):
		return RolloutWait
	default:
		return RolloutSendDelivery
	}
}

func (f *Fulfillment) completeDurableRollout(c *RolloutCheckpoint, d Delivery, now time.Time) {
	result := ReconciliationResult{
		State:           FulfillmentStateActive,
		ResolvedTargets: []TargetID{d.TargetID()},
		Auth:            f.auth,
	}
	switch d.State() {
	case DeliveryStateAuthFailed:
		result.PauseReason = string(d.State())
	case DeliveryStateFailed, DeliveryStatePartial:
		result.State = FulfillmentStateFailed
		result.StatusReason = c.ResultMessage
		if result.StatusReason == "" {
			result.StatusReason = string(d.State())
		}
	}
	f.ApplyReconciliationResult(result)
	f.CompleteReconciliation(c.Generation, now)
	c.Complete = true
	c.RetryAt = nil
}
