#!/usr/bin/env bash
# Run inside a fresh PostgreSQL container. The durable-work design gives the
# Podman invocation. Each argument is an offered rate, in scheduler turns/s.
set -euo pipefail
export PGHOST=/tmp PGDATABASE=postgres
if (( $# == 0 )); then
  set -- 100 1000 3000 3000 1000 100
fi

initdb -D "$PGDATA" -A trust --locale=C >/tmp/init.log
pg_ctl -D "$PGDATA" -l /tmp/pg.log -o "-k /tmp -c listen_addresses='' -c shared_buffers=128MB" -w start
trap 'pg_ctl -D "$PGDATA" -m fast -w stop >/dev/null' EXIT

# Use the Fleet table, generated eligibility column, and partial index. The
# parent stub satisfies its foreign key. Only the first 10,000 keys are due.
psql -Xq -v ON_ERROR_STOP=1 -c 'CREATE TABLE fulfillments (id text PRIMARY KEY)'
sed '/^-- +goose Down/,$d' /probe/migration.sql | psql -Xq -v ON_ERROR_STOP=1
psql -Xq -v ON_ERROR_STOP=1 <<'SQL'
INSERT INTO fulfillments SELECT i::text FROM generate_series(1, 210000) AS i;
INSERT INTO fulfillment_work (fulfillment_id, generation, revision, due_at)
SELECT i::text, 1, 1, CASE WHEN i <= 10000 THEN 0 WHEN i <= 110000 THEN 4102444800000000 END
FROM generate_series(1, 210000) AS i;
VACUUM ANALYZE fulfillment_work;
CHECKPOINT;
SQL
psql -XAtc "SELECT version(), current_setting('fsync'), current_setting('synchronous_commit'),
                  current_setting('full_page_writes'), current_setting('autovacuum')"

# Each update commits separately. Returning one row through \gset makes a
# missing claim or a rejected finish fail the sample. Requeue at the back so
# the ready population is stable without a synthetic producer.
cat >/tmp/turn.sql <<'SQL'
WITH timing AS (
  SELECT floor(extract(epoch FROM statement_timestamp()) * 1000000)::bigint AS now
), candidate AS (
  SELECT fulfillment_id FROM fulfillment_work WHERE eligible_at <= (SELECT now FROM timing)
  ORDER BY eligible_at, fulfillment_id LIMIT 1 FOR UPDATE SKIP LOCKED
)
UPDATE fulfillment_work SET token = gen_random_uuid()::text, lease_until = (SELECT now FROM timing) + 5000000
WHERE fulfillment_id = (SELECT fulfillment_id FROM candidate)
RETURNING fulfillment_id, token, generation, revision \gset
UPDATE fulfillment_work SET token = NULL, lease_until = NULL, due_at = floor(extract(epoch FROM statement_timestamp()) * 1000000)::bigint
WHERE fulfillment_id = :fulfillment_id AND generation = :generation AND revision = :revision AND token = :token
RETURNING fulfillment_id \gset
SQL

bench=(pgbench -n -M prepared -c 16 -j 4 --exit-on-abort -f /tmp/turn.sql)
"${bench[@]}" -t 10 >/tmp/warmup.log
sample=0
for rate in "$@"; do
  sample=$((sample + 1))
  start_lsn=$(psql -XAtc 'SELECT pg_current_wal_insert_lsn()')
  "${bench[@]}" -T 12 -R "$rate" -l --log-prefix="/tmp/turn-$sample" >"/tmp/result-$sample"
  wal_bytes=$(psql -XAtc "SELECT pg_wal_lsn_diff(pg_current_wal_insert_lsn(), '$start_lsn')")

  # pgbench logs one row per completed script. Column 3 includes schedule lag
  # when rate-limited, so a saturated run exposes its arrival-to-finish tail.
  printf 'offered=%s ' "$rate"
  awk '{print $3}' /tmp/turn-"$sample".* | sort -n | awk -v wal="$wal_bytes" '
    {latency[NR] = $1}
    END {printf "n=%d p99_us=%d wal_bytes_per_turn=%.0f ", NR, latency[int((NR*99+99)/100)], wal/NR}
  '
  awk '/^number of failed transactions:|^tps =/ {printf "%s ", $0} END {print ""}' "/tmp/result-$sample"
done

psql -Xc "SELECT count(*) FILTER (WHERE token IS NOT NULL) AS held,
                 count(*) FILTER (WHERE due_at < 4102444800000000) AS ready,
                 count(*) AS total FROM fulfillment_work"
psql -Xc "SELECT n_tup_upd, n_tup_hot_upd, n_dead_tup, autovacuum_count
          FROM pg_stat_user_tables WHERE relname = 'fulfillment_work'"
