# Durable work scheduler

This Quint model checks the Fleet transaction that makes a Rollout due and the worker transaction that advances or parks it. One small procedure exercises both. Create makes a key ready. Its first turn can park until a report, optionally with a deadline. A committed report or an elapsed deadline lets a worker finish. Two keys can run the procedure independently. [Scheduler proposal](../../../docs/design/architecture/durable_work.md)

## Read the model

| State             | Role in recovery                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Domain checkpoint | The phase, accepted report, and wait deadline. Together these determine whether the domain needs a turn.                                                            |
| Work item         | The wake sequence (called `revision` in the model), due time, claim token, and lease. A scan can discover due work even if every local hint was lost.               |
| Worker attempt    | The claim token, input revision, and decision inputs read by one worker. A pause retains this snapshot. A crash discards it and leaves the durable claim to expire. |

Each action is one visible transaction or one environment event. Create commits an unclaimed ready item. An ordinary claim is a subsequent transaction. An aborted transaction leaves the previous state visible. A report commits its domain input, increments the work revision, and makes the key due together. A worker that still owns the same execution can commit its sampled decision. If a newer wake has arrived, it leaves the key due even when recording a wait or completion. A worker that loses ownership discards its writes. A replacement's token survives a late return from the previous holder. [State and transitions](scheduler.qnt)

Lease expiry permits takeover. An expired holder whose token and executing generation still match can commit before a replacement claims the row. If the replacement commits first, the old holder loses. The model also lets a finished key be created again with revision 1 while an earlier worker still holds a snapshot. A fresh claim must distinguish those attempts even across deletion. [Executable scenarios](scheduler_test.qnt)

## Properties

- **Recoverability.** Every active domain obligation has a row. An unprocessed create, accepted report, or expired wait stays due. A parked timer retains its deadline unless another input makes the key due sooner. A finished checkpoint with an unseen report still has a due work row. A finished procedure has a report or an elapsed deadline.
- **Fencing.** Every committed worker decision used the token and executing generation current at commit. The sampled wake revision determines which notifications it can consume. The model records a violation even when a stale worker would coincidentally have made the same business decision as its replacement.
- **Progress.** Each key that needs a turn eventually leaves that condition. A committed report is eventually processed under fair service in the shared-key instances. A key with an accepted report or a finite wait eventually finishes. An indefinite wait can remain parked throughout while another key finishes. These properties assume advancing database time, fair selection among eligible keys, eventual release of stale attempts, and enough worker capacity for a repeatedly eligible turn to commit. They give no dispatch-latency bound.

The negative control needs only one worker. A worker claims a committed create, a report makes that same key due, and the original worker parks indefinitely. Omitting the wake comparison lets the report survive while no scan can find a turn to process it. [Checker instances and counterexample](scheduler_checks.qnt)

### A stalled dispatch and an unrelated key

The capacity check puts two keys on one pod with two worker slots. One key's transport call never returns. After its lease expires, a second worker can claim the same row and block in the same call. Both claims respect the database fences, and the unrelated key can remain due forever. A parked rollout and a worker blocked inside transport have different effects on available capacity. [Capacity model and starvation trace](dispatch_capacity.qnt)

Fleet's prototype lets each key occupy at most one local slot. A scan skips locally running keys while selecting its next row. TLC checks that the responsive key gets a turn and, once it has a report, finishes under fair selection and service of responsive calls. The stalled call can stay blocked throughout. Process loss clears the local slots and leaves the database leases to expire. One blocked call in a one-slot pool, or two distinct blocked keys in this pool, would exhaust capacity. Cross-pod claim fencing remains the responsibility of the scheduler. [Capacity properties and restart scenario](dispatch_capacity.qnt)

## Run the checks

Run the checks from the repository root with Quint and Java on the path.

```sh
npx nx run server:test-scheduler-model
```

The target runs the scenarios, reproduces the counterexample, and checks safety and temporal progress with TLC for two keys sharing one worker and for two keys sharing two workers. It also checks safety for one superseding key with two workers. The checks use Quint 0.33.1 and its Apalache 0.62.1 translator. To have TLC find the counterexample independently, run this in the model directory. It exits with a property violation.

```sh
quint verify scheduler_checks.qnt --main=lost_concurrent_wake --backend=tlc --apalache-version=0.62.1 --invariant=obligationsRecoverable --verbosity=3
```

The same Nx target checks dispatch isolation and runs the duplicate-claim trace. To reproduce the fair execution that starves the responsive key, run the following from this directory. The base safety invariant holds in the counterexample.

```sh
quint verify dispatch_capacity.qnt --step=duplicateStep --backend=tlc --apalache-version=0.62.1 --invariant=safety --temporal=duplicateProgress --verbosity=3
```

## Model boundary

A lease lasts one logical tick. A finite wait lasts two. Counts represent the distance to absolute database deadlines, so time can advance indefinitely and crashes never reset a timer. Fresh tokens have a finite representation that permits reuse only once the old token for that key has disappeared from the row and every live attempt. Each incarnation accepts one distinct report. Duplicate or invalid reports and lost hints have no visible effect. A separate safety check allows one generation change per incarnation. It verifies that supersession makes the new generation due, preserves a live claim until return or takeover, and ignores reports for the old generation.

The verified unit ends at a committed Fleet transaction. The model accepts one distinct report per execution, so a Boolean records whether the worker processed that input. Only a successful worker commit changes the rollout phase. An executing-generation switch is modeled as replacing the checkpoint and invalidates attempts on its predecessor. In the admission model a desired edit first wakes the Rollout, which can finish a decision using its earlier observation before switching. [Rollout admission](../rollout-admission/README.md)

The Go SQLite and PostgreSQL contract exercises comparable schedules. Go parks the scheduling row of a converged Rollout, which remains addressable for later wakes. The model discards a finished procedure's row after it processes its last wake. Automatic trace replay is a separate follow-up. The delivery model checks recovery after acknowledgement, and target-side effects have their own contract. [Go storage contract](../../internal/domain/workrepotest/contract.go) · [Delivery recovery](../fulfillment-delivery/README.md) · [Target delivery contract](../../../docs/design/architecture/target_delivery_contract.md)
