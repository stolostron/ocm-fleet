// Package deliverysql implements the narrow delivery-report operations
// shared by the SQLite and PostgreSQL repositories.
package deliverysql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

func GetForReport(ctx context.Context, tx *sql.Tx, id domain.DeliveryID, rowLock string) (domain.Delivery, domain.DeliveryReportOwner, error) {
	var s domain.DeliverySnapshot
	var updatedAt string
	var owner domain.DeliveryReportOwner
	err := tx.QueryRowContext(ctx, `
		SELECT id, fulfillment_id, target_id, generation, state, result_message, updated_at,
		       CASE
		           WHEN EXISTS(SELECT 1 FROM fulfillment_rollouts r WHERE r.fulfillment_id = d.fulfillment_id) THEN CAST($2 AS INTEGER)
		           WHEN EXISTS(SELECT 1 FROM fulfillments f WHERE f.id = d.fulfillment_id) THEN CAST($3 AS INTEGER)
		           ELSE CAST($4 AS INTEGER)
		       END
		FROM delivery_records d WHERE d.id = $1`+rowLock,
		string(id), int(domain.DeliveryReportDurable), int(domain.DeliveryReportWorkflow), int(domain.DeliveryReportRetired)).
		Scan(&s.ID, &s.FulfillmentID, &s.TargetID, &s.Generation, &s.State, &s.ResultMessage, &updatedAt, &owner)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Delivery{}, 0, domain.ErrNotFound
	}
	if err != nil {
		return domain.Delivery{}, 0, fmt.Errorf("read delivery report state: %w", err)
	}
	s.UpdatedAt, err = time.Parse(time.RFC3339Nano, updatedAt)
	if err != nil {
		return domain.Delivery{}, 0, fmt.Errorf("parse delivery updated_at: %w", err)
	}
	return domain.DeliveryFromSnapshot(s), owner, nil
}

func SaveReport(ctx context.Context, tx *sql.Tx, d domain.Delivery, previous domain.DeliveryState) (bool, error) {
	result, err := tx.ExecContext(ctx, `
		UPDATE delivery_records SET state = $1, result_message = $2, updated_at = $3
		WHERE fulfillment_id = $4 AND target_id = $5 AND id = $6 AND generation = $7 AND state = $8`,
		string(d.State()), d.ResultMessage(), d.UpdatedAt().UTC().Format(time.RFC3339Nano),
		string(d.FulfillmentID()), string(d.TargetID()), string(d.ID()), int64(d.Generation()), string(previous))
	if err != nil {
		return false, fmt.Errorf("save delivery report: %w", err)
	}
	n, err := result.RowsAffected()
	return n == 1, err
}
