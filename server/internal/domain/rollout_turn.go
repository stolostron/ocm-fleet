package domain

import (
	"errors"
	"fmt"
	"time"
)

// ErrStaleRollout requires rolling back the turn, including its admissions.
var ErrStaleRollout = errors.New("stale rollout version or claim")

type ClaimToken string

// RolloutClaim fences one reconciliation turn. WakeSequence identifies the
// notifications this attempt can acknowledge.
type RolloutClaim struct {
	ID           RolloutID
	Token        ClaimToken
	BaseVersion  int64
	WakeSequence int64
	ExpiresAt    time.Time
}

type ClaimOptions struct {
	Lease time.Duration
	Skip  []RolloutID
}

// DesiredRollout is the narrow Fulfillment projection needed on an ordinary
// turn. New strategies are read only when Rollout adopts a generation.
type DesiredRollout struct {
	Generation Generation
	Auth       DeliveryAuth
}

// RolloutTurnInputs provides the observed generation and admitted outcomes.
// The loaders supply immutable template inputs or new strategy bodies on demand.
type RolloutTurnInputs struct {
	Now               time.Time
	DesiredGeneration Generation
	Deliveries        []DeliveryOutcome
	LoadDesired       func() (*Fulfillment, error)
	LoadManifests     func(IntentRef) ([]Manifest, error)
}

// RolloutEffects contains either new admissions or a send from a previous
// committed admission. A worker performs the send outside its transactions.
type RolloutEffects struct {
	Admissions []Delivery
	Dispatch   *DeliveryOutcome
}

// Advance makes one decision using the Rollout's pinned execution and the
// inputs the worker observed. A concurrent wake can require another turn.
func (r *Rollout) Advance(in RolloutTurnInputs) (RolloutEffects, error) {
	r.dueAt = time.Time{}
	r.sending = ""
	newer := in.DesiredGeneration > r.plan.Executing.Generation
	if r.complete() && !newer {
		return RolloutEffects{}, nil
	}

	deliveries, allTerminal, err := r.admittedDeliveries(in.Deliveries)
	if err != nil {
		return RolloutEffects{}, err
	}
	switch {
	case newer && (r.complete() || r.plan.Policy == VersionConflictRestart && allTerminal):
		desired, err := in.LoadDesired()
		if err != nil {
			return RolloutEffects{}, err
		}
		if err := r.adopt(desired, deliveries); err != nil {
			return RolloutEffects{}, err
		}
		r.dueAt = in.Now
	case len(deliveries) < len(r.plan.Targets):
		manifests, err := in.LoadManifests(r.plan.Intent)
		if err != nil {
			return RolloutEffects{}, err
		}
		r.dueAt = in.Now
		return RolloutEffects{Admissions: r.admit(deliveries, manifests, in.Now)}, nil
	case allTerminal:
		r.recordCompletion(deliveries, in.Now)
		if newer {
			// Publish coverage for the old execution before adopting the next.
			r.dueAt = in.Now
		}
	default:
		return RolloutEffects{Dispatch: r.nextDelivery(deliveries, in.Now)}, nil
	}
	return RolloutEffects{}, nil
}

// RetryDispatchAt preserves the absolute retry time after the transport call
// returns. Other deliveries can require an earlier turn.
func (r *Rollout) RetryDispatchAt(at time.Time) {
	if r.sending != "" {
		ref := r.plan.Deliveries[r.sending]
		ref.RetryAtMicros = at.UnixMicro()
		r.plan.Deliveries[r.sending] = ref
		r.dueAt = earlierDeadline(r.dueAt, at)
	}
}

func (r *Rollout) admit(deliveries map[TargetID]DeliveryOutcome, manifests []Manifest, now time.Time) []Delivery {
	var admissions []Delivery
	fID := FulfillmentID(r.ID())
	generation := r.plan.Executing.Generation
	for _, target := range r.plan.Targets {
		if _, admitted := deliveries[target]; admitted {
			continue
		}
		admissions = append(admissions, NewDelivery(deliveryIDFor(fID, target), fID, target, manifests, generation, now))
		r.plan.Deliveries[target] = RolloutDeliverySnapshot{Generation: generation}
	}
	return admissions
}

func (r *Rollout) admittedDeliveries(records []DeliveryOutcome) (map[TargetID]DeliveryOutcome, bool, error) {
	deliveries := make(map[TargetID]DeliveryOutcome, len(r.plan.Deliveries))
	allTerminal := true
	for _, d := range records {
		ref, ok := r.plan.Deliveries[d.TargetID]
		if ok && ref.Generation == d.Generation && d.Operation == DeliveryOperationDeliver &&
			d.ID == deliveryIDFor(FulfillmentID(r.ID()), d.TargetID) {
			deliveries[d.TargetID] = d
			allTerminal = allTerminal && d.State.IsTerminal()
		}
	}
	if len(deliveries) != len(r.plan.Deliveries) {
		return nil, false, fmt.Errorf("rollout %s has a missing admitted delivery", r.ID())
	}
	return deliveries, allTerminal, nil
}

func (r *Rollout) nextDelivery(deliveries map[TargetID]DeliveryOutcome, now time.Time) *DeliveryOutcome {
	var next DeliveryOutcome
	var first, other time.Time
	for _, target := range r.plan.Targets {
		d := deliveries[target]
		if d.State != DeliveryStatePending {
			continue
		}
		due := now
		if retryAt := r.plan.Deliveries[target].RetryAtMicros; retryAt != 0 {
			due = time.UnixMicro(retryAt)
		}
		if first.IsZero() || due.Before(first) {
			next = d
			first, other = due, earlierDeadline(other, first)
		} else {
			other = earlierDeadline(other, due)
		}
	}
	if !first.IsZero() && !now.Before(first) {
		r.dueAt = other
		r.sending = next.TargetID
		return &next
	}
	r.dueAt = first
	return nil
}

func earlierDeadline(a, b time.Time) time.Time {
	if a.IsZero() || !b.IsZero() && b.Before(a) {
		return b
	}
	return a
}
