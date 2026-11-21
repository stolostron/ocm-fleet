# Durable work scheduler

This Quint model checks the Fleet transaction that makes a fulfillment due and the worker transaction that advances or parks it. One small procedure exercises both. Create makes a key ready. Its first turn can park until a report, optionally with a deadline. A committed report or an elapsed deadline lets a worker finish. Two keys can run the procedure independently. [Scheduler proposal](../../../docs/design/architecture/durable_work.md)

## Read the model

| State             | Role in recovery                                                                                                                                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Domain checkpoint | The phase, accepted report, and wait deadline. Together these determine whether the domain needs a turn.                                                            |
| Work item         | The input revision, due time, claim token, and lease. A scan can discover due work even if every local hint was lost.                                               |
| Worker attempt    | The claim token, input revision, and decision inputs read by one worker. A pause retains this snapshot. A crash discards it and leaves the durable claim to expire. |

Each action is one visible transaction or one environment event. Both ordinary create and create with a reserved local claim are modeled. An aborted transaction leaves the previous state visible. A report commits its domain input, increments the work revision, and makes the key due together. A worker that loses the revision check can release its own token. A replacement's token survives a late return from the previous holder. [State and transitions](scheduler.qnt)

Lease expiry permits takeover. An expired holder whose token and revision still match can commit before a replacement claims the row. If the replacement commits first, the old holder loses. The model also lets a finished key be created again with revision 1 while an earlier worker still holds a snapshot. A fresh claim must distinguish those attempts even across deletion. [Executable scenarios](scheduler_test.qnt)

## Properties

- **Recoverability.** Every active domain obligation has a row. An unprocessed create, accepted report, or expired wait stays due. A parked timer keeps the same deadline as the domain checkpoint. A finished procedure has a report or an elapsed deadline.
- **Fencing.** Every committed worker decision used the token and revision that were current at commit. The model records a violation even when a stale worker would coincidentally have made the same business decision as its replacement.
- **Progress.** Each key that needs a turn eventually leaves that condition. A key with an accepted report or a finite wait eventually finishes. An indefinite wait can remain parked throughout while another key finishes. These properties assume advancing database time, fair selection among eligible keys, eventual release of stale attempts, and enough worker capacity for a repeatedly eligible turn to commit. They give no dispatch-latency bound.

TLC explored 159,035 distinct states with two keys and two workers, and 19,551 with one superseding key and two workers. Recoverability and fencing held in both checks. Progress under fair service held in the two-key check. The negative control needs only one worker. A create commits an eager claim, a report makes that same key due, and the original worker parks indefinitely using its unchanged token. Removing the revision check leaves the report committed while a scan can no longer find the work. [Checker instances and counterexample](scheduler_checks.qnt)

### A stalled dispatch and an unrelated key

The capacity check puts two keys on one pod with two worker slots. One key's transport call never returns. After its lease expires, a second worker can claim the same row and block in the same call. Both claims respect the database fences, and the unrelated key can remain due forever. A parked rollout and a worker blocked inside transport have different effects on available capacity. [Capacity model and starvation trace](dispatch_capacity.qnt)

One candidate policy lets each key occupy at most one local slot. A scan skips locally running keys while selecting its next row. TLC checks that the responsive key gets a turn and, once it has a report, finishes under fair selection and service of responsive calls. The stalled call can stay blocked throughout. Process loss clears the local reservations and leaves the database leases to expire. One blocked call in a one-slot pool, or two distinct blocked keys in this pool, would exhaust capacity. Cross-pod claim fencing remains the responsibility of the scheduler. [Capacity properties and restart scenario](dispatch_capacity.qnt)

## Run the checks

Run the checks from the repository root with Quint and Java on the path.

```sh
npx nx run server:test-scheduler-model
```

The target runs the scenarios, reproduces the counterexample, and checks safety and temporal progress with TLC for two keys sharing one worker and for two keys sharing two workers. It also checks safety for one superseding key with two workers. The checks use Quint 0.33.1 and its Apalache 0.62.1 translator. To have TLC find the counterexample independently, run this in the model directory. It exits with a property violation.

```sh
quint verify scheduler_checks.qnt --main=missing_revision_fence --backend=tlc --apalache-version=0.62.1 --invariant=obligationsRecoverable --verbosity=3
```

The same Nx target checks dispatch isolation and runs the duplicate-claim trace. To reproduce the fair execution that starves the responsive key, run the following from this directory. The base safety invariant holds in the counterexample.

```sh
quint verify dispatch_capacity.qnt --step=duplicateStep --backend=tlc --apalache-version=0.62.1 --invariant=safety --temporal=duplicateProgress --verbosity=3
```

## Model boundary

A lease lasts one logical tick. A finite wait lasts two. Counts represent the distance to absolute database deadlines, so time can advance indefinitely and crashes never reset a timer. Fresh tokens have a finite representation that permits reuse only once the old token for that key has disappeared from the row and every live attempt. Each incarnation accepts one distinct report. Duplicate or invalid reports and lost hints have no visible effect. A separate safety check allows one generation change per incarnation. It verifies that supersession makes the new generation due, preserves a live claim until return or takeover, and ignores reports for the old generation.

The verified unit ends at a committed Fleet transaction. It assumes atomic database writes and admits an already validated report as input. SQL isolation and claim predicates need repository contract tests. The fulfillment delivery model checks who resumes a delivery after acknowledgement, parking, and process loss. Target-side effects and rollout strategy decisions have their own contracts. The scheduler model stands on its own and imports nothing from the delivery POC. [Fulfillment delivery recovery](../fulfillment-delivery/README.md) · [Target delivery contract](../../../docs/design/architecture/target_delivery_contract.md) · [Delivery POC](../../../poc/fulfillment-delivery/README.md)
