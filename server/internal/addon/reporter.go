// Package addon provides delivery behavior shared by embedded addons.
package addon

import (
	"context"
	"math/rand/v2"
	"sync"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// ResultReporter keeps the outcome in the delivery worker until the
// platform accepts it. Repeating the report, not the target operation,
// preserves the original result and any outputs produced by the attempt.
type ResultReporter struct {
	domain.DeliveryReporter
	stopped chan struct{}
	once    sync.Once
}

func NewResultReporter(reporter domain.DeliveryReporter) *ResultReporter {
	return &ResultReporter{DeliveryReporter: reporter, stopped: make(chan struct{})}
}

// StopRetries lets work finishing during shutdown make its final report
// but leaves any uncommitted work to active-delivery recovery at startup.
func (r *ResultReporter) StopRetries() {
	r.once.Do(func() { close(r.stopped) })
}

func (r *ResultReporter) ReportResult(ctx context.Context, id domain.DeliveryID, generation domain.Generation, result domain.DeliveryResult) error {
	if !result.State.IsTerminal() {
		return r.DeliveryReporter.ReportResult(ctx, id, generation, result)
	}
	// Bound each call, not the lifetime of the result. After an ACK there
	// may be no more dispatches, and the outbox only covers committed work.
	backoff := time.Second
	for {
		attempt, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := r.DeliveryReporter.ReportResult(attempt, id, generation, result)
		cancel()
		if err == nil || domain.IsTerminal(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-r.stopped:
			return err
		case <-time.After(backoff/2 + rand.N(backoff/2)):
		}
		backoff = min(2*backoff, 15*time.Second)
	}
}
