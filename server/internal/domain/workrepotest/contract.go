// Package workrepotest tests the scheduler contract against transaction-bound
// stores using the schedules in server/models/scheduler/scheduler_test.qnt.
package workrepotest

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

const lease = time.Minute

var epoch = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// Run exercises the same transaction schedules on each backend.
func Run(t *testing.T, open func(*testing.T, func() time.Time) domain.Store) {
	t.Helper()
	for _, tc := range []struct {
		name string
		run  func(*fixture)
	}{
		{"ReportBeforePark", reportBeforePark},
		{"TakeoverBeforeOldReturn", takeoverBeforeOldReturn},
		{"ExpiredHolderFinishesFirst", expiredHolderFinishesFirst},
		{"AbortCreateAndWake", abortCreateAndWake},
		{"TimedAndIndefiniteWaits", timedAndIndefiniteWaits},
		{"StaleClaimAfterRecreation", staleClaimAfterRecreation},
		{"SupersedePreservesHolderAndFencesTurn", supersedePreservesHolder},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fixture{t: t, ctx: t.Context()}
			f.store = open(t, f.now)
			tc.run(f)
		})
	}
}

func reportBeforePark(f *fixture) {
	f.seed("fulfillment", 0)
	old := f.claim()
	t := f.t

	// The worker has read inputs and left the database before the reporter
	// begins. Hold its decision until the report transaction commits.
	park := make(chan struct{})
	waiting := make(chan struct{})
	finished := make(chan error, 1)
	go func() {
		close(waiting)
		<-park
		finished <- f.finish(old, domain.WorkDisposition{}, func(tx domain.Tx) error {
			aggregate, err := tx.Fulfillments().Get(f.ctx, old.ID)
			if err != nil {
				return err
			}
			aggregate.ApplyReconciliationResult(domain.ReconciliationResult{State: domain.FulfillmentStateFailed})
			if err := tx.Fulfillments().Update(f.ctx, aggregate); err != nil {
				return err
			}
			// A second side effect checks that the guard rolls back the
			// entire turn, including writes to other repositories.
			return tx.Deliveries().Put(f.ctx, domain.NewDelivery("uncommitted", old.ID, "other-target", nil, old.Generation, f.now()))
		})
	}()
	<-waiting
	defer func() {
		select {
		case <-park:
		default:
			close(park)
			<-finished
		}
	}()

	f.write(func(tx domain.Tx) {
		report, err := tx.Deliveries().Get(f.ctx, "delivery")
		require.NoError(t, err)
		require.NoError(t, report.TransitionTo(domain.DeliveryStateDelivered, f.now()))
		require.NoError(t, tx.Deliveries().Put(f.ctx, report))
		woke, err := tx.Work().Wake(f.ctx, old.ID, old.Generation)
		require.NoError(t, err)
		require.True(t, woke)
	})
	close(park)
	require.ErrorIs(t, <-finished, domain.ErrStaleWork)

	item := f.item(old.ID)
	require.Equal(t, old.Token, item.Token)
	require.Equal(t, old.Revision+1, item.Revision)
	require.Equal(t, epoch, *item.DueAt)
	f.release(old)
	f.read(func(tx domain.Tx) {
		aggregate, err := tx.Fulfillments().Get(f.ctx, old.ID)
		require.NoError(t, err)
		require.Equal(t, domain.FulfillmentStateCreating, aggregate.State())
		_, err = tx.Deliveries().Get(f.ctx, "uncommitted")
		require.ErrorIs(t, err, domain.ErrNotFound)
		delivery, err := tx.Deliveries().Get(f.ctx, "delivery")
		require.NoError(t, err)
		require.Equal(t, domain.DeliveryStateDelivered, delivery.State())
	})
	next := f.claim()
	require.NotEqual(t, old.Token, next.Token)
	require.NoError(t, f.finish(next, domain.WorkDisposition{Done: true}, nil))
}

func takeoverBeforeOldReturn(f *fixture) {
	old := f.seed("fulfillment", lease)
	f.advance(lease)
	replacement := f.claim()
	require.Equal(f.t, old.Revision, replacement.Revision)
	require.NotEqual(f.t, old.Token, replacement.Token)
	require.ErrorIs(f.t, f.finish(old, domain.WorkDisposition{Done: true}, nil), domain.ErrStaleWork)
	f.release(old)
	require.Equal(f.t, replacement, f.item(old.ID).WorkClaim)
	require.NoError(f.t, f.finish(replacement, domain.WorkDisposition{}, nil))
	f.noClaim()
}

func expiredHolderFinishesFirst(f *fixture) {
	old := f.seed("fulfillment", lease)
	f.advance(lease)
	deadline := f.now().Add(time.Hour)
	require.NoError(f.t, f.finish(old, domain.WorkDisposition{DueAt: &deadline}, nil))
	f.noClaim()
	require.Equal(f.t, &deadline, f.item(old.ID).DueAt)
	f.advance(time.Hour)
	require.Equal(f.t, old.ID, f.claim().ID)
}

func abortCreateAndWake(f *fixture) {
	tx, err := f.store.Begin(f.ctx)
	require.NoError(f.t, err)
	defer tx.RollbackOnExit()
	aggregate := domain.NewFulfillment("aborted", domain.DeliveryAuth{}, nil, nil, f.now())
	aggregate.Touch(f.now())
	require.NoError(f.t, tx.Fulfillments().Create(f.ctx, aggregate))
	_, err = tx.Work().Enqueue(f.ctx, aggregate.ID(), aggregate.Generation(), lease)
	require.NoError(f.t, err)
	require.NoError(f.t, tx.Rollback())
	f.read(func(tx domain.Tx) {
		_, err := tx.Fulfillments().Get(f.ctx, aggregate.ID())
		require.ErrorIs(f.t, err, domain.ErrNotFound)
		_, err = tx.Work().Get(f.ctx, aggregate.ID())
		require.ErrorIs(f.t, err, domain.ErrNotFound)
	})

	claim := f.seed("fulfillment", lease)
	require.NoError(f.t, f.finish(claim, domain.WorkDisposition{}, nil))
	tx, err = f.store.Begin(f.ctx)
	require.NoError(f.t, err)
	defer tx.RollbackOnExit()
	woke, err := tx.Work().Wake(f.ctx, claim.ID, claim.Generation)
	require.NoError(f.t, err)
	require.True(f.t, woke)
	require.NoError(f.t, tx.Rollback())
	f.noClaim()
	require.Equal(f.t, claim.Revision, f.item(claim.ID).Revision)
}

func timedAndIndefiniteWaits(f *fixture) {
	timer := f.seed("timer", lease)
	f.noClaim()
	deadline := f.now().Add(21 * 24 * time.Hour)
	require.NoError(f.t, f.finish(timer, domain.WorkDisposition{DueAt: &deadline}, nil))
	waiter := f.seed("waiter", lease)
	require.NoError(f.t, f.finish(waiter, domain.WorkDisposition{}, nil))
	f.advance(21*24*time.Hour - time.Microsecond)
	f.noClaim()
	f.advance(time.Microsecond)
	due := f.claim()
	require.Equal(f.t, timer.ID, due.ID)
	// Lose the first recovery attempt before it could checkpoint the timeout.
	f.advance(lease)
	replacement := f.claim()
	require.Equal(f.t, timer.ID, replacement.ID)
	require.NoError(f.t, f.finish(replacement, domain.WorkDisposition{Done: true}, nil))
	f.noClaim()
	require.Nil(f.t, f.item(waiter.ID).DueAt)
}

func staleClaimAfterRecreation(f *fixture) {
	old := f.seed("fulfillment", lease)
	f.advance(lease)
	replacement := f.claim()
	require.NoError(f.t, f.finish(replacement, domain.WorkDisposition{Done: true}, nil))
	var recreated domain.WorkClaim
	f.write(func(tx domain.Tx) {
		var err error
		recreated, err = tx.Work().Enqueue(f.ctx, old.ID, old.Generation, lease)
		require.NoError(f.t, err)
	})
	require.Equal(f.t, old.Revision, recreated.Revision)
	require.NotEqual(f.t, old.Token, recreated.Token)
	require.ErrorIs(f.t, f.finish(old, domain.WorkDisposition{Done: true}, nil), domain.ErrStaleWork)
	f.release(old)
	require.Equal(f.t, recreated, f.item(old.ID).WorkClaim)
}

func supersedePreservesHolder(f *fixture) {
	old := f.seed("fulfillment", lease)
	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.Work().Supersede(f.ctx, old.ID, old.Generation+1))
		woke, err := tx.Work().Wake(f.ctx, old.ID, old.Generation)
		require.NoError(f.t, err)
		require.False(f.t, woke)
	})
	require.Equal(f.t, old.Token, f.item(old.ID).Token)
	require.ErrorIs(f.t, f.finish(old, domain.WorkDisposition{}, nil), domain.ErrStaleWork)
	f.release(old)
	next := f.claim()
	require.Equal(f.t, old.Generation+1, next.Generation)
	require.NoError(f.t, f.finish(next, domain.WorkDisposition{Done: true}, nil))
	f.write(func(tx domain.Tx) {
		require.NoError(f.t, tx.Work().Supersede(f.ctx, old.ID, next.Generation+1))
	})
	require.Equal(f.t, next.Generation+1, f.claim().Generation)
}

type fixture struct {
	t     *testing.T
	ctx   context.Context
	store domain.Store
	ticks atomic.Int64
}

func (f *fixture) now() time.Time { return epoch.Add(time.Duration(f.ticks.Load())) }

func (f *fixture) advance(d time.Duration) { f.ticks.Add(int64(d)) }

func (f *fixture) seed(id domain.FulfillmentID, duration time.Duration) domain.WorkClaim {
	f.t.Helper()
	var claim domain.WorkClaim
	f.write(func(tx domain.Tx) {
		aggregate := domain.NewFulfillment(id, domain.DeliveryAuth{}, nil, nil, f.now())
		aggregate.Touch(f.now())
		require.NoError(f.t, tx.Fulfillments().Create(f.ctx, aggregate))
		if id == "fulfillment" {
			delivery := domain.NewDelivery("delivery", id, "target", nil, aggregate.Generation(), f.now())
			require.NoError(f.t, tx.Deliveries().Put(f.ctx, delivery))
		}
		var err error
		claim, err = tx.Work().Enqueue(f.ctx, id, aggregate.Generation(), duration)
		require.NoError(f.t, err)
	})
	return claim
}

func (f *fixture) claim() domain.WorkClaim {
	f.t.Helper()
	var claim domain.WorkClaim
	f.write(func(tx domain.Tx) {
		var err error
		claim, err = tx.Work().Claim(f.ctx, lease)
		require.NoError(f.t, err)
	})
	return claim
}

func (f *fixture) noClaim() {
	f.t.Helper()
	f.write(func(tx domain.Tx) {
		_, err := tx.Work().Claim(f.ctx, lease)
		require.ErrorIs(f.t, err, domain.ErrNotFound)
	})
}

func (f *fixture) item(id domain.FulfillmentID) domain.WorkItem {
	f.t.Helper()
	var item domain.WorkItem
	f.read(func(tx domain.Tx) {
		var err error
		item, err = tx.Work().Get(f.ctx, id)
		require.NoError(f.t, err)
	})
	return item
}

func (f *fixture) finish(claim domain.WorkClaim, next domain.WorkDisposition, save func(domain.Tx) error) error {
	tx, err := f.store.Begin(f.ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	if save != nil {
		if err := save(tx); err != nil {
			return err
		}
	}
	if err := tx.Work().Finish(f.ctx, claim, next); err != nil {
		return err
	}
	return tx.Commit()
}

func (f *fixture) release(claim domain.WorkClaim) {
	f.t.Helper()
	f.write(func(tx domain.Tx) { require.NoError(f.t, tx.Work().Release(f.ctx, claim)) })
}

func (f *fixture) write(fn func(domain.Tx)) {
	f.t.Helper()
	tx, err := f.store.Begin(f.ctx)
	require.NoError(f.t, err)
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
