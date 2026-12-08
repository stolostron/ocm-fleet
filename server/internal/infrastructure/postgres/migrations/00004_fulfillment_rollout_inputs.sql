-- +goose Up
ALTER TABLE delivery_records ADD COLUMN result_message TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_delivery_records_id ON delivery_records (id);
UPDATE delivery_records AS d SET result_message = r.result_message
FROM fulfillment_rollouts r
WHERE r.fulfillment_id = d.fulfillment_id AND r.delivery_id = d.id AND r.generation = d.generation;

ALTER TABLE fulfillment_rollouts ADD COLUMN plan JSONB NOT NULL DEFAULT '{}';

-- The first prototype used one target and only bumped the generation on
-- replan. Its strategy versions are therefore the inputs to both the
-- executing and the last observed generation.
UPDATE fulfillment_rollouts AS r SET plan = jsonb_build_object(
    'Executing', jsonb_build_object(
        'Generation', r.generation, 'ManifestVersion', f.manifest_strategy_version,
        'PlacementVersion', f.placement_strategy_version, 'RolloutVersion', f.rollout_strategy_version
    ),
    'Observed', CASE WHEN f.observed_generation = 0 THEN '{}'::jsonb ELSE jsonb_build_object(
        'Generation', f.observed_generation, 'ManifestVersion', f.manifest_strategy_version,
        'PlacementVersion', f.placement_strategy_version, 'RolloutVersion', f.rollout_strategy_version
    ) END,
    'Intent', ms.spec->'IntentRef',
    'Targets', ps.spec->'Targets',
    'Policy', coalesce(rs.spec->>'VersionConflictPolicy', 'restart'),
    'Deliveries', coalesce((
        SELECT jsonb_build_object(d.target_id, jsonb_build_object(
            'Generation', d.generation, 'RetryAtMicros', coalesce(r.retry_at, 0)
        ))
        FROM delivery_records d
        WHERE d.fulfillment_id = r.fulfillment_id AND d.id = r.delivery_id AND d.generation = r.generation
    ), '{}'::jsonb)
)
FROM fulfillments f
JOIN manifest_strategies ms ON ms.fulfillment_id = f.id AND ms.version = f.manifest_strategy_version
JOIN placement_strategies ps ON ps.fulfillment_id = f.id AND ps.version = f.placement_strategy_version
JOIN rollout_strategies rs ON rs.fulfillment_id = f.id AND rs.version = f.rollout_strategy_version
WHERE r.fulfillment_id = f.id;

ALTER TABLE fulfillment_rollouts DROP COLUMN delivery_id, DROP COLUMN retry_at, DROP COLUMN result_message, DROP COLUMN complete;

-- +goose Down
-- The old prototype cannot resume a multi-target or superseding execution.
CREATE TEMP TABLE fulfillment_rollout_downgrade (supported BOOLEAN NOT NULL CHECK (supported));
INSERT INTO fulfillment_rollout_downgrade
SELECT jsonb_array_length(r.plan->'Targets') = 1 AND r.generation = f.generation
FROM fulfillment_rollouts r JOIN fulfillments f ON f.id = r.fulfillment_id;
DROP TABLE fulfillment_rollout_downgrade;

ALTER TABLE fulfillment_rollouts ADD COLUMN delivery_id TEXT NOT NULL DEFAULT '',
    ADD COLUMN retry_at BIGINT, ADD COLUMN result_message TEXT NOT NULL DEFAULT '',
    ADD COLUMN complete BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE fulfillment_rollouts SET complete = coalesce((plan->'Observed'->>'Generation')::bigint = generation, FALSE);
UPDATE fulfillment_rollouts AS r SET
    delivery_id = d.id,
    result_message = d.result_message,
    retry_at = nullif((r.plan->'Deliveries'->d.target_id->>'RetryAtMicros')::bigint, 0)
FROM delivery_records d
WHERE r.fulfillment_id = d.fulfillment_id AND d.generation = r.generation
    AND d.target_id = r.plan->'Targets'->>0 AND (r.plan->'Deliveries') ? d.target_id;

ALTER TABLE fulfillment_rollouts DROP COLUMN plan;
DROP INDEX idx_delivery_records_id;
ALTER TABLE delivery_records DROP COLUMN result_message;
