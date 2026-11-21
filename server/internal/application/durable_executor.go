package application

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// DurableExecutor owns the request pod's local capacity and the recovery scans.
// Its channels carry hints and committed claims. The store is authoritative.
type DurableExecutor struct {
	worker   DurableFulfillmentWorker
	interval time.Duration
	eager    bool
	onError  func(error)

	slots    chan struct{}
	hints    chan struct{}
	reserved chan domain.WorkClaim
}

// NewDurableExecutor configures the local worker pool and scan interval.
// Eager create may reserve a slot before it begins its transaction.
func NewDurableExecutor(worker DurableFulfillmentWorker, slots int, interval time.Duration, eager bool, onError func(error)) *DurableExecutor {
	return &DurableExecutor{
		worker: worker, interval: interval, eager: eager, onError: onError,
		slots: make(chan struct{}, slots), hints: make(chan struct{}, 1),
		reserved: make(chan domain.WorkClaim, slots),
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
	e.Notify()
	for {
		if ctx.Err() != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case claim := <-e.reserved:
			e.start(ctx, &running, claim)
		case <-e.hints:
			e.scan(ctx, &running)
		case <-ticker.C:
			e.scan(ctx, &running)
		}
	}
}

// reserve holds a slot through create. Complete it with nil on rollback or
// with the committed claim on success.
func (e *DurableExecutor) reserve() (time.Duration, func(*domain.WorkClaim)) {
	if !e.eager || !e.takeSlot() {
		return 0, nil
	}
	return e.worker.Lease, func(claim *domain.WorkClaim) {
		if claim != nil {
			// Every queued claim already holds a slot, so the handoff
			// has capacity even if the scan loop has stopped.
			e.reserved <- *claim
			return
		}
		<-e.slots
		e.Notify()
	}
}

func (e *DurableExecutor) scan(ctx context.Context, running *sync.WaitGroup) {
	for ctx.Err() == nil && e.takeSlot() {
		claim, err := e.worker.Claim(ctx)
		if err != nil {
			<-e.slots
			if !errors.Is(err, domain.ErrNotFound) {
				e.observe(ctx, err)
			}
			return
		}
		e.start(ctx, running, claim)
	}
}

func (e *DurableExecutor) start(ctx context.Context, running *sync.WaitGroup, claim domain.WorkClaim) {
	running.Go(func() {
		defer func() {
			<-e.slots
			e.Notify()
		}()
		e.observe(ctx, e.worker.RunTurn(ctx, claim))
	})
}

func (e *DurableExecutor) observe(ctx context.Context, err error) {
	if err != nil && ctx.Err() == nil && e.onError != nil {
		e.onError(err)
	}
}

func (e *DurableExecutor) takeSlot() bool {
	select {
	case e.slots <- struct{}{}:
		return true
	default:
		return false
	}
}
