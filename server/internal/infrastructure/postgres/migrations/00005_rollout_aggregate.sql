-- +goose Up
ALTER TABLE fulfillment_rollouts ADD COLUMN version BIGINT NOT NULL DEFAULT 1 CHECK (version > 0);
ALTER TABLE fulfillment_rollouts ADD COLUMN retired BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE fulfillment_rollouts ADD COLUMN state TEXT NOT NULL DEFAULT 'creating';
ALTER TABLE fulfillment_rollouts ADD COLUMN pause_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE fulfillment_rollouts ADD COLUMN status_reason TEXT NOT NULL DEFAULT '';
ALTER TABLE fulfillment_rollouts ADD COLUMN resolved_targets JSONB NOT NULL DEFAULT '[]';
ALTER TABLE fulfillment_rollouts ADD COLUMN observed_generation BIGINT NOT NULL DEFAULT 0;
ALTER TABLE fulfillment_rollouts ADD COLUMN completed_at TEXT NOT NULL DEFAULT '';

-- Copy the old fulfillment's status into the rollout that now owns it.
UPDATE fulfillment_rollouts AS r SET
    state = f.state,
    pause_reason = f.pause_reason,
    status_reason = f.status_reason,
    resolved_targets = f.resolved_targets,
    observed_generation = f.observed_generation,
    completed_at = CASE WHEN f.observed_generation <> 0 THEN f.updated_at ELSE '' END
FROM fulfillments f
WHERE r.fulfillment_id = f.id;

-- A converged rollout used to drop its schedule. It can now wake by updating
-- an existing parked row. Existing wakes, claims and deadlines stay in place.
INSERT INTO fulfillment_work (fulfillment_id, generation, revision)
SELECT r.fulfillment_id, r.generation, 1 FROM fulfillment_rollouts r
WHERE NOT EXISTS (SELECT 1 FROM fulfillment_work w WHERE w.fulfillment_id = r.fulfillment_id);

-- +goose Down
-- The old engine has no retired marker and could treat a retired row as live.
CREATE TEMP TABLE rollout_downgrade (supported BOOLEAN NOT NULL CHECK (supported));
INSERT INTO rollout_downgrade SELECT NOT retired FROM fulfillment_rollouts;
DROP TABLE rollout_downgrade;

UPDATE fulfillments AS f SET
    state = r.state,
    pause_reason = r.pause_reason,
    status_reason = r.status_reason,
    resolved_targets = r.resolved_targets,
    observed_generation = r.observed_generation,
    updated_at = CASE WHEN r.completed_at > f.updated_at THEN r.completed_at ELSE f.updated_at END
FROM fulfillment_rollouts r
WHERE r.fulfillment_id = f.id;

DELETE FROM fulfillment_work
WHERE due_at IS NULL AND token IS NULL AND EXISTS (
    SELECT 1 FROM fulfillment_rollouts r JOIN fulfillments f ON f.id = r.fulfillment_id
    WHERE r.fulfillment_id = fulfillment_work.fulfillment_id
        AND r.observed_generation = r.generation AND r.generation = f.generation
);

ALTER TABLE fulfillment_rollouts DROP COLUMN completed_at;
ALTER TABLE fulfillment_rollouts DROP COLUMN observed_generation;
ALTER TABLE fulfillment_rollouts DROP COLUMN resolved_targets;
ALTER TABLE fulfillment_rollouts DROP COLUMN status_reason;
ALTER TABLE fulfillment_rollouts DROP COLUMN pause_reason;
ALTER TABLE fulfillment_rollouts DROP COLUMN state;
ALTER TABLE fulfillment_rollouts DROP COLUMN retired;
ALTER TABLE fulfillment_rollouts DROP COLUMN version;
