-- +goose Up
CREATE TABLE fulfillment_rollouts (
    fulfillment_id TEXT PRIMARY KEY REFERENCES fulfillments(id) ON DELETE CASCADE,
    generation BIGINT NOT NULL,
    delivery_id TEXT NOT NULL,
    retry_at BIGINT,
    result_message TEXT NOT NULL,
    complete BOOLEAN NOT NULL
);

CREATE TABLE fulfillment_work (
    fulfillment_id TEXT PRIMARY KEY REFERENCES fulfillments(id) ON DELETE CASCADE,
    generation BIGINT NOT NULL,
    revision BIGINT NOT NULL CHECK (revision > 0),
    due_at BIGINT,
    token TEXT,
    lease_until BIGINT,
    eligible_at BIGINT GENERATED ALWAYS AS (
        CASE WHEN lease_until > due_at THEN lease_until ELSE due_at END
    ) STORED,
    CHECK ((token IS NULL) = (lease_until IS NULL))
);

CREATE INDEX idx_fulfillment_work_eligible ON fulfillment_work (eligible_at, fulfillment_id)
    WHERE eligible_at IS NOT NULL;

-- +goose Down
DROP TABLE fulfillment_work;
DROP TABLE fulfillment_rollouts;
