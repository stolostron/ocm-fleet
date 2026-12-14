// Package workrepotest exercises Rollout transaction schedules from the
// hand-written traces in server/models/scheduler.
package workrepotest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

const (
	lease      = time.Minute
	retryDelay = time.Hour
	resource   = domain.ResourceType("contract.example/Workload")
	target     = domain.TargetID("target")
)

var epoch = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// Run exercises the same Rollout repository API on each backend.
func Run(t *testing.T, open func(*testing.T, func() time.Time) domain.Store) {
	t.Helper()
	for _, tc := range []struct {
		name string
		run  func(*fixture)
	}{
		{"ReportBeforePark", reportBeforePark},
		{"TakeoverBeforeOldReturn", takeoverBeforeOldReturn},
		{"ExpiredHolderFinishesFirst", expiredHolderFinishesFirst},
		{"AbortCreateReportAndTurn", abortCreateReportAndTurn},
		{"TimedAndIndefiniteWaits", timedAndIndefiniteWaits},
		{"StaleClaimAfterRecreation", staleClaimAfterRecreation},
		{"ReplanDuringAdmission", replanDuringAdmission},
		{"ReplanDuringCompletion", replanDuringCompletion},
		{"RetirementFencesAdmission", retirementFencesAdmission},
		{"StaleVersionAndConsumedToken", staleVersionAndConsumedToken},
		{"RepeatedAdmissionPreservesOutcome", repeatedAdmissionPreservesOutcome},
		{"AdmissionComparesExactNumbers", admissionComparesExactNumbers},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fixture{t: t, ctx: t.Context(), now: epoch}
			f.store = open(t, func() time.Time { return f.now })
			f.write(func(tx domain.Tx) {
				version, err := domain.NewAPIVersion("v1")
				require.NoError(t, err)
				collection, err := domain.NewCollectionID("workloads")
				require.NoError(t, err)
				def := domain.NewExtensionResourceType(resource, version, collection, f.now,
					domain.WithManagement(domain.NewRegisteredSelfTarget(target, "contract.manifest"), domain.Signature{}))
				require.NoError(t, tx.ExtensionResources().CreateType(f.ctx, def))
			})
			tc.run(f)
		})
	}
}

func reportBeforePark(f *fixture) {
	id := domain.RolloutID("report-before-park")
	f.create(id)
	f.admit()
	f.report(id, domain.DeliveryStateAccepted)
	park := f.prepare(f.claim())
	require.Nil(f.t, park.effects.Dispatch)
	require.True(f.t, park.rollout.Snapshot().DueAt.IsZero())

	// The worker sampled acceptance. A terminal report commits before
	// the worker saves its decision to park indefinitely.
	f.report(id, domain.DeliveryStateDelivered)
	require.NoError(f.t, f.save(park))
	next := f.claim()
	require.Equal(f.t, park.claim.BaseVersion+1, next.claim.BaseVersion)
	require.Equal(f.t, park.claim.WakeSequence+1, next.claim.WakeSequence)
	require.NotEqual(f.t, park.claim.Token, next.claim.Token)
	require.Zero(f.t, next.rollout.ObservedInputs().Generation)
	require.NoError(f.t, f.save(f.prepare(next)))
	f.completed(id, park.rollout.ExecutingInputs().Generation)
}

func takeoverBeforeOldReturn(f *fixture) {
	id := domain.RolloutID("takeover")
	f.create(id)
	old := f.prepare(f.claim())
	require.Len(f.t, old.effects.Admissions, 1)
	f.advance(lease)
	replacement := f.claim()
	require.Equal(f.t, old.claim.BaseVersion, replacement.claim.BaseVersion)
	require.Equal(f.t, old.claim.WakeSequence, replacement.claim.WakeSequence)
	require.NotEqual(f.t, old.claim.Token, replacement.claim.Token)
	require.ErrorIs(f.t, f.save(old), domain.ErrStaleRollout)
	f.release(old.claim)
	f.noClaim()
	f.noDelivery(id)
	require.NoError(f.t, f.save(f.prepare(replacement)))
}

func expiredHolderFinishesFirst(f *fixture) {
	f.create("holder-first")
	f.admit()
	turn := f.prepare(f.claim())
	require.NotNil(f.t, turn.effects.Dispatch)
	f.advance(lease)
	require.NoError(f.t, f.save(turn))
	f.noClaim()
	f.advance(retryDelay - time.Microsecond)
	f.noClaim()
	f.advance(time.Microsecond)
	next := f.claim()
	require.Equal(f.t, turn.claim.ID, next.claim.ID)
	require.Equal(f.t, turn.claim.BaseVersion+1, next.claim.BaseVersion)
}

func abortCreateReportAndTurn(f *fixture) {
	id := domain.RolloutID("rollback")
	tx := f.begin()
	defer tx.RollbackOnExit()
	f.insert(tx, id)
	require.NoError(f.t, tx.Rollback())
	f.noClaim()
	f.read(func(tx domain.Tx) {
		_, err := tx.Fulfillments().Get(f.ctx, domain.FulfillmentID(id))
		require.ErrorIs(f.t, err, domain.ErrNotFound)
		_, err = tx.Rollouts().Get(f.ctx, id)
		require.ErrorIs(f.t, err, domain.ErrNotFound)
	})

	f.create(id)
	turn := f.prepare(f.claim())
	tx = f.begin()
	defer tx.RollbackOnExit()
	require.NoError(f.t, f.persist(tx, turn))
	d, err := tx.Deliveries().GetByFulfillmentTarget(f.ctx, domain.FulfillmentID(id), target)
	require.NoError(f.t, err)
	require.Equal(f.t, domain.DeliveryStatePending, d.State())
	require.NoError(f.t, tx.Rollback())
	f.noDelivery(id)
	f.noClaim()
	// Rollback preserves the original claim and unmodified execution.
	require.NoError(f.t, f.save(turn))

	f.report(id, domain.DeliveryStateAccepted)
	require.NoError(f.t, f.save(f.prepare(f.claim()))) // Park for a final report.
	tx = f.begin()
	defer tx.RollbackOnExit()
	f.record(tx, id, domain.DeliveryStateDelivered)
	require.NoError(f.t, tx.Rollback())
	f.noClaim()
	require.Equal(f.t, domain.DeliveryStateAccepted, f.delivery(id).State())
}

func timedAndIndefiniteWaits(f *fixture) {
	f.create("timer")
	f.admit()
	require.NoError(f.t, f.save(f.prepare(f.claim()))) // Dispatch and arm timeout.
	f.create("waiter")
	f.admit()
	f.report("waiter", domain.DeliveryStateAccepted)
	require.NoError(f.t, f.save(f.prepare(f.claim()))) // Park until a report.
	f.advance(retryDelay - time.Microsecond)
	f.noClaim()
	f.advance(time.Microsecond)
	due := f.claim()
	require.Equal(f.t, domain.RolloutID("timer"), due.claim.ID)

	// Lose the first recovery attempt before it can save a new deadline.
	f.advance(lease)
	replacement := f.claim()
	require.Equal(f.t, due.claim.ID, replacement.claim.ID)
	require.NotEqual(f.t, due.claim.Token, replacement.claim.Token)
	park := f.prepare(replacement)
	f.report(due.claim.ID, domain.DeliveryStateDelivered)
	require.NoError(f.t, f.save(park))
	require.NoError(f.t, f.save(f.prepare(f.claim())))
	f.completed(due.claim.ID, due.rollout.ExecutingInputs().Generation)
	f.noClaim() // The other key stays parked.
}

func staleClaimAfterRecreation(f *fixture) {
	id := domain.RolloutID("reused-key")
	f.create(id)
	old := f.prepare(f.claim())
	f.advance(lease)
	f.admit()
	f.report(id, domain.DeliveryStateDelivered)
	require.NoError(f.t, f.save(f.prepare(f.claim())))
	f.completed(id, old.rollout.ExecutingInputs().Generation)

	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.ExtensionResources().Delete(f.ctx, resource.FullName(name(id))))
		require.NoError(f.t, tx.Fulfillments().Delete(f.ctx, domain.FulfillmentID(id)))
		require.NoError(f.t, tx.Deliveries().DeleteByFulfillment(f.ctx, domain.FulfillmentID(id)))
	})
	f.create(id)
	recreated := f.claim()
	require.Equal(f.t, old.claim.WakeSequence, recreated.claim.WakeSequence)
	require.Equal(f.t, old.claim.BaseVersion, recreated.claim.BaseVersion)
	require.NotEqual(f.t, old.claim.Token, recreated.claim.Token)
	require.ErrorIs(f.t, f.save(old), domain.ErrStaleRollout)
	f.release(old.claim)
	f.noDelivery(id)
	require.NoError(f.t, f.save(f.prepare(recreated)))
}

func replanDuringAdmission(f *fixture) {
	id := domain.RolloutID("replan-during-admission")
	f.create(id)
	old := f.prepare(f.claim())
	f.replan(id)
	f.noClaim()
	require.NoError(f.t, f.save(old)) // The admission used a valid earlier sample.
	d := f.delivery(id)
	require.Equal(f.t, old.rollout.ExecutingInputs().Generation, d.Generation())
	require.Equal(f.t, d.Generation()+1, f.desired(id))

	// The admitted operation remains an obligation until its result.
	revisit := f.prepare(f.claim())
	require.Equal(f.t, old.claim.WakeSequence+1, revisit.claim.WakeSequence)
	require.NotNil(f.t, revisit.effects.Dispatch)
	require.NoError(f.t, f.save(revisit))
	f.report(id, domain.DeliveryStateDelivered)
	require.NoError(f.t, f.save(f.prepare(f.claim())))
	newer := f.claim()
	require.Equal(f.t, d.Generation()+1, newer.rollout.ExecutingInputs().Generation)
	require.Zero(f.t, newer.rollout.ObservedInputs().Generation)
	require.NoError(f.t, f.save(f.prepare(newer)))
}

func replanDuringCompletion(f *fixture) {
	id := domain.RolloutID("replan-during-completion")
	f.create(id)
	f.admit()
	f.report(id, domain.DeliveryStateDelivered)
	completion := f.prepare(f.claim())
	covered := completion.rollout.ObservedInputs()
	require.Equal(f.t, completion.rollout.ExecutingInputs(), covered)
	f.replan(id)
	require.NoError(f.t, f.save(completion))
	require.Equal(f.t, covered.Generation+1, f.desired(id))
	next := f.claim()
	require.Equal(f.t, covered, next.rollout.ObservedInputs())
	require.Equal(f.t, completion.claim.WakeSequence+1, next.claim.WakeSequence)
	require.NoError(f.t, f.save(f.prepare(next)))
	require.Equal(f.t, covered.Generation+1, f.claim().rollout.ExecutingInputs().Generation)
}

func retirementFencesAdmission(f *fixture) {
	id := domain.RolloutID("retired")
	f.create(id)
	turn := f.prepare(f.claim())
	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.Rollouts().Delete(f.ctx, id, turn.claim.BaseVersion))
		woke, err := tx.Rollouts().Wake(f.ctx, id)
		require.NoError(f.t, err)
		require.False(f.t, woke)
	})
	require.ErrorIs(f.t, f.save(turn), domain.ErrStaleRollout)
	f.release(turn.claim)
	f.noClaim()
	f.noDelivery(id)
}

func staleVersionAndConsumedToken(f *fixture) {
	id := domain.RolloutID("version")
	f.create(id)
	old := f.prepare(f.claim())
	require.NoError(f.t, f.save(old))
	require.ErrorIs(f.t, f.save(old), domain.ErrStaleRollout)
	current := f.claim()

	// A current lease must still refer to the aggregate version it loaded.
	wrongVersion := current.claim
	wrongVersion.BaseVersion = old.claim.BaseVersion
	require.ErrorIs(f.t, f.save(turn{rollout: old.rollout, claim: wrongVersion}), domain.ErrStaleRollout)
	tx := f.begin()
	defer tx.RollbackOnExit()
	require.ErrorIs(f.t, tx.Rollouts().Delete(f.ctx, id, old.claim.BaseVersion), domain.ErrStaleRollout)
	require.NoError(f.t, tx.Rollback())
	require.NoError(f.t, f.save(f.prepare(current)))
}

func repeatedAdmissionPreservesOutcome(f *fixture) {
	id := domain.RolloutID("duplicate")
	f.create(id)
	turn := f.prepare(f.claim())
	require.Len(f.t, turn.effects.Admissions, 1)
	require.NoError(f.t, f.save(turn))
	f.advance(time.Second)
	f.report(id, domain.DeliveryStateAccepted)
	accepted := f.delivery(id)
	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.Deliveries().Admit(f.ctx, turn.effects.Admissions[0]))
	})
	require.Equal(f.t, accepted.Snapshot(), f.delivery(id).Snapshot())
	conflict := accepted.Snapshot()
	conflict.Manifests = nil
	tx := f.begin()
	defer tx.RollbackOnExit()
	require.ErrorIs(f.t, tx.Deliveries().Admit(f.ctx, domain.DeliveryFromSnapshot(conflict)), domain.ErrAlreadyExists)
	require.NoError(f.t, tx.Rollback())
	require.Equal(f.t, accepted.Snapshot(), f.delivery(id).Snapshot())
}

func admissionComparesExactNumbers(f *fixture) {
	id := domain.RolloutID("numeric-admission")
	f.create(id)
	generation := f.desired(id)
	delivery := func(raw string) domain.Delivery {
		manifests := []domain.Manifest{{ManifestType: "contract.manifest", ManifestID: "manifest", Raw: json.RawMessage(raw)}}
		return domain.NewDelivery("delivery", domain.FulfillmentID(id), target, manifests, generation, f.now)
	}
	original := delivery(`{"n":1e3,"values":[9.007199254740993e+15,1e-3,-0.0e20,-1000E-1]}`)
	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.Deliveries().Admit(f.ctx, original))
	})
	f.advance(time.Second)
	f.report(id, domain.DeliveryStateAccepted)
	accepted := f.delivery(id).Snapshot()
	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.Deliveries().Admit(f.ctx, original))
		equivalent := delivery(`{"values":[9007199254740993,0.0010,0,-100.00],"n":1000}`)
		require.NoError(f.t, tx.Deliveries().Admit(f.ctx, equivalent))

		different := delivery(`{"values":[9007199254740992,0.0010,0,-100.00],"n":1000}`)
		require.ErrorIs(f.t, tx.Deliveries().Admit(f.ctx, different), domain.ErrAlreadyExists)
		stringValue := delivery(`{"values":[9007199254740993,0.0010,0,-100.00],"n":"1000"}`)
		require.ErrorIs(f.t, tx.Deliveries().Admit(f.ctx, stringValue), domain.ErrAlreadyExists)
	})
	require.Equal(f.t, accepted, f.delivery(id).Snapshot())
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store domain.Store
	now   time.Time
}

type turn struct {
	rollout *domain.Rollout
	claim   domain.RolloutClaim
	effects domain.RolloutEffects
}

func (f *fixture) create(id domain.RolloutID) {
	f.t.Helper()
	f.write(func(tx domain.Tx) { f.insert(tx, id) })
}

func (f *fixture) insert(tx domain.Tx, id domain.RolloutID) {
	f.t.Helper()
	def, err := tx.ExtensionResources().GetType(f.ctx, resource)
	require.NoError(f.t, err)
	fID := domain.FulfillmentID(id)
	er := domain.NewExtensionResource(domain.NewExtensionResourceUID(), resource, name(id), f.now, domain.WithManagedState(fID))
	intent, err := er.RecordIntent([]byte(`{}`), f.now)
	require.NoError(f.t, err)
	manifest, placement, strategy := def.Management().Relation().DeriveStrategies(intent)
	aggregate := domain.NewFulfillment(fID, domain.DeliveryAuth{}, nil, nil, f.now)
	aggregate.AdvanceManifestStrategy(manifest, f.now)
	aggregate.AdvancePlacementStrategy(placement, f.now)
	aggregate.AdvanceRolloutStrategy(strategy, f.now)
	rollout, err := domain.NewRollout(aggregate)
	require.NoError(f.t, err)
	require.NoError(f.t, tx.Fulfillments().Create(f.ctx, aggregate))
	require.NoError(f.t, tx.ExtensionResources().Create(f.ctx, er))
	require.NoError(f.t, tx.Rollouts().Create(f.ctx, rollout))
}

func (f *fixture) claim() turn {
	f.t.Helper()
	var work turn
	f.write(func(tx domain.Tx) {
		var err error
		work.rollout, work.claim, err = tx.Rollouts().Claim(f.ctx, domain.ClaimOptions{Lease: lease})
		require.NoError(f.t, err)
	})
	return work
}

func (f *fixture) noClaim() {
	f.t.Helper()
	tx := f.begin()
	defer tx.RollbackOnExit()
	_, _, err := tx.Rollouts().Claim(f.ctx, domain.ClaimOptions{Lease: lease})
	require.ErrorIs(f.t, err, domain.ErrNotFound)
}

func (f *fixture) admit() {
	f.t.Helper()
	work := f.prepare(f.claim())
	require.Len(f.t, work.effects.Admissions, 1)
	require.NoError(f.t, f.save(work))
}

func (f *fixture) prepare(work turn) turn {
	f.t.Helper()
	f.read(func(tx domain.Tx) {
		id := domain.FulfillmentID(work.claim.ID)
		desired, err := tx.Fulfillments().GetDesired(f.ctx, id)
		require.NoError(f.t, err)
		outcomes, err := tx.Deliveries().ListOutcomes(f.ctx, work.claim.ID)
		require.NoError(f.t, err)
		work.effects, err = work.rollout.Advance(domain.RolloutTurnInputs{
			Now: f.now, DesiredGeneration: desired.Generation, Deliveries: outcomes,
			LoadDesired: func() (*domain.Fulfillment, error) { return tx.Fulfillments().Get(f.ctx, id) },
			LoadManifests: func(ref domain.IntentRef) ([]domain.Manifest, error) {
				return domain.GenerateManagedResourceManifests(f.ctx, tx.ExtensionResources(), ref)
			},
		})
		require.NoError(f.t, err)
	})
	return work
}

func (f *fixture) save(work turn) error {
	f.t.Helper()
	tx := f.begin()
	defer tx.RollbackOnExit()
	if err := f.persist(tx, work); err != nil {
		return err
	}
	return tx.Commit()
}

func (f *fixture) persist(tx domain.Tx, work turn) error {
	if work.effects.Dispatch != nil {
		work.rollout.RetryDispatchAt(f.now.Add(retryDelay))
	}
	if err := tx.Rollouts().Update(f.ctx, work.rollout, work.claim); err != nil {
		return err
	}
	for _, d := range work.effects.Admissions {
		if err := tx.Deliveries().Admit(f.ctx, d); err != nil {
			return err
		}
	}
	return nil
}

func (f *fixture) release(claim domain.RolloutClaim) {
	f.t.Helper()
	f.write(func(tx domain.Tx) { require.NoError(f.t, tx.Rollouts().Release(f.ctx, claim)) })
}

func (f *fixture) replan(id domain.RolloutID) {
	f.t.Helper()
	f.write(func(tx domain.Tx) {
		aggregate, err := tx.Fulfillments().Get(f.ctx, domain.FulfillmentID(id))
		require.NoError(f.t, err)
		require.NoError(f.t, aggregate.ReplanRollout(domain.FulfillmentReplan{}, f.now))
		require.NoError(f.t, tx.Fulfillments().Update(f.ctx, aggregate))
		woke, err := tx.Rollouts().Wake(f.ctx, id)
		require.NoError(f.t, err)
		require.True(f.t, woke)
	})
}

func (f *fixture) report(id domain.RolloutID, state domain.DeliveryState) {
	f.t.Helper()
	f.write(func(tx domain.Tx) { f.record(tx, id, state) })
}

func (f *fixture) record(tx domain.Tx, id domain.RolloutID, state domain.DeliveryState) {
	f.t.Helper()
	woke, err := tx.Rollouts().Wake(f.ctx, id)
	require.NoError(f.t, err)
	require.True(f.t, woke)
	d, err := tx.Deliveries().GetByFulfillmentTarget(f.ctx, domain.FulfillmentID(id), target)
	require.NoError(f.t, err)
	previous := d.State()
	require.NoError(f.t, d.RecordResult(domain.DeliveryResult{State: state}, f.now))
	saved, err := tx.Deliveries().SaveReport(f.ctx, d, previous)
	require.NoError(f.t, err)
	require.True(f.t, saved)
}

func (f *fixture) completed(id domain.RolloutID, generation domain.Generation) {
	f.t.Helper()
	f.read(func(tx domain.Tx) {
		rollout, err := tx.Rollouts().Get(f.ctx, id)
		require.NoError(f.t, err)
		require.Equal(f.t, generation, rollout.ObservedInputs().Generation)
	})
}

func (f *fixture) desired(id domain.RolloutID) domain.Generation {
	f.t.Helper()
	var desired domain.DesiredRollout
	f.read(func(tx domain.Tx) {
		var err error
		desired, err = tx.Fulfillments().GetDesired(f.ctx, domain.FulfillmentID(id))
		require.NoError(f.t, err)
	})
	return desired.Generation
}

func (f *fixture) delivery(id domain.RolloutID) *domain.Delivery {
	f.t.Helper()
	var delivery domain.Delivery
	f.read(func(tx domain.Tx) {
		var err error
		delivery, err = tx.Deliveries().GetByFulfillmentTarget(f.ctx, domain.FulfillmentID(id), target)
		require.NoError(f.t, err)
	})
	return &delivery
}

func (f *fixture) noDelivery(id domain.RolloutID) {
	f.t.Helper()
	f.read(func(tx domain.Tx) {
		_, err := tx.Deliveries().GetByFulfillmentTarget(f.ctx, domain.FulfillmentID(id), target)
		require.ErrorIs(f.t, err, domain.ErrNotFound)
	})
}

func (f *fixture) advance(d time.Duration) { f.now = f.now.Add(d) }

func (f *fixture) begin() domain.Tx {
	f.t.Helper()
	tx, err := f.store.Begin(f.ctx)
	require.NoError(f.t, err)
	return tx
}

func (f *fixture) write(fn func(domain.Tx)) {
	f.t.Helper()
	tx := f.begin()
	defer tx.RollbackOnExit()
	fn(tx)
	require.NoError(f.t, tx.Commit())
}

func (f *fixture) read(fn func(domain.Tx)) {
	f.t.Helper()
	tx, err := f.store.BeginReadOnly(f.ctx)
	require.NoError(f.t, err)
	defer tx.RollbackOnExit()
	fn(tx)
	require.NoError(f.t, tx.Commit())
}

func name(id domain.RolloutID) domain.ResourceName {
	return domain.ResourceName("workloads/" + string(id))
}
