package workflowenginetest

import (
	"context"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// ObserveLockAcquisition calls onStart before the orchestration activity acquires its lock.
func ObserveLockAcquisition(onStart func(context.Context)) domain.FulfillmentObserver {
	return lockAcquisitionObserver{onStart: onStart}
}

type lockAcquisitionObserver struct {
	domain.NoOpFulfillmentObserver
	onStart func(context.Context)
}

func (o lockAcquisitionObserver) AcquireLockStarted(ctx context.Context, _ domain.FulfillmentID) (context.Context, domain.AcquireLockProbe) {
	o.onStart(ctx)
	return ctx, domain.NoOpAcquireLockProbe{}
}
