# Durable work items and fulfillment

**Working proposal.** A successful managed-resource create should mean that the resource, its derived fulfillment, and the obligation to advance it committed together. The caller can use the returned resource immediately. The request pod can begin execution as soon as the commit succeeds, and another pod can recover the work if that pod disappears. Target acceptance and rollout completion remain separately observable outcomes.

A **work item** identifies a Rollout to run, its due time, and any current claim. Fulfillment owns desired inputs. One stable Rollout per Fulfillment owns execution across generations. Fleet's resource manager owns the scheduler and its recovery scans. The minimum deployment remains one process and one SQLite volume. The aggregate design specifies the target Go interfaces and transaction boundaries. [Resource, Fulfillment, Rollout, and Delivery](rollout_aggregates.md) · [Single-pod design invariant](core_model.md#design-invariant-single-pod-viability)

The first implementation schedules known work keys in the transaction that makes them ready. It can ship independently of the proposed journal. A later subscriber can use the same scheduling operation when replay reveals other keys to revisit. [Transactional handoff from the change journal](change_journal.md#transactional-handoff-to-work-items)

## One managed-resource create

On the replay-based path, `ExtensionResourceService.Create` reads the management type and optional signer enrollment in a preflight transaction. It starts a create workflow and awaits its result. One activity commits the resource, first intent, fulfillment, and strategies. A second activity starts orchestration. The request returns after that handoff. Delivery proceeds asynchronously. Resume and delete also have a convergence loop that can sleep for 500 ms when orchestration is already running. [Create service](../../../server/internal/application/extension_resource_service.go) · [Create workflow](../../../server/internal/domain/create_managed_resource.go) · [Mutation convergence loop](../../../server/internal/domain/mutation_workflow.go)

| Boundary                       | Proposed behavior                                                                                                                                                                                                                                                                                                        |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Before opening the transaction | Authenticate the request, parse and validate the command, and prepare any expensive inputs independent of mutable state.                                                                                                                                                                                                 |
| One Fleet write transaction    | Read the applicable type and signer enrollment, check authorization and relevant versions, record the intent, derive the strategies, and create the fulfillment and owning resource. Create its stable Rollout and make its first turn due. Build the response view from these writes.                                   |
| Commit                         | On success, offer a ready hint to a bounded local executor and return the view. Neither action waits for a claim, publisher, target, or worker round trip. On rollback none of the rows exist. An ambiguous commit or lost response is resolved by resource/command identity under the create API's duplicate semantics. |
| After commit                   | Local execution and database-discovered execution follow the same claim and fencing rules. Request cancellation cannot cancel durable work. Startup and periodic due scans recover a lost hint, including a crash before the response.                                                                                   |

The create transaction commits unclaimed ready work. A worker claims it in a subsequent transaction. If the request pod disappears immediately after commit, the replacement's first scan can claim that work. An ordinary worker claim permits takeover at its lease deadline.

### Aggregate and repository responsibilities

Keep the managed-resource create atomic across its Resource, Fulfillment, and Rollout. A replan writes desired inputs and commits only if it wakes a live Rollout by key. A worker claims a detached Rollout and commits the claim before gathering inputs. It advances the aggregate through its domain methods, then saves it in a fresh transaction using the original claim. [Claim and advance in Go](rollout_aggregates.md#claim-and-advance) · [Store and Tx](../../../server/internal/domain/store.go)

The Rollout keeps the identities of admitted deliveries and its executing inputs. It also records the template and placement inputs covered by its last completion. Under `complete_all`, a newer desired generation can coexist with an older executing generation. Finishing that generation publishes its coverage before a later turn switches executions. A placement expansion can revisit a previously converged template and retain evidence for unchanged successful members. [Rollout admission model](../../../server/models/rollout-admission/README.md)

Delivery owns its own lifecycle and result message. A valid report writes the outcome and wakes the live owning Rollout in one transaction. A report can still update a retained Delivery after retirement. Its conditional wake cannot recreate the retired Rollout. [Delivery lifecycle](../../../server/internal/domain/delivery.go) · [Aggregate consistency boundaries](https://www.dddcommunity.org/wp-content/uploads/files/pdf_articles/Vernon_2011_1.pdf)

The scheduler owns narrow rows for due time, wake sequence, and lease. The Rollout repository guards the saved version and claim token and preserves a newer wake when committing a turn. [Wake and save ordering](rollout_aggregates.md#a-wake-concurrent-with-a-save) · [Prototype scheduling SQL](../../../server/internal/infrastructure/worksql/repository.go)

If work acquires an independent business lifecycle, such as an approval that a person can grant or withdraw, model that concept as its own aggregate. Its decision and a durable wake or journal fact can commit together, and the rollout can consume the outcome in its own transaction. The create response promises that the resource and its derived Fulfillment exist and the Rollout can advance. Their first writes commit together.

## How fulfillment resumes

**Starting decision.** Use durable work items and the Rollout aggregate's state machine. A worker prepares one turn from the executing state and relevant delivery outcomes. The business rules order the rollout steps. Ordered activity replay and a generic workflow API are deferred alternatives. The existing go-workflows implementation provides a baseline for comparison. [Workflow contracts](../../../server/internal/domain/workflow.go) · [Orchestration body](../../../server/internal/domain/orchestration.go)

A **committed transition** is the recovery boundary. In one transaction, persist the information the next turn needs and the work or wait that will trigger it. Pure computations can share a turn. A batch may stay in the same named state across several commits as individual targets report. Give a decision a checkpoint when a crash would otherwise lose an obligation, the identity needed to retry an effect safely, or an input needed to continue.

| Programming model              | Recovery and cost                                                                                                                                                                                                                                                                                                                                                               | Where to try it                                                                                                                   |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Replay a resumable Go function | Store ordered activity identities, inputs/results or immutable references, consumed signals, timer outcomes, and workflow version per execution. Replay must reproduce the same sequence, including iteration order. Long-lived executions need explicit rollover with carried state and pending signals. Retain each live execution's history independently of journal expiry. | A short saga with branching and useful intermediate return values. Existing `Record` and typed activities provide the comparison. |
| Resume from explicit state     | Store a versioned phase and the data needed for the next decision. Each activation loads that checkpoint and commits one transition. Upgrades must still understand or migrate active checkpoint versions. Cost grows with outstanding work and retained plan data, independent of the number of past retries.                                                                  | Starting model for fulfillment. The plan, deliveries, acknowledgments, generation policy, and gates already have domain meaning.  |

An ordinary Go helper can span several activations by making its progress explicit. For example, `AdvanceGate` can record an analysis ID and deadline in the rollout checkpoint and return. On the next wake, the caller invokes the helper again with those fields and the recorded outcome. The helper's stack and locals from the earlier call are gone. A delivery worker retrying an external call uses the same durable effect ID. Persist any nondeterministic result the next decision needs.

A delivery that needs independent scheduling can have its own work key. Commit its creation with the parent rollout's wait, then commit its result with the parent's wakeup. The rollout checks the delivery ID, step, and generation before using the result. This composes work items using the existing delivery contract.

The plan and its checkpoint record the generation being reconciled, strategy versions, ordered steps with stable IDs, current step, and outstanding delivery or gate references. The scheduler only needs to know which key is ready or waiting. Clients observe progress through the fulfillment and its deliveries.

1. **Plan.** Claim the Rollout, read its Fulfillment's desired inputs, and derive a plan. Save the plan and first eligible step together. Apply the strategy's generation-conflict policy at its defined step boundary. Retain the identity of previously dispatched work and the target set needed for removal when a newer plan supersedes it.
2. **Dispatch.** Record the full desired delivery or an immutable reference, generation, operation, target, and stable effect ID before the external call. Local database writes can commit with the transition that requested them. For remote effects, a crash after the call can repeat it. Retry the same effect ID and content. Conditional writes using the claim token fence Fleet's checkpoints. The target still needs durable acceptance, deduplication, and strict serialization or a fence at every target effect. [Target delivery contract](target_delivery_contract.md#guarantees) · [Fulfillment delivery model and counterexamples](../../../poc/fulfillment-delivery/README.md)
3. **Await and retry.** Persist an absolute deadline once per wait and release the claim. An indexed due scan finds expired deadlines after downtime. A process timer can shorten that scan delay. On activation, recheck the persisted wait identity, time, and delivery state. An early or duplicate wake cannot finish a sleep. Retry a dispatch until durable acceptance, then wait for terminal completion. Record signal data that cannot be reconstructed, including terminal outputs needed by later steps. Commit report, outputs or immutable reference, and work notification together. This closes today's gap between committing a delivery state and sending its fulfillment signal. [Delivery report service](../../../server/internal/application/delivery_report_service.go)
4. **Advance or finish.** Once the step's required deliveries and gates are satisfied, commit its result and the next ready or waiting state together. For a timed signal wait, consume a buffered matching signal or record the timeout as a single conditional transition on the wait ID. Give a signal an identity and generation or step correlation. Persist its payload and deduplicate it even if it arrives before the wait is armed. Once the wait resolves, a duplicate or late signal for that wait cannot release the next gate. A missing credential parks the run in `PausedAuth` until an authorized resume. A delete retains cleanup obligations until the required removals have been accepted and completed. Advance observed generation only for the generation actually processed. [Rollout and preemption](orchestration.md#rollout-strategies) · [Authentication](../authentication.md)

Delivery attempts for different targets may run independently within the limits of the rollout step. An offline target can hold its own retry and the gate that explicitly depends on it. It consumes neither a worker slot while asleep nor a claim on unrelated fulfillments. Treat a required compensation or removal as its own durable, idempotent step so it survives a crash just like a forward step.

A retryable acknowledgement failure ends an attempt while the rollout still owes the delivery. Fleet needs enough committed information to schedule the next attempt after a restart. Once the addon has accepted and Fleet has parked, the addon owns completion. In the single-pod deployment it can recover by listing accepted, active deliveries at startup and resuming from their stored inputs. The delivery model checks both sides of this handoff. [Fulfillment delivery recovery](../../../server/models/fulfillment-delivery/README.md)

A stalled transport call can keep its local slot after its database lease expires. If each expiry starts another local call for the same key, one target can consume an entire pool. The prototype skips keys already executing on the pod when selecting the next claim. With two slots this lets a responsive key finish while one key stays blocked. Distinct stuck keys can still exhaust the pool. [Dispatch capacity check](../../../server/models/scheduler/README.md#a-stalled-dispatch-and-an-unrelated-key)

### Adaptive addon strategies

Choosing a checkpoint format and choosing how much of a rollout to plan up front are independent decisions. Today's Go interface returns an ordered plan. The orchestration design already anticipates calling the strategy at before- and after-tasks. That contract suffices when the future batches are known and the addon decides **when** each can proceed. If an observation changes **which** batch to run, or a region can proceed while another is waiting, the strategy also needs a chance to choose subsequent work. [Current rollout interface](../../../server/internal/domain/strategy.go) · [Addon rollout contract](addon_integration.md#rollout-strategies)

One candidate is to let an addon answer the same question at the start and on subsequent wakes. Given its versioned checkpoint and the durable outcomes relevant to this decision, what work should Fleet admit, what should wake the strategy next, and what should it remember? A fixed plan can use the existing executor. A strategy with a rolling concurrency window can compute just the next admissions. A remote callback runs outside the database transaction. Fleet validates its requested actions against the execution's placement, generation and applicable authority, then commits the accepted checkpoint, work, and waits together under the Rollout version and claim. A retry of a decision cannot admit the same effect twice. External operations initiated by the addon need a stable operation ID as well.

For example, admit one canary in each of three regions. As soon as two report success, start an external analysis and wait for its correlated result or a deadline. If analysis passes, keep at most two deliveries outstanding per region, counting any unfinished canary, and refill each slot as a delivery completes. The rollout checkpoint can reference the admitted deliveries and retain the analysis ID, deadline, and gate outcome. Persist incoming results so even one that arrives before the waiting worker runs is observable. Give the race an explicit rule, for example that an analysis result recorded before the deadline wins even if Fleet resumes later. Commit the outcome once under the decision revision. Reaching two successes releases the gate. The third canary remains tracked until its own completion or an explicit cancellation outcome.

One serialized **admission decision** per rollout can drive many in-flight deliveries and checks. A strategy counts admitted, unfinished operations when enforcing its disruption limit, including operations whose workers are asleep. Fleet independently limits how many runnable attempts use CPU or database connections. A new fulfillment generation introduces a separate policy choice, such as finishing the active rollout or superseding it at a safe boundary. Either policy must account for effects already issued under the old generation.

One Rollout can own progress for several placement references. A delivery report supplies evidence about its target and generation. The Rollout decides which placement gate that evidence satisfies. A change to placement membership can require another turn even after the current template has converged. Completion must identify both the template and the placement inputs covered by that decision. An internal revision covering both is sufficient. The admission model exercises immediate development delivery alongside a timed production canary, a placement expansion, and both generation-conflict policies. [Fulfillment rollout admission](../../../server/models/rollout-admission/README.md)

The addon author could express this procedure as a resumable function or as explicit transitions. At every suspension point a function has a continuation consisting of its execution position, live data and outstanding waits. A state machine with sufficient data can represent that continuation. A function can also implement a machine by looping over transitions. They can produce the same observable commands for the same inputs when both can express the required effects and concurrency. An explicit checkpoint can merge different histories that have the same future behavior. Some procedures genuinely need an ever-growing set of earlier results. A replay-based addon SDK would need its own retained execution history or a way to persist continuations. [Rust async function lowering](https://rust-lang.github.io/async-book/01_getting_started/03_state_of_async_rust.html) · [Durable Task replay](https://learn.microsoft.com/en-us/azure/durable-task/common/durable-task-orchestrations)

Use the three-region example to compare authoring styles before settling the addon API. Model the third canary finishing late, an analysis result racing its deadline, and a generation change with deliveries in flight. Check that the concurrency limit holds across recovery and that an old result cannot open a new generation's gate.

### A claimed turn in Go

`tx.Rollouts().Claim` returns a detached `*Rollout` and its `RolloutClaim`. The worker commits the claim, reads the desired generation and relevant Delivery outcomes, and calls `Advance` on the Rollout. A turn can admit deliveries, wait, switch to new inputs, or record completion. Its dispatch uses a previously admitted Delivery. The read transaction closes before the call to the target. [Worker](../../../server/internal/application/durable_rollout.go) · [Turn decision](../../../server/internal/domain/rollout_turn.go)

The worker opens a write transaction and saves the result with `tx.Rollouts().Update(ctx, rollout, claim)`. The repository checks the Rollout identity, base version, and token. The transaction commits the decision, any admissions, and the next schedule. A stale version or token rejects the turn. An explicit release only clears its own token. [Turn persistence](../../../server/internal/infrastructure/rolloutsql/repository.go)

### A wakeup while a worker is parking

A report commits Delivery's outcome with a wake for the live owning Rollout. The wake advances the sequence and makes work due without changing the Rollout version or current token. A worker that observed acceptance can still save its decision to wait after a terminal report commits. The save consumes the token and preserves the newer wake, and the next turn sees the terminal result. The same rule applies to a desired edit while a decision is in flight. [Report service](../../../server/internal/application/delivery_report_service.go) · [Wake and save ordering](rollout_aggregates.md#a-wake-concurrent-with-a-save)

Claim a due item only if it is unowned or its prior claim has expired. PostgreSQL workers can skip locked candidates. SQLite can select and claim a bounded batch in one short write transaction. Commit the claim before calling a strategy or target. Expiry enables a replacement to recover the item. Both adapters compare deadlines and leases using database time.

**Historical SQLite check.** Two connections to a file database reproduced the following interleaving (SQLite 3.54.1). The worker read generation 7, revision 10, claim 41. The reporter committed a same-generation result, advancing the revision to 11 and making work due at time 0. The worker then tried to park until time 86400. This is the guarded update, with the worker's originally observed values shown inline.

```sql
UPDATE work SET claim = NULL, due_at = 86400
WHERE id = 'F' AND generation = 7 AND claim = 41 AND revision = 10;
```

On zero rows affected, the worker released its claim with a second update guarded by the original token, leaving the due time intact. The rows below were read after closing and reopening the database.

| Conditional park                                           | Rows parked | Surviving claim | Due time |
| ---------------------------------------------------------- | ----------: | --------------: | -------: |
| Check generation and claim                                 |           1 |            none |    86400 |
| Also check revision 10, then release own claim on conflict |           0 |            none |        0 |
| Same check after a replacement acquired claim 42           |           0 |              42 |        0 |

The first schedule delays a committed result by a day. With an indefinite wait it could strand the fulfillment. The other two schedules preserve the report and the replacement's ownership. The current contract checks that the original holder can save its earlier decision and preserve the newer wake. [Repository contract](../../../server/internal/domain/workrepotest/contract.go)

### Could epochs distribute fulfillment work?

An epoch defines a complete set of committed changes. A subscriber's cursor records how far it has applied or durably handed off those changes. A work claim lets one executor commit the next decision for a key. Today a worker claims one due key in a short transaction, releases the database lock before dispatch, then updates the next due time with a conditional write. Competing scans can skip locked candidates at the head of the index because a later scan will revisit due rows. A replay reader that advanced a cursor past a skipped change could lose it permanently. Moving an indexed eligibility time creates heap and index cleanup work on PostgreSQL. These costs depend on claim concurrency, the rate of actual turns and the rate of writes to hot keys. [Claim and finish SQL](../../../server/internal/infrastructure/worksql/repository.go) · [PostgreSQL locking clauses](https://www.postgresql.org/docs/18/sql-select.html#SQL-FOR-UPDATE-SHARE) · [PostgreSQL heap-only updates](https://www.postgresql.org/docs/18/storage-hot.html)

Two changes can be evaluated independently:

- **Batch the wakeups.** When inventory facts already enter the journal for history or authorization, a scheduler subscriber can collect distinct affected keys in a batch. Commit their wakes and any required inputs together with its applied cursor. A thousand changes affecting ten keys can then require ten scheduler wakes, while readers of exact history still receive all thousand changes. Each rollout can finish in its own time. A three-week sleep keeps its deadline and input references in the checkpoint and can outlive the journal segment. Direct enqueue still gives a known fulfillment a one-transaction start and immediate post-commit execution. [Journal handoff and retention](change_journal.md#transactional-handoff-to-work-items)
- **Amortize ownership.** Assign keys to a fixed set of shards and lease each shard to a dispatcher. The owner can read due keys for its shards without competing for each row, run independent keys concurrently, and conditionally commit each result against the current shard ownership term, fulfillment generation and input revision. Takeover must invalidate the old owner's commits. A timer index or an equivalent recoverable schedule must still make deadlines discoverable after a restart. A blocked target must leave the dispatcher free to serve other keys in the shard. Shard skew, takeover delay, and routing eager execution to the owner are costs of this approach. A shard owner can read a due index directly or receive wakeups from the journal.

Use the same append, capture, fetch, cursor and post-commit hint machinery for consumers of the same changes. Keep claim renewals and timer retries out of the authorization replay path. Give physically separate streams independent retention floors where their replay promises differ. A scheduler cursor can advance as soon as every outstanding obligation in its batch has an independent durable home. Advancing past work held only in memory loses it on a crash. Holding the cursor until all target effects finish lets one offline target pin an entire batch. A future journal subscriber must durably preserve wakes for changes a worker has yet to observe. A worker still checks its Rollout version and claim when committing. [Epoch capture and independent subscriptions](change_journal.md#fan-out-and-authorization-freshness)

An all-append scheduler could record wake, reschedule and completion events, use a shard owner to maintain a due-time index in memory, and rebuild that index from a durable snapshot plus the retained suffix. Its snapshot must include unresolved timers, input versions and pending work before old segments can be dropped. That exchanges per-turn index maintenance for extra records, snapshot writes, replay on takeover and a more involved recovery model. The first comparison should establish how much ownership and coalescing save while the due index still lives in the database.

## Retention and administration

A work item stays until it completes, is safely superseded, or transfers its remaining obligations. After completion, the scheduling row can leave the ready index immediately. Retain a result, deduplication identity, cleanup state or evidence for as long as a caller, retry or outstanding effect can still need it. A sleeping item's deadline makes it eligible for a timer wake. A relevant report may wake it sooner. Either way, its outstanding obligations still determine when it can be deleted.

A check on file-backed SQLite 3.54.1 used a partial index on `(due_at, id)` for unclaimed rows with a due time. Five warm queries for the first two due items each used 24 SQLite VM instructions, both with just those two items and after adding 100,000 future timers and 100,000 retained rows with no due time. This checks the lookup plan. Page I/O, write amplification, lease recovery and contention under load still need measurement.

### Deleting completed work

A converged Rollout parks its scheduling row outside the eligible index. A live Rollout keeps that row so future wakes can update it by key. Retirement removes the row after cleanup has its own durable owner. Retain the engine marker and any Delivery evidence needed for late reports for their own lifetimes.

For terminal records that need retention, start with a Fleet-owned sweeper. Index eligible terminal candidates by `(gc_after, id)`, select a bounded batch of IDs in that order, and recheck eligibility when deleting. A single timestamp can cover many thousands of completions, so bound the actual rows selected. Recheck outstanding delivery, deduplication and evidence obligations under the same concurrency rules used to create them. Budget child deletions separately when a single run can own a large fan-out. SQLite can use the same eligibility rules with short write transactions.

DBOS found that cascading from expired workflows into step outputs scattered across many heap pages was expensive. They removed those foreign keys and swept each table in creation order, using a `NOT EXISTS` check against workflow status to protect steps owned by surviving workflows. Fleet's compact rollout checkpoint avoids producing a step row for every retry, but a wide rollout can still leave many delivery records. Keep foreign keys for shared plans and evidence. If owned deliveries dominate cleanup I/O, compare a cascade with a child-first, table-local sweep of retired runs. A retired run must reject new children before that sweep starts. [DBOS deletion study](https://www.dbos.dev/blog/scaling-deletions-in-postgres)

Measure repeated passes under sustained PostgreSQL churn. DBOS observed an indexed oldest-row lookup take up to 20 minutes when dead entries accumulated at the front of the index. Their targeted table vacuums before and after each retention pass, together with the cascade change, improved deletion performance by about an order of magnitude. For Fleet, compare per-table autovacuum tuning with explicit plain `VACUUM` around a pass if the same symptom appears. Record heap buffers visited per row removed, dead tuples, cleanup backlog, and p99 first-dispatch latency while sweeping. A cleanup policy must keep pace with completions while leaving capacity for live work. [DBOS measurements](https://www.dbos.dev/blog/scaling-deletions-in-postgres) · [PostgreSQL routine vacuuming](https://www.postgresql.org/docs/18/routine-vacuuming.html)

### Operating the scheduler

Fleet exposes the oldest due item, attempt count, claim owner and expiry, next timer and cleanup backlog. A persistent error parks its key. Operators can inspect and retry it through scoped, audited operations that reuse the existing effect identities. Bound worker concurrency and claim batches, and keep SQLite write transactions short so other due keys and requests can progress.

Version and allowlist checkpoint and work fields. Store references to scoped credentials and authenticated evidence. Keep bearer tokens, secrets and whole request contexts out of work items, wakeups and diagnostics. Target delivery requires its own authorization. [Authentication](../authentication.md) · [Provenance](provenance.md)

## Current prototype

Bootstrap opts a resource type into the turn engine with `WithDurableManagedResource(resourceType)`. The scripted integration fixture uses unsigned intent and a registered target that acts with platform authorization. The internal replan path supports immediate rollouts over static targets, including expansion and `complete_all`. Existing deployments and managed resources on the replay engine retain their owner. Delete and Resume for turn-owned resources still need dedicated rollout and cleanup paths. [Bootstrap option](../../../server/internal/bootstrap/options.go) · [Create and report wiring](../../../server/internal/bootstrap/server.go)

Fleet uses a bounded local pool, startup and periodic recovery scans, and post-commit hints. A key occupies at most one local slot while a transport call is running. The eligible-time index orders ready work and expired leases together on SQLite and PostgreSQL. PostgreSQL workers skip candidates locked by another claimant. Database time governs leases and retry deadlines. Migrations move observable rollout state into the Rollout row and keep active leases and deadlines. Existing resource views and filters read the projected status. [Executor](../../../server/internal/application/durable_executor.go) · [Scheduling SQL](../../../server/internal/infrastructure/worksql/repository.go)

The shared repository contract runs against both databases. It covers same-generation report and park ordering, both lease-takeover commit orders, aborted create, report, and admission, timer and indefinite waits, stale claims after key reuse, and replans during admission and completion. Service and HTTP tests exercise committed create, startup after a lost local hint, rollback of a delivery result and wake, stable retry inputs after a lost worker, a three-week retry across restart, older template execution under `complete_all`, explicit static placement expansion after convergence, and late reports after retirement. [Repository contract](../../../server/internal/domain/workrepotest/contract.go) · [Fleet scenarios](../../../server/internal/bootstrap/durable_fulfillment_test.go) · [HTTP scenario](../../../server/internal/bootstrap/durable_http_test.go)

### Verification and measurement commands

Run from the repository root with the project's Go and Node toolchain, Podman available to Testcontainers and Kind, and Quint and Java available for the models.

```sh
export NX_DEFAULT_OUTPUT_STYLE=summary
export KIND_EXPERIMENTAL_PROVIDER=podman
npx nx run server:test-scheduler-model
npx nx run server:test-fulfillment-delivery-model
npx nx run server:test-rollout-admission-model
npx nx run server:test-durable-fulfillment
npx nx run server:test
npx nx run server:test-integration
npx nx run server:bench-durable-fulfillment --outputStyle=static
npx nx run server:bench-durable-fulfillment-traffic --outputStyle=static
```

The current comparison runs legacy workflows and post-commit claims. Use `OCM_RM_DURABLE_BENCH=recovery` with the latency target to run just the process-loss scenarios.

## Historical prototype measurements

The tables below describe the original benchmark revision, including the retired claim-during-create experiment. Treat the numbers as historical comparisons.

The latency run uses one outstanding create at a time, three unmeasured warmups and 100 measured creates per path and database. It starts at the Fleet application service and observes first dispatch at an in-process target. A terminal report goes through the real report service. The database contains the same registered type, one target and the same small intent in every case. The measurements ran on macOS arm64 with Go 1.27.4. SQLite 3.51.2 uses a WAL-mode file. PostgreSQL uses the pinned PostgreSQL 18 Testcontainers image in the local Podman VM. The workflow path uses the existing registration, default two workflow and two activity pollers at 200 ms, and default client result polling. Both prototype variants use four slots and a 100 ms fallback scan. The 30-second report timeout keeps the latency window clear of retries.

The traffic run uses 12 more samples per case. It withholds the first report to force an acknowledgment retry with a configured 250 ms delay for all paths. A temporary Go overlay counts attempted SQL statements, explicit transaction boundaries and nonempty pgx protocol flushes. Counts are averages in each time window, including background polling. Writes count statements containing DML. A statement may update many rows or an empty set. Driver requests include explicit begin, commit and rollback. SQLite runs in-process and has no network trips. PostgreSQL protocol flushes count the client sends that carry a query, batch or prepare to the database. The latency run uses no overlay. [Comparison harness](../../../server/internal/bootstrap/durable_bench_test.go) · [SQL traffic probe](../../../tools/measure-durable-traffic.mjs)

The recovery run kills a separate request process immediately after the real SQL commit and before it can hand off the ready key, reserved claim or workflow activity result. The replacement opens the same database. Both engines use a 500 ms lease for this run. The bootstrapped prototype uses a five-second lease. The workflow backend ordinarily uses its own lock timeouts.

### Latency and recovery

Each latency cell shows p50 / p99 in milliseconds. The recovery column is one process kill per path and database with the 500 ms test lease.

| Database   | Path               |       Response (ms) | First dispatch (ms) | First dispatch after process kill |
| ---------- | ------------------ | ------------------: | ------------------: | --------------------------------: |
| SQLite     | go-workflows       | 1019.456 / 1512.827 | 2198.517 / 2797.691 |           Undispatched at 3613 ms |
| SQLite     | Ready after commit |       0.442 / 1.501 |       1.353 / 3.543 |                           3.64 ms |
| SQLite     | Claim in create    |       0.490 / 6.130 |       1.491 / 9.372 |                         512.37 ms |
| PostgreSQL | go-workflows       | 1132.854 / 1499.257 | 2409.392 / 2823.993 |           Undispatched at 3666 ms |
| PostgreSQL | Ready after commit |       2.298 / 3.675 |      7.756 / 11.447 |                          19.93 ms |
| PostgreSQL | Claim in create    |       2.187 / 3.647 |      6.659 / 11.057 |                         555.57 ms |

The legacy executor replayed the interrupted persist activity after 613 ms on SQLite and 666 ms on PostgreSQL. It received `ErrAlreadyExists` because the resource transaction survived the process. The interrupted invocation had yet to return its result to the workflow, so the orchestration handoff was still pending. The recovery run observed this window before the create response. Both prototype variants dispatched and completed the fulfillment after restart. [Existing create activity and handoff](../../../server/internal/domain/create_managed_resource.go)

### SQL work

Counts are means per create or retry. PostgreSQL round trips are measured as client protocol flushes. Driver requests include the corresponding in-process calls on SQLite.

| Database   | Path               | Begun / committed transactions through response | Driver requests through response | PostgreSQL trips through response | Committed transactions / driver requests through first dispatch | PostgreSQL trips through first dispatch |
| ---------- | ------------------ | ----------------------------------------------: | -------------------------------: | --------------------------------: | --------------------------------------------------------------: | --------------------------------------: |
| SQLite     | go-workflows       |                                   56.58 / 20.92 |                           223.75 |                                 0 |                                                  37.00 / 387.08 |                                       0 |
| SQLite     | Ready after commit |                                     1.00 / 1.00 |                            12.00 |                                 0 |                                                    6.00 / 46.00 |                                       0 |
| SQLite     | Claim in create    |                                     1.00 / 1.00 |                            12.00 |                                 0 |                                                    5.00 / 40.00 |                                       0 |
| PostgreSQL | go-workflows       |                                   46.33 / 22.00 |                           214.83 |                            344.08 |                                                  37.75 / 384.92 |                                  623.08 |
| PostgreSQL | Ready after commit |                                     1.00 / 1.00 |                            12.25 |                             12.92 |                                                    6.00 / 46.25 |                                   47.08 |
| PostgreSQL | Claim in create    |                                     1.00 / 1.00 |                            12.25 |                             13.08 |                                                    5.00 / 40.25 |                                   41.25 |

Both prototype create transactions issue ten statements. They read the registered type and write nine records for the resource and its managed state, intent, strategies, fulfillment, checkpoint, and work. The reserved variant saves one committed claim transaction before first dispatch. The measured window also includes fewer idle scan calls in that variant.

| Database   | Path               | Retry interval p50 (ms) | Committed transactions | Driver requests | Write statements | PostgreSQL trips |
| ---------- | ------------------ | ----------------------: | ---------------------: | --------------: | ---------------: | ---------------: |
| SQLite     | go-workflows       |                  796.75 |                   7.00 |           84.00 |            29.00 |                0 |
| SQLite     | Ready after commit |                  284.82 |                   3.00 |           29.00 |             7.00 |                0 |
| SQLite     | Claim in create    |                  286.82 |                   3.00 |           29.00 |             7.00 |                0 |
| PostgreSQL | go-workflows       |                  785.42 |                   7.00 |           84.75 |            16.00 |           138.92 |
| PostgreSQL | Ready after commit |                  276.43 |                   3.00 |           30.00 |             7.33 |            30.00 |
| PostgreSQL | Claim in create    |                  275.18 |                   3.00 |           30.00 |             7.33 |            30.00 |

The retry window starts on the first send and ends on the second send. It includes the previous send's durable wait, idle polls, retry-deadline expiry and the next send's preparation. The prototype changes three rows in this window across its committed transactions, including the checkpoint update and two work-row updates. Its other attempted writes come from due scans that find no eligible row. The workflow path also persists task claims, the activity outcome, timer events, and workflow history. These counts do not measure WAL bytes, physical I/O or throughput under contention.

### Historical PostgreSQL claim and reschedule volume

A queue-only probe runs one claim and one guarded reschedule as two durable autocommit statements on Fleet's PostgreSQL schema. It rotates 10,000 immediately due keys through the ready index. A further 100,000 have future deadlines and 100,000 are parked indefinitely. It uses PostgreSQL 18.6 and colocated pgbench over a Unix socket in a two-CPU, 1 GiB Podman container, with 128 MiB shared buffers, fsync, synchronous commit, full-page writes and autovacuum enabled. Sixteen clients use prepared statements. Each sweep starts with a fresh database and 160 warmup turns, then takes two 12-second samples at each offered rate. The p99 measures scheduled arrival through both commits, including client backlog. [Probe and SQL](../../../poc/durable-work/claim-reschedule.sh) · [pgbench rate and latency definitions](https://www.postgresql.org/docs/18/pgbench.html)

| Offered turns/s | Completed turns/s, first / second | Arrival-to-finish p99, first / second | WAL bytes/turn, first / second |
| --------------: | --------------------------------: | ------------------------------------: | -----------------------------: |
|             100 |                           99 / 97 |                        9.58 / 9.97 ms |                    2,738 / 764 |
|           1,000 |                       996 / 1,000 |                        8.56 / 4.89 ms |                  1,009 / 1,612 |
|           3,000 |                     3,019 / 2,984 |                        1.81 / 1.99 ms |                      825 / 822 |
|           6,000 |                     5,979 / 2,655 |                      58.7 ms / 6.64 s |                      896 / 845 |
|          12,000 |                     4,394 / 3,278 |                         7.49 / 8.63 s |                      837 / 846 |

The 3,000/s samples kept pace with offered load. In the separate higher-rate sweep, 6,000/s nearly kept pace on a fresh table, then fell behind after both overload samples at 12,000/s. All attempted claims and guarded finishes succeeded. At the end of that sweep PostgreSQL counted 392,112 updates, zero heap-only updates and zero automatic vacuum passes so far. Run order and accumulated churn both matter to interpreting these short samples. The experiment does not isolate the cause of the slowdown or establish a sustainable production rate. Falcon's single-request capture processed about 7,734 small source transactions/s at saturation with a synthetic replay sink. That is a different operation from completing a fenced scheduler turn. [Falcon method and measurements](https://github.com/alechenninger/falcon/blob/db699bf1a54c604b142f063323c8800150c75e64/internal/infrastructure/postgres/benchmark-results/snapshot-capture.md)

The experiment holds the ready population constant. It excludes source transactions, task execution, network RTT, inserts and terminal deletes from the timed turn. The existing create benchmark measures the application path separately. To find a Fleet crossover, compare bounded batches of direct claims, shard-owned execution over the due index, and that same executor fed by journal epochs. Hold recovery guarantees, durability, throughput and resource budgets constant. Sweep the ratio of incoming wakes to distinct runnable keys, consumer fan-out and the number of pollers. Include an old database snapshot, a hot shard, a blocked target, and enough time for repeated vacuum or segment reclamation. Record WAL and CPU per useful turn, steady-state heap and index size, oldest due age, first-dispatch p99 and authorization commit-to-applied p99. Repeat on SQLite using writer occupancy and WAL checkpoint behavior. [Journal integration experiment](change_journal.md#integration-experiment-once-both-prototypes-exist)

Reproduce a sweep from the repository root. The default rates ascend through 100, 1,000 and 3,000 and then descend. For the higher-rate sweep, append `6000 12000 12000 6000` to the command.

```sh
podman run --rm --network=none --cpus=2 --memory=1g --shm-size=256m --user postgres \
  --volume "$PWD/poc/durable-work/claim-reschedule.sh:/probe/run.sh:ro" \
  --volume "$PWD/server/internal/infrastructure/postgres/migrations/00003_fulfillment_work.sql:/probe/migration.sql:ro" \
  --entrypoint /bin/bash docker.io/library/postgres:18 /probe/run.sh
```

### Decision from the early-claim experiment

The early-claim path saved a transaction before first dispatch, with a 1.10 ms improvement in the PostgreSQL median in this run. After an immediate process loss, the replacement waited for that lease. The current prototype commits a ready row and claims it through the same path used for recovered work. [Workflow adapter](../../../server/internal/infrastructure/goworkflows/registry.go) · [Worker and recovery scans](../../../server/internal/application/durable_executor.go)

These measurements cover a warm single-target workload on one host and a local database connection. A cutover decision also needs multi-pod contention, remote delivery, signed intent, addon outputs and managed-resource removal exercised at their intended boundaries. The target deduplicates and fences effects using the delivery identity and generation. [Target-side delivery contract](target_delivery_contract.md#guarantees)

## Next steps for fulfillment

Review the three models before adding automatic Quint-to-Go trace replay. The hand-written Go schedules cover storage fences and the immediate rollout. Quint also checks timed canary admission and health regression, retryable acknowledgement failure, accepted-delivery recovery during addon startup, and progress under explicit fairness assumptions. The prototype tests cover unacknowledged dispatch retry and persisted accepted-delivery discovery. [Scheduler model](../../../server/models/scheduler/README.md) · [Rollout admission model](../../../server/models/rollout-admission/README.md) · [Delivery recovery model](../../../server/models/fulfillment-delivery/README.md)

Keep a single engine owner per fulfillment during cutover. Drain existing go-workflows executions on their original code or migrate a quiescent checkpoint with its pending waits and delivery identities. Revisit generic workflow abstractions when a concrete procedure becomes difficult to maintain with explicit state.
