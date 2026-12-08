package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
)

// RolloutID identifies the one Rollout belonging to a Fulfillment incarnation.
type RolloutID string

// Rollout owns an executing generation, its pinned placement and template,
// admitted deliveries and the last completed coverage.
type Rollout struct {
	id      RolloutID
	version int64
	plan    RolloutPlanSnapshot
	status  RolloutStatus
	dueAt   time.Time
	sending TargetID
}

// NewRollout pins the initial execution for an opted-in fulfillment.
// The current engine resolves static placement when adopting each generation.
func NewRollout(f *Fulfillment) (*Rollout, error) {
	r := &Rollout{id: RolloutID(f.ID()), status: RolloutStatus{State: f.State()}}
	if err := r.adopt(f, nil); err != nil {
		return nil, err
	}
	return r, nil
}

func (r *Rollout) ID() RolloutID                  { return r.id }
func (r *Rollout) Version() int64                 { return r.version }
func (r *Rollout) ExecutingInputs() RolloutInputs { return r.plan.Executing }
func (r *Rollout) ObservedInputs() RolloutInputs  { return r.plan.Observed }

// IsExecutingDelivery reports whether this admission is eligible for addon
// recovery. A complete-all rollout may still be executing an older generation.
func (r *Rollout) IsExecutingDelivery(d Delivery) bool {
	if r.complete() || d.RolloutID() != r.ID() {
		return false
	}
	ref, admitted := r.plan.Deliveries[d.TargetID()]
	return admitted && ref.Generation == d.Generation() && d.Operation() == DeliveryOperationDeliver &&
		d.ID() == deliveryIDFor(d.FulfillmentID(), d.TargetID())
}

func (r *Rollout) Snapshot() RolloutSnapshot {
	plan := r.plan
	plan.Targets = slices.Clone(plan.Targets)
	plan.Deliveries = maps.Clone(plan.Deliveries)
	status := r.status
	status.ResolvedTargets = slices.Clone(status.ResolvedTargets)
	return RolloutSnapshot{ID: r.id, Version: r.version, Plan: plan, Status: status, DueAt: r.dueAt}
}

func RolloutFromSnapshot(s RolloutSnapshot) *Rollout {
	s.Plan.Targets = slices.Clone(s.Plan.Targets)
	s.Plan.Deliveries = maps.Clone(s.Plan.Deliveries)
	s.Status.ResolvedTargets = slices.Clone(s.Status.ResolvedTargets)
	return &Rollout{id: s.ID, version: s.Version, plan: s.Plan, status: s.Status, dueAt: s.DueAt}
}

func (r Rollout) MarshalJSON() ([]byte, error) { return json.Marshal(r.Snapshot()) }

func (r *Rollout) UnmarshalJSON(data []byte) error {
	var s RolloutSnapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return err
	}
	*r = *RolloutFromSnapshot(s)
	return nil
}

// RolloutInputs identifies the strategy versions covered by an execution.
type RolloutInputs struct {
	Generation       Generation
	ManifestVersion  StrategyVersion
	PlacementVersion StrategyVersion
	RolloutVersion   StrategyVersion
}

// RolloutStatus projects the outcome in the existing fulfillment views.
// ResolvedTargets identifies the placement covered by ObservedInputs.
type RolloutStatus struct {
	State           FulfillmentState
	PauseReason     string
	StatusReason    string
	ResolvedTargets []TargetID
	CompletedAt     time.Time
}

func (r *Rollout) complete() bool { return r.plan.Executing == r.plan.Observed }

func (r *Rollout) adopt(f *Fulfillment, deliveries map[TargetID]DeliveryOutcome) error {
	if RolloutID(f.ID()) != r.ID() {
		return fmt.Errorf("%w: desired inputs belong to a different fulfillment", ErrInvalidArgument)
	}
	if err := f.validateRolloutStrategies(f.ManifestStrategy(), f.PlacementStrategy(), f.RolloutStrategy()); err != nil {
		return err
	}
	executing := RolloutInputs{
		Generation: f.Generation(), ManifestVersion: f.ManifestStrategyVersion(),
		PlacementVersion: f.PlacementStrategyVersion(), RolloutVersion: f.RolloutStrategyVersion(),
	}
	previous := r.plan
	r.plan = RolloutPlanSnapshot{
		Executing: executing, Observed: previous.Observed,
		Intent: f.ManifestStrategy().IntentRef, Targets: slices.Clone(f.PlacementStrategy().Targets),
		Policy:     f.RolloutStrategy().EffectiveVersionConflictPolicy(),
		Deliveries: make(map[TargetID]RolloutDeliverySnapshot),
	}
	// A completed execution can carry successful deliveries across an
	// explicit static placement expansion for the same template.
	if previous.Executing == previous.Observed && executing.ManifestVersion == previous.Executing.ManifestVersion &&
		executing.RolloutVersion == previous.Executing.RolloutVersion && len(r.plan.Targets) > len(previous.Targets) {
		for target, d := range deliveries {
			if d.State == DeliveryStateDelivered {
				r.plan.Deliveries[target] = RolloutDeliverySnapshot{Generation: d.Generation}
			}
		}
	}
	return nil
}

func (r *Rollout) recordCompletion(deliveries map[TargetID]DeliveryOutcome, now time.Time) {
	state := FulfillmentStateActive
	var pauseReason, statusReason string
	for _, target := range r.plan.Targets {
		d := deliveries[target]
		switch d.State {
		case DeliveryStateAuthFailed:
			pauseReason = string(d.State)
		case DeliveryStateFailed, DeliveryStatePartial:
			state = FulfillmentStateFailed
			if statusReason == "" {
				statusReason = d.ResultMessage
				if statusReason == "" {
					statusReason = string(d.State)
				}
			}
		}
	}
	if pauseReason != "" {
		state = r.status.State
	}
	r.status = RolloutStatus{
		State: state, PauseReason: pauseReason, StatusReason: statusReason,
		ResolvedTargets: slices.Clone(r.plan.Targets), CompletedAt: now,
	}
	r.plan.Observed = r.plan.Executing
}

// FulfillmentReplan changes desired strategies. An empty change requests
// another reconciliation of the same strategies.
type FulfillmentReplan struct {
	Manifest  *ManifestStrategySpec
	Placement *PlacementStrategySpec
	Rollout   *RolloutStrategySpec
}

// ReplanRollout updates desired inputs. A claimed Rollout chooses when to
// adopt them according to the executing policy.
func (f *Fulfillment) ReplanRollout(change FulfillmentReplan, now time.Time) error {
	manifest, placement, rollout := f.ManifestStrategy(), f.PlacementStrategy(), f.RolloutStrategy()
	if change.Manifest != nil {
		if change.Manifest.IntentRef.ExtensionResourceUID != manifest.IntentRef.ExtensionResourceUID {
			return fmt.Errorf("%w: the manifest must refer to the fulfillment's managed resource", ErrInvalidArgument)
		}
		manifest = *change.Manifest
	}
	if change.Placement != nil {
		for _, target := range placement.Targets {
			if !slices.Contains(change.Placement.Targets, target) {
				return fmt.Errorf("%w: durable placement withdrawal requires a removal rollout", ErrUnimplemented)
			}
		}
		placement = *change.Placement
	}
	if change.Rollout != nil {
		rollout = change.Rollout
	}
	if err := f.validateRolloutStrategies(manifest, placement, rollout); err != nil {
		return err
	}
	if change.Manifest != nil {
		f.AdvanceManifestStrategy(manifest, now)
	}
	if change.Placement != nil {
		f.AdvancePlacementStrategy(placement, now)
	}
	if change.Rollout != nil {
		f.AdvanceRolloutStrategy(rollout, now)
	}
	f.Touch(now)
	return nil
}

func (f *Fulfillment) validateRolloutStrategies(manifest ManifestStrategySpec, placement PlacementStrategySpec, rollout *RolloutStrategySpec) error {
	if manifest.Type != ManifestStrategyManagedResource || placement.Type != PlacementStrategyStatic ||
		len(placement.Targets) == 0 || rollout == nil || rollout.Type != RolloutStrategyImmediate ||
		f.Provenance() != nil || f.Auth().Token != "" || f.State() == FulfillmentStateDeleting {
		return fmt.Errorf("%w: durable rollout requires an unsigned immediate managed resource with static targets", ErrInvalidArgument)
	}
	seen := make(map[TargetID]struct{}, len(placement.Targets))
	for _, target := range placement.Targets {
		if _, duplicate := seen[target]; duplicate || target == "" {
			return fmt.Errorf("%w: repeated or empty durable placement target %q", ErrInvalidArgument, target)
		}
		seen[target] = struct{}{}
	}
	return nil
}
