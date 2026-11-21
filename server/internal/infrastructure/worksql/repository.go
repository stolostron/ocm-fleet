// Package worksql implements the transaction-bound fulfillment scheduler
// shared by SQLite and PostgreSQL.
package worksql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

var _ domain.WorkRepository = (*Repository)(nil)

// Repository uses microseconds from the database clock for due times and
// leases. Tests substitute Clock to control time across database connections.
type Repository struct {
	Tx        *sql.Tx
	Clock     func() time.Time
	TimeSQL   string
	ClaimLock string
}

func (r *Repository) Enqueue(ctx context.Context, id domain.FulfillmentID, generation domain.Generation, lease time.Duration) (domain.WorkClaim, error) {
	var token any
	if lease > 0 {
		token = uuid.NewString()
	}
	row := r.Tx.QueryRowContext(ctx, r.timing(5)+`
		INSERT INTO fulfillment_work (fulfillment_id, generation, revision, due_at, token, lease_until)
		SELECT $1, $2, 1, value, CAST($3 AS TEXT), CASE WHEN $3 IS NOT NULL THEN value + CAST($4 AS BIGINT) END
		FROM timing
		RETURNING fulfillment_id, generation, revision, token, lease_until, due_at`,
		string(id), int64(generation), token, lease.Microseconds(), r.clockValue())
	item, err := scan(row)
	return item.WorkClaim, err
}

func (r *Repository) Supersede(ctx context.Context, id domain.FulfillmentID, generation domain.Generation) error {
	_, err := r.Tx.ExecContext(ctx, r.timing(3)+`
		INSERT INTO fulfillment_work (fulfillment_id, generation, revision, due_at)
		SELECT $1, $2, 1, value FROM timing WHERE TRUE
		ON CONFLICT (fulfillment_id) DO UPDATE SET
			generation = excluded.generation, revision = fulfillment_work.revision + 1, due_at = excluded.due_at
		WHERE fulfillment_work.generation < excluded.generation`,
		string(id), int64(generation), r.clockValue())
	return err
}

func (r *Repository) Wake(ctx context.Context, id domain.FulfillmentID, generation domain.Generation) (bool, error) {
	result, err := r.Tx.ExecContext(ctx, r.timing(3)+`
		UPDATE fulfillment_work SET revision = revision + 1, due_at = (SELECT value FROM timing)
		WHERE fulfillment_id = $1 AND generation = $2`,
		string(id), int64(generation), r.clockValue())
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

func (r *Repository) Claim(ctx context.Context, lease time.Duration) (domain.WorkClaim, error) {
	row := r.Tx.QueryRowContext(ctx, r.timing(3)+`, candidate AS (
		SELECT fulfillment_id FROM fulfillment_work
		WHERE eligible_at <= (SELECT value FROM timing)
		ORDER BY eligible_at, fulfillment_id LIMIT 1 `+r.ClaimLock+`
	)
	UPDATE fulfillment_work SET token = $1, lease_until = (SELECT value FROM timing) + $2
	WHERE fulfillment_id = (SELECT fulfillment_id FROM candidate)
	RETURNING fulfillment_id, generation, revision, token, lease_until, due_at`,
		uuid.NewString(), lease.Microseconds(), r.clockValue())
	item, err := scan(row)
	return item.WorkClaim, err
}

func (r *Repository) Get(ctx context.Context, id domain.FulfillmentID) (domain.WorkItem, error) {
	return scan(r.Tx.QueryRowContext(ctx, `
		SELECT fulfillment_id, generation, revision, token, lease_until, due_at
		FROM fulfillment_work WHERE fulfillment_id = $1`, string(id)))
}

func (r *Repository) Now(ctx context.Context) (time.Time, error) {
	var micros int64
	err := r.Tx.QueryRowContext(ctx, r.timing(1)+` SELECT value FROM timing`, r.clockValue()).Scan(&micros)
	return time.UnixMicro(micros).UTC(), err
}

func (r *Repository) Finish(ctx context.Context, claim domain.WorkClaim, next domain.WorkDisposition) error {
	const fence = ` WHERE fulfillment_id = $1 AND generation = $2 AND revision = $3 AND token = $4`
	args := []any{string(claim.ID), int64(claim.Generation), claim.Revision, claim.Token}
	var result sql.Result
	var err error
	if next.Done {
		result, err = r.Tx.ExecContext(ctx, `DELETE FROM fulfillment_work`+fence, args...)
	} else {
		var due any
		if next.DueAt != nil {
			due = next.DueAt.UnixMicro()
		}
		result, err = r.Tx.ExecContext(ctx,
			`UPDATE fulfillment_work SET token = NULL, lease_until = NULL, due_at = $5`+fence,
			append(args, due)...)
	}
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count == 0 {
		return domain.ErrStaleWork
	}
	return nil
}

func (r *Repository) Release(ctx context.Context, claim domain.WorkClaim) error {
	_, err := r.Tx.ExecContext(ctx, `
		UPDATE fulfillment_work SET token = NULL, lease_until = NULL
		WHERE fulfillment_id = $1 AND token = $2`, string(claim.ID), claim.Token)
	return err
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

func scan(row *sql.Row) (domain.WorkItem, error) {
	var item domain.WorkItem
	var token sql.NullString
	var lease, due sql.NullInt64
	if err := row.Scan(&item.ID, &item.Generation, &item.Revision, &token, &lease, &due); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return domain.WorkItem{}, domain.ErrNotFound
		}
		return domain.WorkItem{}, fmt.Errorf("read fulfillment work: %w", err)
	}
	item.Token = token.String
	if lease.Valid {
		item.ExpiresAt = time.UnixMicro(lease.Int64).UTC()
	}
	if due.Valid {
		t := time.UnixMicro(due.Int64).UTC()
		item.DueAt = &t
	}
	return item, nil
}
