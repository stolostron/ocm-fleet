package application

import (
	"context"
	"errors"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// DurableExecutor runs the request pod's bounded worker pool and recovery
// scans. The store is authoritative and hints only accelerate discovery.
type DurableExecutor struct {
	worker   DurableRolloutWorker
	slots    int
	interval time.Duration
	hints    chan struct{}
	onError  func(error)
}

// NewDurableExecutor configures the local worker pool and scan interval.
func NewDurableExecutor(worker DurableRolloutWorker, slots int, interval time.Duration, onError func(error)) *DurableExecutor {
	return &DurableExecutor{
		worker: worker, slots: slots, interval: interval, hints: make(chan struct{}, 1), onError: onError,
	}
}

// Notify offers a local hint. A full channel already has a scan pending.
func (e *DurableExecutor) Notify() {
	select {
	case e.hints <- struct{}{}:
	default:
	}
}

// Run scans on startup, after a local hint, and periodically. Cancel its
// process context to stop claiming and wait for the running turns to exit.
func (e *DurableExecutor) Run(ctx context.Context) {
	ticker := time.NewTicker(e.interval)
	defer ticker.Stop()
	var running sync.WaitGroup
	defer running.Wait()
	active := make(map[domain.RolloutID]struct{}, e.slots)
	finished := make(chan domain.RolloutID, e.slots)
	e.Notify()
	for ctx.Err() == nil {
		select {
		case <-ctx.Done():
			return
		case id := <-finished:
			delete(active, id)
		case <-e.hints:
		case <-ticker.C:
		}
		for ctx.Err() == nil && len(active) < e.slots {
			// A stalled call retains one local slot across lease expiry.
			// Exclude its key when selecting the next due row.
			rollout, claim, err := e.worker.Claim(ctx, slices.Collect(maps.Keys(active))...)
			if err != nil {
				if !errors.Is(err, domain.ErrNotFound) {
					e.observe(ctx, err)
				}
				break
			}
			active[claim.ID] = struct{}{}
			running.Go(func() {
				defer func() { finished <- claim.ID }()
				e.observe(ctx, e.worker.RunTurn(ctx, rollout, claim))
			})
		}
	}
}

func (e *DurableExecutor) observe(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil && e.onError != nil {
		e.onError(err)
	}
}
