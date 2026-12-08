// Package rolloutsql persists the opt-in Rollout aggregate on SQLite and
// PostgreSQL. The checkpoint and its indexed scheduling row share a transaction.
package rolloutsql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/worksql"
)

var _ domain.RolloutRepository = (*Repository)(nil)

type Repository struct {
	Tx       *sql.Tx
	Schedule worksql.Repository
}

func (r *Repository) Create(ctx context.Context, rollout *domain.Rollout) error {
	snapshot := rollout.Snapshot()
	args, err := rolloutArgs(snapshot)
	if err != nil {
		return err
	}
	if _, err := r.Tx.ExecContext(ctx, `
		INSERT INTO fulfillment_rollouts
			(fulfillment_id, generation, plan, state, pause_reason, status_reason, resolved_targets, observed_generation, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`, args...); err != nil {
		return err
	}
	return r.Schedule.Start(ctx, snapshot.ID, snapshot.Plan.Executing.Generation)
}

func (r *Repository) Get(ctx context.Context, id domain.RolloutID) (*domain.Rollout, error) {
	s := domain.RolloutSnapshot{ID: id}
	var plan, targets []byte
	var completedAt string
	err := r.Tx.QueryRowContext(ctx, `
		SELECT version, plan, state, pause_reason, status_reason, resolved_targets, completed_at
		FROM fulfillment_rollouts WHERE fulfillment_id = $1 AND NOT retired`, string(id)).
		Scan(&s.Version, &plan, &s.Status.State, &s.Status.PauseReason, &s.Status.StatusReason, &targets, &completedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, domain.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(plan, &s.Plan); err != nil {
		return nil, fmt.Errorf("decode rollout plan: %w", err)
	}
	if err := json.Unmarshal(targets, &s.Status.ResolvedTargets); err != nil {
		return nil, fmt.Errorf("decode rollout placement coverage: %w", err)
	}
	if completedAt != "" {
		s.Status.CompletedAt, err = time.Parse(time.RFC3339, completedAt)
		if err != nil {
			return nil, err
		}
	}
	return domain.RolloutFromSnapshot(s), nil
}

func (r *Repository) Claim(ctx context.Context, options domain.ClaimOptions) (*domain.Rollout, domain.RolloutClaim, error) {
	claim, err := r.Schedule.Claim(ctx, options)
	if err != nil {
		return nil, domain.RolloutClaim{}, err
	}
	rollout, err := r.Get(ctx, claim.ID)
	if err != nil {
		return nil, domain.RolloutClaim{}, fmt.Errorf("load claimed rollout: %w", err)
	}
	claim.BaseVersion = rollout.Version()
	return rollout, claim, nil
}

func (r *Repository) Update(ctx context.Context, rollout *domain.Rollout, claim domain.RolloutClaim) error {
	if claim.ID != rollout.ID() || claim.BaseVersion != rollout.Version() {
		return domain.ErrStaleRollout
	}
	snapshot := rollout.Snapshot()
	args, err := rolloutArgs(snapshot)
	if err != nil {
		return err
	}
	// Save and retirement take the checkpoint lock before the schedule lock.
	// The caller rolls back this write if the schedule no longer owns the token.
	result, err := r.Tx.ExecContext(ctx, `
		UPDATE fulfillment_rollouts SET version = version + 1, generation = $2, plan = $3,
			state = $4, pause_reason = $5, status_reason = $6, resolved_targets = $7, observed_generation = $8, completed_at = $9
		WHERE fulfillment_id = $1 AND version = $10 AND NOT retired`, append(args, claim.BaseVersion)...)
	if err := checkVersion(result, err); err != nil {
		return err
	}
	return r.Schedule.Finish(ctx, claim, snapshot.Plan.Executing.Generation, snapshot.DueAt)
}

func (r *Repository) Delete(ctx context.Context, id domain.RolloutID, version int64) error {
	// The retired marker still routes reports for retained deliveries to the
	// durable engine while the owning fulfillment exists.
	result, err := r.Tx.ExecContext(ctx, `
		UPDATE fulfillment_rollouts SET retired = TRUE, version = version + 1
		WHERE fulfillment_id = $1 AND version = $2 AND NOT retired`, string(id), version)
	if err := checkVersion(result, err); err != nil {
		return err
	}
	return r.Schedule.Delete(ctx, id)
}

func (r *Repository) Wake(ctx context.Context, id domain.RolloutID) (bool, error) {
	return r.Schedule.Wake(ctx, id)
}

func (r *Repository) Release(ctx context.Context, claim domain.RolloutClaim) error {
	return r.Schedule.Release(ctx, claim)
}

func (r *Repository) Owns(ctx context.Context, id domain.RolloutID) (bool, error) {
	var owned bool
	err := r.Tx.QueryRowContext(ctx, `
		SELECT EXISTS(SELECT 1 FROM fulfillment_rollouts WHERE fulfillment_id = $1)`, string(id)).Scan(&owned)
	return owned, err
}

func (r *Repository) Now(ctx context.Context) (time.Time, error) {
	return r.Schedule.Now(ctx)
}

func checkVersion(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return domain.ErrStaleRollout
	}
	return err
}

func rolloutArgs(s domain.RolloutSnapshot) ([]any, error) {
	plan, err := json.Marshal(s.Plan)
	if err != nil {
		return nil, err
	}
	targets, err := json.Marshal(s.Status.ResolvedTargets)
	if err != nil {
		return nil, err
	}
	var completedAt string
	if !s.Status.CompletedAt.IsZero() {
		completedAt = s.Status.CompletedAt.UTC().Format(time.RFC3339)
	}
	return []any{
		string(s.ID), int64(s.Plan.Executing.Generation), string(plan),
		string(s.Status.State), s.Status.PauseReason, s.Status.StatusReason, string(targets),
		int64(s.Plan.Observed.Generation), completedAt,
	}, nil
}
