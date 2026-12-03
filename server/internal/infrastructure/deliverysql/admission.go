package deliverysql

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math/big"
	"strings"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

// Admit starts the next generation or confirms that the same operation was
// already admitted. The conflict path leaves its payload and progress intact.
func Admit(ctx context.Context, tx *sql.Tx, d domain.Delivery) error {
	s := d.Snapshot()
	payload, err := json.Marshal(s.Manifests)
	if err != nil {
		return err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO delivery_records
			(id, fulfillment_id, target_id, manifests, generation, state, operation, created_at, updated_at, result_message)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		ON CONFLICT (fulfillment_id, target_id) DO UPDATE SET
			manifests = excluded.manifests, generation = excluded.generation, state = excluded.state,
			operation = excluded.operation, updated_at = excluded.updated_at, result_message = excluded.result_message
		WHERE delivery_records.id = excluded.id AND delivery_records.generation < excluded.generation`,
		string(s.ID), string(s.FulfillmentID), string(s.TargetID), string(payload),
		int64(s.Generation), string(s.State), string(s.Operation),
		s.CreatedAt.UTC().Format(time.RFC3339Nano), s.UpdatedAt.UTC().Format(time.RFC3339Nano), s.ResultMessage)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return err
	}

	var existingID domain.DeliveryID
	var generation domain.Generation
	var operation domain.DeliveryOperation
	var manifests []byte
	err = tx.QueryRowContext(ctx, `
		SELECT id, generation, operation, manifests FROM delivery_records
		WHERE fulfillment_id = $1 AND target_id = $2`, string(s.FulfillmentID), string(s.TargetID)).
		Scan(&existingID, &generation, &operation, &manifests)
	if err != nil {
		return err
	}
	if existingID == s.ID && generation == s.Generation && operation == s.Operation {
		// PostgreSQL JSONB can reorder object keys and rewrite numbers.
		// Compare normalized payloads while preserving numeric precision.
		a, err := normalizedJSON(manifests)
		if err != nil {
			return err
		}
		b, err := normalizedJSON(payload)
		if err != nil {
			return err
		}
		if bytes.Equal(a, b) {
			return nil
		}
	}
	return fmt.Errorf("%w: incompatible admission for delivery %s at generation %d", domain.ErrAlreadyExists, s.ID, s.Generation)
}

// ListOutcomes reads the evidence needed for Rollout without fetching payloads.
func ListOutcomes(ctx context.Context, tx *sql.Tx, id domain.RolloutID) ([]domain.DeliveryOutcome, error) {
	rows, err := tx.QueryContext(ctx, `
		SELECT id, target_id, generation, operation, state, result_message
		FROM delivery_records WHERE fulfillment_id = $1`, string(id))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []domain.DeliveryOutcome
	for rows.Next() {
		var d domain.DeliveryOutcome
		if err := rows.Scan(&d.ID, &d.TargetID, &d.Generation, &d.Operation, &d.State, &d.ResultMessage); err != nil {
			return nil, err
		}
		result = append(result, d)
	}
	return result, rows.Err()
}

func normalizedJSON(raw []byte) ([]byte, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var value any
	if err := d.Decode(&value); err != nil {
		return nil, err
	}
	return json.Marshal(normalizeNumbers(value))
}

func normalizeNumbers(value any) any {
	switch value := value.(type) {
	case json.Number:
		return normalizedNumber(value)
	case []any:
		for i, item := range value {
			value[i] = normalizeNumbers(item)
		}
	case map[string]any:
		for key, item := range value {
			value[key] = normalizeNumbers(item)
		}
	}
	return value
}

// normalizedNumber keeps a decimal's coefficient and exponent separate, so
// even a large exponent needs space proportional to the input's length.
func normalizedNumber(number json.Number) json.Number {
	mantissa := string(number)
	var exponent big.Int
	if i := strings.IndexAny(mantissa, "eE"); i >= 0 {
		// The JSON decoder has already validated the exponent.
		exponent.SetString(mantissa[i+1:], 10)
		mantissa = mantissa[:i]
	}
	unsigned, negative := strings.CutPrefix(mantissa, "-")
	whole, fraction, _ := strings.Cut(unsigned, ".")
	digits := strings.TrimLeft(whole+fraction, "0")
	if digits == "" {
		return "0"
	}
	coefficient := strings.TrimRight(digits, "0")
	// Account for the fractional digits and the trailing zeros factored out.
	exponent.Add(&exponent, big.NewInt(int64(len(digits)-len(coefficient)-len(fraction))))
	if negative {
		coefficient = "-" + coefficient
	}
	return json.Number(coefficient + "e" + exponent.String())
}
