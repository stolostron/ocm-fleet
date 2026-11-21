package worksql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

var _ domain.RolloutRepository = (*Rollouts)(nil)

// Rollouts persists the fulfillment's durable rollout checkpoint.
type Rollouts struct {
	Tx      *sql.Tx
	RowLock string
}

func (r *Rollouts) Create(ctx context.Context, id domain.FulfillmentID, checkpoint domain.RolloutCheckpoint) error {
	_, err := r.Tx.ExecContext(ctx, `
		INSERT INTO fulfillment_rollouts (fulfillment_id, generation, delivery_id, retry_at, result_message, complete)
		VALUES ($1, $2, $3, $4, $5, $6)`, checkpointArgs(id, checkpoint)...)
	return err
}

func (r *Rollouts) Get(ctx context.Context, id domain.FulfillmentID) (domain.RolloutCheckpoint, error) {
	return r.load(ctx, id, "")
}

func (r *Rollouts) Lock(ctx context.Context, id domain.FulfillmentID) (domain.RolloutCheckpoint, error) {
	return r.load(ctx, id, r.RowLock)
}

func (r *Rollouts) Save(ctx context.Context, id domain.FulfillmentID, checkpoint domain.RolloutCheckpoint) error {
	result, err := r.Tx.ExecContext(ctx, `
		UPDATE fulfillment_rollouts SET generation = $2, delivery_id = $3, retry_at = $4, result_message = $5, complete = $6
		WHERE fulfillment_id = $1`, checkpointArgs(id, checkpoint)...)
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return domain.ErrNotFound
	}
	return nil
}

func (r *Rollouts) load(ctx context.Context, id domain.FulfillmentID, lock string) (domain.RolloutCheckpoint, error) {
	var c domain.RolloutCheckpoint
	var retry sql.NullInt64
	err := r.Tx.QueryRowContext(ctx, `
		SELECT generation, delivery_id, retry_at, result_message, complete
		FROM fulfillment_rollouts WHERE fulfillment_id = $1`+lock, string(id)).
		Scan(&c.Generation, &c.DeliveryID, &retry, &c.ResultMessage, &c.Complete)
	if errors.Is(err, sql.ErrNoRows) {
		return c, domain.ErrNotFound
	}
	if err != nil {
		return c, fmt.Errorf("read rollout checkpoint: %w", err)
	}
	if retry.Valid {
		t := time.UnixMicro(retry.Int64).UTC()
		c.RetryAt = &t
	}
	return c, nil
}

func checkpointArgs(id domain.FulfillmentID, c domain.RolloutCheckpoint) []any {
	var retry any
	if c.RetryAt != nil {
		retry = c.RetryAt.UnixMicro()
	}
	return []any{string(id), int64(c.Generation), string(c.DeliveryID), retry, c.ResultMessage, c.Complete}
}
