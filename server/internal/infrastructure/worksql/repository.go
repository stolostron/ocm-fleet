// Package worksql implements transaction-bound scheduling for SQLite and
// PostgreSQL. It operates on narrow eligibility and claim rows.
package worksql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// Repository uses microseconds from the database clock for due times and
// leases. Tests substitute Clock to control time across database connections.
type Repository struct {
	Tx        *sql.Tx
	Clock     func() time.Time
	TimeSQL   string
	ClaimLock string
}

func (r *Repository) Start(ctx context.Context, id domain.RolloutID, generation domain.Generation) error {
	_, err := r.Tx.ExecContext(ctx, r.timing(3)+`
		INSERT INTO fulfillment_work (fulfillment_id, generation, revision, due_at)
		SELECT $1, $2, 1, value FROM timing`, string(id), int64(generation), r.clockValue())
	return err
}

func (r *Repository) Wake(ctx context.Context, id domain.RolloutID) (bool, error) {
	result, err := r.Tx.ExecContext(ctx, r.timing(2)+`
		UPDATE fulfillment_work SET revision = revision + 1, due_at = (SELECT value FROM timing)
		WHERE fulfillment_id = $1`, string(id), r.clockValue())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n > 0, err
}

func (r *Repository) Claim(ctx context.Context, options domain.ClaimOptions) (domain.RolloutClaim, error) {
	args := []any{uuid.NewString(), options.Lease.Microseconds(), r.clockValue()}
	var exclude string
	if len(options.Skip) > 0 {
		params := make([]string, 0, len(options.Skip))
		for _, id := range options.Skip {
			args = append(args, string(id))
			params = append(params, "$"+strconv.Itoa(len(args)))
		}
		exclude = "AND fulfillment_id NOT IN (" + strings.Join(params, ", ") + ")"
	}
	row := r.Tx.QueryRowContext(ctx, r.timing(3)+`, candidate AS (
		SELECT fulfillment_id FROM fulfillment_work
		WHERE eligible_at <= (SELECT value FROM timing) `+exclude+`
		ORDER BY eligible_at, fulfillment_id LIMIT 1 `+r.ClaimLock+`
	)
	UPDATE fulfillment_work SET token = $1, lease_until = (SELECT value FROM timing) + $2
	WHERE fulfillment_id = (SELECT fulfillment_id FROM candidate)
	RETURNING fulfillment_id, revision, token, lease_until`, args...)

	var claim domain.RolloutClaim
	var leaseUntil int64
	if err := row.Scan(&claim.ID, &claim.WakeSequence, &claim.Token, &leaseUntil); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.RolloutClaim{}, domain.ErrNotFound
		}
		return domain.RolloutClaim{}, fmt.Errorf("claim rollout: %w", err)
	}
	claim.ExpiresAt = time.UnixMicro(leaseUntil).UTC()
	return claim, nil
}

// Finish consumes the token. A wake is scheduling input, so a notification
// newer than the holder's sample retains its due time.
func (r *Repository) Finish(ctx context.Context, claim domain.RolloutClaim, generation domain.Generation, dueAt time.Time) error {
	var due any
	if !dueAt.IsZero() {
		due = dueAt.UnixMicro()
	}
	result, err := r.Tx.ExecContext(ctx, `
		UPDATE fulfillment_work SET token = NULL, lease_until = NULL, generation = $3,
			due_at = CASE WHEN revision > $4 THEN due_at ELSE $5 END
		WHERE fulfillment_id = $1 AND token = $2`,
		string(claim.ID), string(claim.Token), int64(generation), claim.WakeSequence, due)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return domain.ErrStaleRollout
	}
	return err
}

func (r *Repository) Delete(ctx context.Context, id domain.RolloutID) error {
	_, err := r.Tx.ExecContext(ctx, `DELETE FROM fulfillment_work WHERE fulfillment_id = $1`, string(id))
	return err
}

func (r *Repository) Release(ctx context.Context, claim domain.RolloutClaim) error {
	_, err := r.Tx.ExecContext(ctx, `
		UPDATE fulfillment_work SET token = NULL, lease_until = NULL
		WHERE fulfillment_id = $1 AND token = $2`, string(claim.ID), string(claim.Token))
	return err
}

func (r *Repository) Now(ctx context.Context) (time.Time, error) {
	var micros int64
	err := r.Tx.QueryRowContext(ctx, r.timing(1)+` SELECT value FROM timing`, r.clockValue()).Scan(&micros)
	return time.UnixMicro(micros).UTC(), err
}

func (r *Repository) timing(param int) string {
	return "WITH timing AS (SELECT COALESCE(CAST($" + strconv.Itoa(param) + " AS BIGINT), " + r.TimeSQL + ") AS value)"
}

func (r *Repository) clockValue() any {
	if r.Clock == nil {
		return nil
	}
	return r.Clock().UnixMicro()
}
