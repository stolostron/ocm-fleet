# Fulfillment rollout admission

One Fulfillment coordinates two placement references. Development admits one target immediately. Production starts with a canary and admits its follow-on target after the canary for the executing generation has been continuously healthy for two ticks. Each target has a separate Delivery record. A report changes that record and can wake the Fulfillment. Only a committed Fulfillment turn admits a delivery, switches executions, or records completion. [Quint model](admission.qnt) · [OCM placement references and rollout strategies](https://open-cluster-management.io/docs/concepts/work-distribution/manifestworkreplicaset/)

## What the model checks

- **Gate evidence.** Admission uses the canary's identity, generation, and condition transition time. A duplicate success preserves its original time. Loss of health restarts the soak. The safety check samples the canary when the follow-on is admitted, since its health can change again after that decision.
- **Generation changes.** The desired template can advance once, from generation 1 to 2. With `complete_all`, the Fulfillment can still consume generation-1 reports and must record completion before switching. With `restart`, it can switch between batches once the already admitted targets have reported success. This is the safe boundary chosen for this example. The new generation needs its own canary evidence.
- **Placement changes.** Production can select the follow-on at creation or add it later, including after convergence with the same template. Completion identifies both the template and the placement membership the Fulfillment processed. The new target's success wakes the parent to record completion for the expanded placement. Once the parent is retired, an outstanding Delivery can still receive a report. Its report cannot recreate the parent.
- **Progress.** A continuously eligible production follow-on eventually gets admitted under fair service of owed turns, even if development never reports. Eventual convergence of the whole live Fulfillment also assumes advancing time and eventual success of each pending delivery. The environment permits one template edit, one placement expansion, and one loss of canary health. Retirement may end the parent's obligations.

TLC checked safety and temporal progress across 2,661 distinct states for `complete_all` and 3,535 for `restart`. The negative control accepts a soaked success from any target of the executing generation. TLC finds a six-state counterexample in which development succeeds, two ticks elapse, and the Fulfillment admits the production follow-on while the canary is still pending. The deterministic scenarios exercise this counterexample, interrupted soaks, duplicate reports across restart, both generation policies, and expansion after convergence. [Scenarios and checker instances](admission_checks.qnt)

## Model boundary

An owed wake represents a direct durable wake or an obligation already durably handed to a journal subscriber. Several reports can coalesce before a turn. A turn reads authoritative inputs and commits its decision atomically. An implementation that prepares decisions outside the transaction must revalidate the relevant inputs at commit, including when journal wake delivery lags. This is an assumption of the admission model. The scheduler model checks claim and revision fencing. The delivery recovery model checks who resumes an admitted delivery. [Scheduler](../scheduler/README.md) · [Delivery recovery](../fulfillment-delivery/README.md) · [Journal handoff](../../../docs/design/architecture/change_journal.md#transactional-handoff-to-work-items)

Each target occurs once per generation, in one placement. Its Delivery record identifies the most recent admission. Within a delivery generation the model consumes health transitions in source order. The elapsed ticks stand for time since the persisted transition, including time across a process restart. Restart is a stuttering step at this boundary. The separate scheduler and delivery models cover volatile worker and addon state. Retirement assumes any outstanding cleanup has a durable owner. Overlapping placements, withdrawal, effect execution, and failure-budget policies are outside this bounded example.

## Run the checks

Run the deterministic scenarios and exhaustive TLC safety and progress checks from the repository root.

```sh
npx nx run server:test-rollout-admission-model
```

To have TLC independently find the premature admission, run this in the model directory. The expected result is a safety violation.

```sh
quint verify admission_checks.qnt --main=any_placement_opens_gate --backend=tlc --apalache-version=0.62.1 --server-endpoint=localhost:8824 --invariant=safety
```
