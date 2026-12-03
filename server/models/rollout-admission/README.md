# Rollout admission and eventual observation

One stable Rollout reconciles a Fulfillment across template and placement changes. Development admits one target immediately. Production admits a canary first. Its follow-on requires an observation of that canary continuously healthy for two ticks in the executing generation. Each target has its own Delivery. [Quint model](admission.qnt) · [Aggregate design](../../../docs/design/architecture/rollout_aggregates.md) · [OCM placement references and rollout strategies](https://open-cluster-management.io/docs/concepts/work-distribution/manifestworkreplicaset/)

## What the model checks

- **Sampled evidence.** A turn first observes the desired inputs, admitted targets, health and wake revision. Commit applies only its execution decision and admissions. A canary regression can arrive between those two actions. The sampled healthy canary can justify the batch, the newer Delivery state survives, and another turn is due. Observing the regression closes the gate until the next healthy interval satisfies the soak. A duplicate success preserves the start of that interval.
- **Eventual observation.** For every committed revision, a live Rollout eventually processes that revision or a later one. A turn records only the revision it actually sampled. Multiple reports can coalesce. This property assumes fair service of owed turns, including eventual commit when restarts repeatedly interrupt a read. A reporting target can stay unhealthy or silent forever.
- **Generation and placement.** Under `complete_all`, completion identifies the template and membership actually sampled before switching. An older completion can race a placement expansion and leave the expansion due. Under `restart`, observing a newer template allows switching when already admitted targets have succeeded, the safe boundary for this example. A persisted admission that used the prior observation remains an obligation. The new generation needs its own gate evidence.
- **Rollout progress.** A continuously eligible follow-on eventually gets admitted under fair worker service even if development never reports. Convergence of the entire live Rollout additionally assumes advancing time and eventual success of pending deliveries. Retirement ends the Rollout's obligations. A retained Delivery can still receive a late report.

TLC explores both conflict policies. Two deliberately faulty variants distinguish safety from liveness. Accepting a soaked development target in place of the production canary violates admission safety. Clearing a wake newer than the turn's sample leaves a correctly justified decision but permits the Rollout to sleep with an unobserved change forever. The traces exercise both orders of the regression race, a restart between read and commit, coalesced reports, placement expansion, and retirement. [Scenarios and negative controls](admission_checks.qnt)

## Model boundary

There is one live incarnation, one stable Rollout and one worker slot. Restart discards the volatile read. Reports, desired edits, the processed revision, and owed work survive. A hint can prompt a redundant turn. Health transitions arrive in source order for a target and generation. Ticks represent time since the persisted transition, including downtime. Each target belongs to one placement. The environment admits one template edit, one placement expansion and one canary regression. The safety check enforces the upper bound used to quantify all wake revisions. Outstanding cleanup has an owner at retirement. Overlapping placements, withdrawal, effect execution, and failure budgets are outside this example.

The scheduler model covers competing workers, lease takeover and atomic updates to due state. The delivery model covers recovery after acknowledgement. The Go opt-in prototype preserves concurrent wakes and exercises the transaction schedules in hand-written tests. It pins static placement at the start of each execution. The canary and same-generation membership changes illustrate future strategies and placement invalidation. [Scheduler model](../scheduler/README.md) · [Delivery recovery](../fulfillment-delivery/README.md) · [Go contract](../../internal/domain/workrepotest/contract.go)

## Run the checks

From the repository root, run the deterministic scenarios and exhaustive TLC safety and temporal checks.

```sh
npx nx run server:test-rollout-admission-model
```

To have TLC find each counterexample independently, run these commands from this directory. Each exits with a property violation.

```sh
quint verify admission_checks.qnt --main=any_placement_opens_gate --backend=tlc --apalache-version=0.62.1 --server-endpoint=localhost:8824 --invariant=safety
quint verify admission_checks.qnt --main=lost_admission_wake --backend=tlc --apalache-version=0.62.1 --server-endpoint=localhost:8824 --temporal=catchUp
```
