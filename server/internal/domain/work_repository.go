package domain

import (
	"context"
	"errors"
	"time"
)

// ErrStaleWork requires rolling back the entire turn. The worker may release
// its original claim in a new transaction so a committed wake stays due.
var ErrStaleWork = errors.New("stale work claim or input revision")

// WorkRepository schedules fulfillment turns within the caller's transaction.
// The scheduler contract is modeled in server/models/scheduler.
type WorkRepository interface {
	// Enqueue creates a due row. A positive lease commits a claim with the row.
	Enqueue(ctx context.Context, id FulfillmentID, generation Generation, lease time.Duration) (WorkClaim, error)
	// Supersede makes a new generation due, even if the previous one completed.
	// An existing claim remains owned until released or taken over.
	Supersede(ctx context.Context, id FulfillmentID, generation Generation) error
	// Wake makes an existing row for this generation due and advances its
	// revision. It preserves the current claim and never re-creates work.
	Wake(ctx context.Context, id FulfillmentID, generation Generation) (bool, error)
	// Claim acquires the earliest available due row and snapshots its revision.
	// ErrNotFound indicates there is no eligible work.
	Claim(ctx context.Context, lease time.Duration) (WorkClaim, error)
	Get(ctx context.Context, id FulfillmentID) (WorkItem, error)
	Now(ctx context.Context) (time.Time, error)
	// Finish applies the next schedule if the generation, revision and token
	// still match. After expiry the token stays valid until takeover.
	Finish(ctx context.Context, claim WorkClaim, next WorkDisposition) error
	// Release clears only the given token and leaves the schedule untouched.
	Release(ctx context.Context, claim WorkClaim) error
}

// WorkClaim identifies a worker turn. Each acquisition gets a fresh token.
type WorkClaim struct {
	ID         FulfillmentID
	Generation Generation
	Revision   int64
	Token      string
	ExpiresAt  time.Time
}

// WorkItem is the durable scheduling metadata for a fulfillment.
type WorkItem struct {
	WorkClaim
	DueAt *time.Time
}

// WorkDisposition records the schedule after a successful turn. A nil due
// time parks work until a wake. Done removes the scheduling row.
type WorkDisposition struct {
	DueAt *time.Time
	Done  bool
}
