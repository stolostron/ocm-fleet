-- +goose Up
ALTER TABLE delivery_records ADD COLUMN result_message TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_delivery_records_id ON delivery_records (id);
UPDATE delivery_records AS d SET result_message = r.result_message
FROM fulfillment_rollouts r
WHERE r.fulfillment_id = d.fulfillment_id AND r.delivery_id = d.id AND r.generation = d.generation;

ALTER TABLE fulfillment_rollouts ADD COLUMN plan TEXT NOT NULL DEFAULT '{}';

-- The first prototype used one target and only bumped the generation on
-- replan. Its strategy versions are therefore the inputs to both the
-- executing and the last observed generation.
UPDATE fulfillment_rollouts AS r SET plan = json_object(
    'Executing', json_object(
        'Generation', r.generation, 'ManifestVersion', f.manifest_strategy_version,
        'PlacementVersion', f.placement_strategy_version, 'RolloutVersion', f.rollout_strategy_version
    ),
    'Observed', json(CASE WHEN f.observed_generation = 0 THEN '{}' ELSE json_object(
        'Generation', f.observed_generation, 'ManifestVersion', f.manifest_strategy_version,
        'PlacementVersion', f.placement_strategy_version, 'RolloutVersion', f.rollout_strategy_version
    ) END),
    'Intent', json_extract(ms.spec, '$.IntentRef'),
    'Targets', json_extract(ps.spec, '$.Targets'),
    'Policy', coalesce(json_extract(rs.spec, '$.VersionConflictPolicy'), 'restart'),
    'Deliveries', json(coalesce((
        SELECT json_object(d.target_id, json_object(
            'Generation', d.generation, 'RetryAtMicros', coalesce(r.retry_at, 0)
        ))
        FROM delivery_records d
        WHERE d.fulfillment_id = r.fulfillment_id AND d.id = r.delivery_id AND d.generation = r.generation
    ), '{}'))
)
FROM fulfillments f
JOIN manifest_strategies ms ON ms.fulfillment_id = f.id AND ms.version = f.manifest_strategy_version
JOIN placement_strategies ps ON ps.fulfillment_id = f.id AND ps.version = f.placement_strategy_version
JOIN rollout_strategies rs ON rs.fulfillment_id = f.id AND rs.version = f.rollout_strategy_version
WHERE r.fulfillment_id = f.id;

ALTER TABLE fulfillment_rollouts DROP COLUMN delivery_id;
ALTER TABLE fulfillment_rollouts DROP COLUMN retry_at;
ALTER TABLE fulfillment_rollouts DROP COLUMN result_message;
ALTER TABLE fulfillment_rollouts DROP COLUMN complete;

-- +goose Down
-- The old prototype cannot resume a multi-target or superseding execution.
CREATE TEMP TABLE fulfillment_rollout_downgrade (supported BOOLEAN NOT NULL CHECK (supported));
INSERT INTO fulfillment_rollout_downgrade
SELECT json_array_length(r.plan, '$.Targets') = 1 AND r.generation = f.generation
FROM fulfillment_rollouts r JOIN fulfillments f ON f.id = r.fulfillment_id;
DROP TABLE fulfillment_rollout_downgrade;

ALTER TABLE fulfillment_rollouts ADD COLUMN delivery_id TEXT NOT NULL DEFAULT '';
ALTER TABLE fulfillment_rollouts ADD COLUMN retry_at BIGINT;
ALTER TABLE fulfillment_rollouts ADD COLUMN result_message TEXT NOT NULL DEFAULT '';
ALTER TABLE fulfillment_rollouts ADD COLUMN complete BOOLEAN NOT NULL DEFAULT FALSE;

UPDATE fulfillment_rollouts SET complete = coalesce(json_extract(plan, '$.Observed.Generation') = generation, FALSE);
UPDATE fulfillment_rollouts AS r SET
    delivery_id = d.id,
    result_message = d.result_message,
    retry_at = (
        SELECT nullif(json_extract(slot.value, '$.RetryAtMicros'), 0)
        FROM json_each(r.plan, '$.Deliveries') slot WHERE slot.key = d.target_id
    )
FROM delivery_records d
WHERE r.fulfillment_id = d.fulfillment_id AND d.generation = r.generation
    AND d.target_id = json_extract(r.plan, '$.Targets[0]')
    AND EXISTS (SELECT 1 FROM json_each(r.plan, '$.Deliveries') slot WHERE slot.key = d.target_id);

ALTER TABLE fulfillment_rollouts DROP COLUMN plan;
DROP INDEX idx_delivery_records_id;
ALTER TABLE delivery_records DROP COLUMN result_message;
