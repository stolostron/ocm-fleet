# Durable work items and fulfillment

**Working proposal.** A successful managed-resource create should mean that the resource, its derived fulfillment, and the obligation to advance it committed together. The caller can use the returned resource immediately. The request pod can begin execution as soon as the commit succeeds, and another pod can recover the work if that pod disappears. Target acceptance and rollout completion remain separately observable outcomes.

A **work item** identifies a key to run, its due time, and any current claim. A worker loads the fulfillment's **rollout checkpoint** to decide what to do. Fleet's resource manager owns the scheduler, its recovery scans, and its administration. The minimum deployment remains one process and one SQLite volume. [Single-pod design invariant](core_model.md#design-invariant-single-pod-viability)

The first implementation schedules known fulfillment and delivery keys in the transaction that makes them ready. It can ship independently of the proposed journal. A later subscriber can use the same scheduling operation when replay reveals other keys to revisit. [Transactional handoff from the change journal](change_journal.md#transactional-handoff-to-work-items)

## One managed-resource create

Today `ExtensionResourceService.Create` reads the management type and optional signer enrollment in a preflight transaction. It starts a create workflow and awaits its result. One activity commits the resource, first intent, fulfillment, and strategies. A second activity starts orchestration. The request returns after that handoff. Delivery proceeds asynchronously. Resume and delete also have a convergence loop that can sleep for 500 ms when orchestration is already running. [Create service](../../../server/internal/application/extension_resource_service.go) · [Create workflow](../../../server/internal/domain/create_managed_resource.go) · [Mutation convergence loop](../../../server/internal/domain/mutation_workflow.go)

| Boundary                       | Proposed behavior                                                                                                                                                                                                                                                                                                                                |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Before opening the transaction | Authenticate the request, parse and validate the command, and prepare any expensive inputs independent of mutable state.                                                                                                                                                                                                                         |
| One Fleet write transaction    | Read the applicable type and signer enrollment, check authorization and relevant versions, record the intent, derive the strategies, and create the fulfillment and owning resource. Make the fulfillment's first work item ready. Build the response view from these writes.                                                                    |
| Commit                         | On success, offer the ready key or its committed claim to a bounded local executor and return the view. Neither action waits for a claim, publisher, target, or worker round trip. On rollback none of the rows exist. An ambiguous commit or lost response is resolved by resource/command identity under the create API's duplicate semantics. |
| After commit                   | Local execution and database-discovered execution follow the same claim and fencing rules. Request cancellation cannot cancel durable work. Startup and periodic due scans recover a lost hint, including a crash before the response.                                                                                                           |

**When to claim.** The baseline commits a ready item, then a local worker conditionally claims it. For newly created work that is due immediately, a request pod with a local execution slot already reserved can instead insert the item with its own claim token, input revision and lease expiry in the create transaction. Confirm commit before handing that claim to the worker. This saves the subsequent claim transaction. With no local capacity, leave the item ready for any worker. A wake for existing claimed work advances its input revision and preserves its current owner. If the pod crashes after committing a claim but before using it, recovery waits for lease expiry. Startup scans, deadline timers and periodic scans cover due items and expired claims. Compare time to first dispatch with recovery delay under pod loss before choosing the default.

### Aggregate and repository responsibilities

Keep the existing `Store.Begin → Tx → repositories → Commit` boundary. A Fulfillment already accumulates pending strategy versions, and a managed resource accumulates intents. Extend this pattern with typed facts about decisions the aggregate owns. For example, creating or resuming a fulfillment makes a generation eligible for reconciliation. Updating the worker's bookkeeping must not produce that same fact and schedule itself forever. The aggregate knows the reason and generation. It has no dependency on a workflow registry, subscriber list, clock for leases, or SQL. [Store and Tx](../../../server/internal/domain/store.go) · [Fulfillment](../../../server/internal/domain/fulfillment.go) · [Repository contracts](../../../server/internal/domain/repository.go)

The transaction-bound repository saves the snapshot and pending versions and translates the aggregate's decision into a keyed work update. Register local hints with the transaction and release them only after confirmed commit. Treat loaded aggregates and pending buffers as transaction-scoped. A second save captures only newly raised facts. A failed save or commit discards that attempt, and a retry reloads the aggregate. This also covers a failure after one repository has flushed and before the next has saved.

Saving a new fulfillment makes its first work item due under its immutable fulfillment ID in the caller's transaction. The fulfillment repository owns scheduling for this mutation. [DBOS caller-owned enqueue transaction](https://docs.dbos.dev/golang/tutorials/queue-tutorial)

**Who owns outstanding work?** The Fulfillment aggregate owns rollout obligations. For example, it decides to admit deliveries A and B and wait for their results before admitting C. Its checkpoint identifies the admitted batch. Each delivery records its own progress. The scheduler owns the narrow rows used to find and claim due work by key, including revision, due time and lease. A fulfillment can make its decision from the relevant delivery outcomes without loading a collection of queue rows. A lease renewal can update its row without changing the fulfillment's generation or domain state. [Fleet domain and repository conventions](../../../server/docs/domain.md#aggregates-entities-and-value-objects)

The atomicity requirement is that every committed decision leaves a recoverable way to carry it out. Saving an aggregate together with the work its decision requires meets that requirement. A separate table or repository for scheduling adds no second rollout aggregate. Accepting a delivery result can update Delivery and wake the fulfillment key in one transaction. A later transaction lets Fulfillment decide whether the result satisfies its gate. A conditional SQL update implements `Wake` for an active rollout. It increments the work revision, makes the key due, and preserves any current claim. A worker trying to park against the prior revision must reread. Only the rollout transition can release a gate. An obsolete report for a retired execution cannot recreate a run. [Delivery lifecycle](../../../server/internal/domain/delivery.go) · [Aggregate consistency boundaries](https://www.dddcommunity.org/wp-content/uploads/files/pdf_articles/Vernon_2011_1.pdf)

If work acquires an independent business lifecycle, such as an approval that a person can grant or withdraw, model that concept as its own aggregate. Its decision and a durable wake or journal fact can commit together, and the rollout can consume the outcome in its own transaction. Creating the managed resource and its derived fulfillment deliberately spans two aggregate roots in one commit because the create response promises that both exist and advancement is guaranteed.

## How fulfillment resumes

**Starting decision.** Use durable work items and the fulfillment aggregate's rollout state machine. A worker loads the saved checkpoint and calls `Advance` from its entry point on each wake. The business rules order the rollout steps. Ordered activity replay and a generic workflow API are deferred alternatives. The existing go-workflows implementation provides a baseline for comparison. [Workflow contracts](../../../server/internal/domain/workflow.go) · [Orchestration body](../../../server/internal/domain/orchestration.go)

A **committed transition** is the recovery boundary. In one transaction, persist the information the next turn needs and the work or wait that will trigger it. Pure computations can share a turn. A batch may stay in the same named state across several commits as individual targets report. Give a decision a checkpoint when a crash would otherwise lose an obligation, the identity needed to retry an effect safely, or an input needed to continue.

| Programming model              | Recovery and cost                                                                                                                                                                                                                                                                                                                                                               | Where to try it                                                                                                                   |
| ------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Replay a resumable Go function | Store ordered activity identities, inputs/results or immutable references, consumed signals, timer outcomes, and workflow version per execution. Replay must reproduce the same sequence, including iteration order. Long-lived executions need explicit rollover with carried state and pending signals. Retain each live execution's history independently of journal expiry. | A short saga with branching and useful intermediate return values. Existing `Record` and typed activities provide the comparison. |
| Resume from explicit state     | Store a versioned phase and the data needed for the next decision. Each activation loads that checkpoint and commits one transition. Upgrades must still understand or migrate active checkpoint versions. Cost grows with outstanding work and retained plan data, independent of the number of past retries.                                                                  | Starting model for fulfillment. The plan, deliveries, acknowledgments, generation policy, and gates already have domain meaning.  |

An ordinary Go helper can span several activations by making its progress explicit. For example, `AdvanceGate` can record an analysis ID and deadline in the rollout checkpoint and return. On the next wake, the caller invokes the helper again with those fields and the recorded outcome. The helper's stack and locals from the earlier call are gone. A delivery worker retrying an external call uses the same durable effect ID. Persist any nondeterministic result the next decision needs.

A delivery that needs independent scheduling can have its own work key. Commit its creation with the parent rollout's wait, then commit its result with the parent's wakeup. The rollout checks the delivery ID, step, and generation before using the result. This composes work items using the existing delivery contract.

The plan and its checkpoint record the generation being reconciled, strategy versions, ordered steps with stable IDs, current step, and outstanding delivery or gate references. The scheduler only needs to know which key is ready or waiting. Clients observe progress through the fulfillment and its deliveries.

1. **Plan.** Claim the fulfillment, load its desired generation, and derive a plan. Save the plan and first eligible step together. Apply the strategy's generation-conflict policy at its defined step boundary. Retain the identity of previously dispatched work and the target set needed for removal when a newer plan supersedes it.
2. **Dispatch.** Record the full desired delivery or an immutable reference, generation, operation, target, and stable effect ID before the external call. Local database writes can commit with the transition that requested them. For remote effects, a crash after the call can repeat it. Retry the same effect ID and content. Conditional writes using the claim token fence Fleet's checkpoints. The target still needs durable acceptance, deduplication, and strict serialization or a fence at every target effect. [Target delivery contract](target_delivery_contract.md#guarantees) · [Fulfillment delivery model and counterexamples](../../../poc/fulfillment-delivery/README.md)
3. **Await and retry.** Persist an absolute deadline once per wait and release the claim. An indexed due scan finds expired deadlines after downtime. A process timer can shorten that scan delay. On activation, recheck the persisted wait identity, time, and delivery state. An early or duplicate wake cannot finish a sleep. Retry a dispatch until durable acceptance, then wait for terminal completion. Record signal data that cannot be reconstructed, including terminal outputs needed by later steps. Commit report, outputs or immutable reference, and work notification together. This closes today's gap between committing a delivery state and sending its fulfillment signal. [Delivery report service](../../../server/internal/application/delivery_report_service.go)
4. **Advance or finish.** Once the step's required deliveries and gates are satisfied, commit its result and the next ready or waiting state together. For a timed signal wait, consume a buffered matching signal or record the timeout as a single conditional transition on the wait ID. Give a signal an identity and generation or step correlation. Persist its payload and deduplicate it even if it arrives before the wait is armed. Once the wait resolves, a duplicate or late signal for that wait cannot release the next gate. A missing credential parks the run in `PausedAuth` until an authorized resume. A delete retains cleanup obligations until the required removals have been accepted and completed. Advance observed generation only for the generation actually processed. [Rollout and preemption](orchestration.md#rollout-strategies) · [Authentication](../authentication.md)

Delivery attempts for different targets may run independently within the limits of the rollout step. An offline target can hold its own retry and the gate that explicitly depends on it. It consumes neither a worker slot while asleep nor a claim on unrelated fulfillments. Treat a required compensation or removal as its own durable, idempotent step so it survives a crash just like a forward step.

A retryable acknowledgement failure ends an attempt while the rollout still owes the delivery. Fleet needs enough committed information to schedule the next attempt after a restart. Once the addon has accepted and Fleet has parked, the addon owns completion. In the single-pod deployment it can recover by listing accepted, active deliveries at startup and resuming from their stored inputs. The delivery model checks both sides of this handoff. [Fulfillment delivery recovery](../../../server/models/fulfillment-delivery/README.md)

A stalled transport call can keep its local slot after its database lease expires. If each expiry starts another local call for the same key, one target can consume an entire pool. One candidate is to skip keys already executing on the pod when selecting the next claim. With two slots this lets a responsive key finish while one key stays blocked. Distinct stuck keys can still exhaust the pool. [Dispatch capacity check](../../../server/models/scheduler/README.md#a-stalled-dispatch-and-an-unrelated-key)

### Adaptive addon strategies

Choosing a checkpoint format and choosing how much of a rollout to plan up front are independent decisions. Today's Go interface returns an ordered plan. The orchestration design already anticipates calling the strategy at before- and after-tasks. That contract suffices when the future batches are known and the addon decides **when** each can proceed. If an observation changes **which** batch to run, or a region can proceed while another is waiting, the strategy also needs a chance to choose subsequent work. [Current rollout interface](../../../server/internal/domain/strategy.go) · [Addon rollout contract](addon_integration.md#rollout-strategies)

One candidate is to let an addon answer the same question at the start and on subsequent wakes. Given its versioned checkpoint and the durable outcomes relevant to this decision, what work should Fleet admit, what should wake the strategy next, and what should it remember? A fixed plan can use the existing executor. A strategy with a rolling concurrency window can compute just the next admissions. A remote callback runs outside the database transaction. Fleet validates its requested actions against the fulfillment's placement, generation and authority, then commits the accepted checkpoint, work, and waits together against the input revision. A retry of a decision cannot admit the same effect twice. External operations initiated by the addon need a stable operation ID as well.

For example, admit one canary in each of three regions. As soon as two report success, start an external analysis and wait for its correlated result or a deadline. If analysis passes, keep at most two deliveries outstanding per region, counting any unfinished canary, and refill each slot as a delivery completes. The rollout checkpoint can reference the admitted deliveries and retain the analysis ID, deadline, and gate outcome. Persist incoming results so even one that arrives before the waiting worker runs is observable. Give the race an explicit rule, for example that an analysis result recorded before the deadline wins even if Fleet resumes later. Commit the outcome once under the decision revision. Reaching two successes releases the gate. The third canary remains tracked until its own completion or an explicit cancellation outcome.

One serialized **admission decision** per rollout can drive many in-flight deliveries and checks. A strategy counts admitted, unfinished operations when enforcing its disruption limit, including operations whose workers are asleep. Fleet independently limits how many runnable attempts use CPU or database connections. A new fulfillment generation introduces a separate policy choice, such as finishing the active rollout or superseding it at a safe boundary. Either policy must account for effects already issued under the old generation.

One Fulfillment can own rollout progress for several placement references. A delivery report supplies evidence about its target and generation. The Fulfillment decides which placement gate that evidence satisfies. A change to placement membership can require another turn even after the current template has converged. Completion must identify both the template and the placement inputs covered by that decision. An internal revision covering both is sufficient. The admission model exercises immediate development delivery alongside a timed production canary, a placement expansion, and both generation-conflict policies. [Fulfillment rollout admission](../../../server/models/rollout-admission/README.md)

The addon author could express this procedure as a resumable function or as explicit transitions. At every suspension point a function has a continuation consisting of its execution position, live data and outstanding waits. A state machine with sufficient data can represent that continuation. A function can also implement a machine by looping over transitions. They can produce the same observable commands for the same inputs when both can express the required effects and concurrency. An explicit checkpoint can merge different histories that have the same future behavior. Some procedures genuinely need an ever-growing set of earlier results. A replay-based addon SDK would need its own retained execution history or a way to persist continuations. [Rust async function lowering](https://rust-lang.github.io/async-book/01_getting_started/03_state_of_async_rust.html) · [Durable Task replay](https://learn.microsoft.com/en-us/azure/durable-task/common/durable-task-orchestrations)

Use the three-region example to compare authoring styles before settling the addon API. Model the third canary finishing late, an analysis result racing its deadline, and a generation change with deliveries in flight. Check that the concurrency limit holds across recovery and that an old result cannot open a new generation's gate.

### A rollout in Go

Consider a plan that delivers to a canary, holds for ten minutes after the rollout observes success, then delivers to the remaining targets. The strategy produces those three steps once. The saved plan fixes the target sets, delivery identities and payload references. The step index doubles as the phase. A restart during the hold needs the plan, the index and the time Fleet entered that step.

This Go sketch uses proposed types. `Advance` makes one domain decision using the checkpoint, immutable plan, delivery state for the current step, and time supplied by the worker. The plan in this example contains nonempty delivery batches and duration gates.

```go
type RolloutCheckpoint struct {
	PlanID      PlanID
	Generation  Generation
	Step        int
	EnteredStep time.Time
}

func (r *RolloutCheckpoint) Advance(plan Plan, batch BatchProgress, now time.Time) Decision {
	if r.Step == len(plan.Steps) {
		return Complete()
	}
	switch step := plan.Steps[r.Step].(type) {
	case DeliverBatch:
		if !batch.Started {
			return StartDeliveriesAndWait(step.Deliveries)
		}
		if batch.AuthFailure != nil {
			return PauseForAuth(batch.AuthFailure)
		}
		if batch.Failure != nil {
			return Fail(batch.Failure)
		}
		if !batch.Succeeded {
			return WaitForReport()
		}
	case Hold:
		deadline := r.EnteredStep.Add(step.Duration)
		if now.Before(deadline) {
			return WaitUntil(deadline)
		}
	default:
		return Fail(fmt.Errorf("unknown step %T", step))
	}

	r.Step++
	r.EnteredStep = now
	return Ready()
}
```

`StartDeliveriesAndWait` asks Fleet to insert the planned deliveries and their dispatch work and park the rollout, all in one commit. Those durable delivery rows establish `batch.Started`. Each sender retries its own stored effect ID and payload until accepted. An acceptance stops that sender's retries. The rollout stays on this step until its terminal-result policy is satisfied, including any required output processing. The hold deadline derives from persisted `EnteredStep`, so an early wake or a restart cannot reset the ten minutes.

Here is the storage boundary. `store.Write` stands for Fleet's existing begin, rollback-on-exit, and commit sequence. All calls inside it use the same transaction. The worker arrives with a previously committed claim.

```go
func (w *Worker) advanceRollout(ctx context.Context, claim Claim) error {
	return w.store.Write(ctx, func(tx Tx) error {
		run, plan, batch, err := tx.Rollouts().LoadCurrent(ctx, claim.Key)
		if err != nil {
			return err
		}
		decision := run.Advance(plan, batch, tx.Now())
		if err := tx.Rollouts().Apply(ctx, run, decision); err != nil {
			return err
		}
		return tx.Work().FinishTurn(ctx, claim, decision.Wake)
	})
}
```

`Apply` saves the checkpoint and any domain writes requested by the decision. For `StartDeliveriesAndWait`, it inserts dispatch work keyed by fulfillment, generation, plan step and target. For `Complete`, it records the observed generation subject to the generation-conflict policy. `FinishTurn` checks the claim token and input revision, records the next due time or wait, and releases the claim. A failed check rolls back **all** writes from the turn. A sender performs the target call outside that transaction. A crash after the call can lead to another send with the same effect ID.

The two producers use the same work item. At creation, `tx.Fulfillments().Create(ctx, f)` saves the initial planning checkpoint and makes it ready in the transaction that saves the managed resource. Once the plan exists, the checkpoint above takes over. A delivery report can wake the rollout as follows.

```go
func (s *DeliveryReportService) Report(ctx context.Context, report DeliveryReport) error {
	return s.store.Write(ctx, func(tx Tx) error {
		change, err := tx.Deliveries().ApplyReport(ctx, report)
		if err != nil {
			return err
		}
		if !change.Applied {
			return nil
		}
		return tx.Work().Wake(ctx, change.FulfillmentID)
	})
}
```

`ApplyReport` checks the delivery identity, generation and permitted transition and persists the result or its immutable output references. Duplicate or obsolete reports leave the row alone. `Wake` increments the input revision and makes the key due. If a subscribed reader also needs the transition, the delivery repository appends the fact to this transaction's journal batch. After commit, the same rollout decision runs whether the request pod picked up a local hint or a recovering worker found the due row.

### A wakeup while a worker is parking

A work item has a stable key, a **revision** incremented when its inputs change, a due time, and a claim with a unique token and expiry. The fulfillment generation alone cannot detect an acknowledgment or terminal report for the same generation. A report increments the revision and makes the item due even while claimed. Claiming snapshots the revision. Committing progress or parking checks the token, expected revision, and applicable domain preconditions in the same transaction as the writes. If a newer revision wins, roll back stale progress, release only the worker's own claim, and reread. Claim tokens must remain unique across deletion and re-creation of work.

Claim a due item only if it is unowned or its prior claim has expired. PostgreSQL workers can skip locked candidates. SQLite can select and claim a bounded batch in one short write transaction. Commit the claim before calling a strategy or target. Expiry enables a replacement to recover the item. Both adapters compare deadlines and leases using database time.

**First SQLite check.** Two connections to a file database reproduced the following interleaving (SQLite 3.54.1). The worker read generation 7, revision 10, claim 41. The reporter committed a same-generation result, advancing the revision to 11 and making work due at time 0. The worker then tried to park until time 86400. This is the guarded update, with the worker's originally observed values shown inline.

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

The first schedule delays a committed result by a day. With an indefinite wait it could strand the fulfillment. The other two schedules preserve the report and the replacement's ownership. The shared repository contract below exercises the same predicate and follows the surviving work through another committed turn. Consecutive reports for a very hot fulfillment could also keep invalidating a long computation. Measure this case and split independent delivery work by target if necessary.

### Could epochs distribute fulfillment work?

An epoch defines a complete set of committed changes. A subscriber's cursor records how far it has applied or durably handed off those changes. A work claim lets one executor commit the next decision for a key. Today a worker claims one due key in a short transaction, releases the database lock before dispatch, then parks or deletes the work row with a conditional write. Competing scans can skip locked candidates at the head of the index because a later scan will revisit due rows. A replay reader that advanced a cursor past a skipped change could lose it permanently. Moving an indexed eligibility time creates heap and index cleanup work on PostgreSQL. These costs depend on claim concurrency, the rate of actual turns and the rate of writes to hot keys. [Claim and finish SQL](../../../server/internal/infrastructure/worksql/repository.go) · [PostgreSQL locking clauses](https://www.postgresql.org/docs/18/sql-select.html#SQL-FOR-UPDATE-SHARE) · [PostgreSQL heap-only updates](https://www.postgresql.org/docs/18/storage-hot.html)

Two changes can be evaluated independently:

- **Batch the wakeups.** When inventory facts already enter the journal for history or authorization, a scheduler subscriber can collect distinct affected keys in a batch. Commit their wakes and any required inputs together with its applied cursor. A thousand changes affecting ten keys can then require ten scheduler wakes, while readers of exact history still receive all thousand changes. Each rollout can finish in its own time. A three-week sleep keeps its deadline and input references in the checkpoint and can outlive the journal segment. Direct enqueue still gives a known fulfillment a one-transaction start and immediate post-commit execution. [Journal handoff and retention](change_journal.md#transactional-handoff-to-work-items)
- **Amortize ownership.** Assign keys to a fixed set of shards and lease each shard to a dispatcher. The owner can read due keys for its shards without competing for each row, run independent keys concurrently, and conditionally commit each result against the current shard ownership term, fulfillment generation and input revision. Takeover must invalidate the old owner's commits. A timer index or an equivalent recoverable schedule must still make deadlines discoverable after a restart. A blocked target must leave the dispatcher free to serve other keys in the shard. Shard skew, takeover delay, and routing eager execution to the owner are costs of this approach. A shard owner can read a due index directly or receive wakeups from the journal.

Use the same append, capture, fetch, cursor and post-commit hint machinery for consumers of the same changes. Keep claim renewals and timer retries out of the authorization replay path. Give physically separate streams independent retention floors where their replay promises differ. A scheduler cursor can advance as soon as every outstanding obligation in its batch has an independent durable home. Advancing past work held only in memory loses it on a crash. Holding the cursor until all target effects finish lets one offline target pin an entire batch. An executor acting before asynchronous wake projection catches up must still check the authoritative input revision when committing. [Epoch capture and independent subscriptions](change_journal.md#fan-out-and-authorization-freshness)

An all-append scheduler could record wake, reschedule and completion events, use a shard owner to maintain a due-time index in memory, and rebuild that index from a durable snapshot plus the retained suffix. Its snapshot must include unresolved timers, input versions and pending work before old segments can be dropped. That exchanges per-turn index maintenance for extra records, snapshot writes, replay on takeover and a more involved recovery model. The first comparison should establish how much ownership and coalescing save while the due index still lives in the database.

## Retention and administration

A work item stays until it completes, is safely superseded, or transfers its remaining obligations. After completion, the scheduling row can leave the ready index immediately. Retain a result, deduplication identity, cleanup state or evidence for as long as a caller, retry or outstanding effect can still need it. A sleeping item's deadline makes it eligible for a timer wake. A relevant report may wake it sooner. Either way, its outstanding obligations still determine when it can be deleted.

A check on file-backed SQLite 3.54.1 used a partial index on `(due_at, id)` for unclaimed rows with a due time. Five warm queries for the first two due items each used 24 SQLite VM instructions, both with just those two items and after adding 100,000 future timers and 100,000 retained rows with no due time. This checks the lookup plan. Page I/O, write amplification, lease recovery and contention under load still need measurement.

### Deleting completed work

Use row deletion for the mutable work table. A rollout parked for three weeks can share a creation date with thousands of deliveries that finished that afternoon. If a scheduling row has no remaining obligations, the worker can delete it by key in the transaction that records completion, guarded by its claim and input revision. A concurrent wake invalidates stale completion. If duplicate starts or late target reports still need a result or an effect identity, keep that record for its own retention period.

For terminal records that need retention, start with a Fleet-owned sweeper. Index eligible terminal candidates by `(gc_after, id)`, select a bounded batch of IDs in that order, and recheck eligibility when deleting. A single timestamp can cover many thousands of completions, so bound the actual rows selected. Recheck outstanding delivery, deduplication and evidence obligations under the same concurrency rules used to create them. Budget child deletions separately when a single run can own a large fan-out. SQLite can use the same eligibility rules with short write transactions.

DBOS found that cascading from expired workflows into step outputs scattered across many heap pages was expensive. They removed those foreign keys and swept each table in creation order, using a `NOT EXISTS` check against workflow status to protect steps owned by surviving workflows. Fleet's compact rollout checkpoint avoids producing a step row for every retry, but a wide rollout can still leave many delivery records. Keep foreign keys for shared plans and evidence. If owned deliveries dominate cleanup I/O, compare a cascade with a child-first, table-local sweep of retired runs. A retired run must reject new children before that sweep starts. [DBOS deletion study](https://www.dbos.dev/blog/scaling-deletions-in-postgres)

Measure repeated passes under sustained PostgreSQL churn. DBOS observed an indexed oldest-row lookup take up to 20 minutes when dead entries accumulated at the front of the index. Their targeted table vacuums before and after each retention pass, together with the cascade change, improved deletion performance by about an order of magnitude. For Fleet, compare per-table autovacuum tuning with explicit plain `VACUUM` around a pass if the same symptom appears. Record heap buffers visited per row removed, dead tuples, cleanup backlog, and p99 first-dispatch latency while sweeping. A cleanup policy must keep pace with completions while leaving capacity for live work. [DBOS measurements](https://www.dbos.dev/blog/scaling-deletions-in-postgres) · [PostgreSQL routine vacuuming](https://www.postgresql.org/docs/18/routine-vacuuming.html)

### Operating the scheduler

Fleet exposes the oldest due item, attempt count, claim owner and expiry, next timer and cleanup backlog. A persistent error parks its key. Operators can inspect and retry it through scoped, audited operations that reuse the existing effect identities. Bound worker concurrency and claim batches, and keep SQLite write transactions short so other due keys and requests can progress.

Version and allowlist checkpoint and work fields. Store references to scoped credentials and authenticated evidence. Keep bearer tokens, secrets and whole request contexts out of work items, wakeups and diagnostics. Target delivery requires its own authorization. [Authentication](../authentication.md) · [Provenance](provenance.md)

## Prototype evidence for cutover

The prototype runs one immediate, single-target `RegisteredSelfTarget` rollout through Fleet's extension-resource create and delivery-report services. Bootstrap can opt in a resource type with `WithDurableManagedResource`. The experiment uses the scripted test type with a target that acts with platform authorization and returns delivery state without provisioned targets or secrets. Create stores the resource, intent, strategies, fulfillment, checkpoint and work item together. The Fulfillment decides when to admit a delivery, resend, wait for a terminal report, or record the observed generation. The checkpoint retains engine ownership after completion so late reports stay on the same path. [Extension-resource service](../../../server/internal/application/extension_resource_service.go) · [Fulfillment decisions](../../../server/internal/domain/durable_rollout.go) · [Delivery report service](../../../server/internal/application/delivery_report_service.go)

Fleet runs the bounded executor and recovery scans in the resource manager. File-backed SQLite uses one Fleet process with a local volume. PostgreSQL lets multiple workers claim from the database with `SKIP LOCKED`. The eligible-time index orders unowned ready work and expired claims together and excludes indefinite waits. The scheduler uses database time for retry deadlines and leases. A report takes the fulfillment's checkpoint lock, updates the delivery, and advances the work revision in one transaction. The worker sends committed delivery inputs outside a transaction and checks the claim, revision and generation when saving the next checkpoint. Completion removes the work row in the same commit. [Repository and schema](../../../server/internal/infrastructure/worksql/repository.go) · [Executor](../../../server/internal/application/durable_executor.go)

The shared repository contract reproduces the lost wake when the revision check is removed on either database. With the check enabled, the stale transaction rolls back both its fulfillment and delivery writes. The same contract covers both lease-expiry commit orders, late release and a new claim for a re-created row. Fleet tests drive real create and report services through commit rollback, interrupted wake handoff, contending claims, accepted external effects followed by worker loss before checkpoint, a report during an in-flight dispatch and after parking, a three-week deadline across database reopen, generation supersession, and deletion followed by creation under the same name. Retries deliver the same ID, generation and manifests. A parked key leaves worker capacity available to another fulfillment. The delete/re-create test uses the storage retirement transaction that follows delivery cleanup. Public Delete and Resume for this prototype type still require their own cutover work. [Repository contract](../../../server/internal/domain/workrepotest/contract.go) · [Fleet scenarios](../../../server/internal/bootstrap/durable_fulfillment_test.go) · [HTTP create and addon report](../../../server/internal/bootstrap/durable_http_test.go)

### Reproduce the comparison

Run from the repository root with the project's Go and Node toolchain, Podman available to Testcontainers, and Quint and Java available for the model.

```sh
export NX_DEFAULT_OUTPUT_STYLE=summary
npx nx run server:test-scheduler-model
npx nx run server:test-fulfillment-delivery-model
npx nx run server:test-rollout-admission-model
npx nx run server:test-durable-fulfillment
npx nx run server:bench-durable-fulfillment --outputStyle=static
npx nx run server:bench-durable-fulfillment-traffic --outputStyle=static
npx nx run ocm-fleet:check
KIND_EXPERIMENTAL_PROVIDER=podman npx nx run server:test-integration
```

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

### PostgreSQL claim and reschedule volume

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

### Claim strategy for cutover

Carry forward **ready after commit**. Both prototype paths return after one transaction. The reserved claim saved a committed transaction and about six PostgreSQL protocol trips before first dispatch. In this run it improved median first dispatch on PostgreSQL by 1.10 ms, while ready had the lower measured p50 and p99 on SQLite. After process loss, ready work was eligible on the replacement's startup scan. The reserved path recovered after the lease elapsed and the scan found it.

The workflow path relies on the engine's task leasing, history, timers and replay. Fleet activities still need idempotent recovery across the Fleet transaction and the recorded activity result, and the legacy delivery report needs to signal after its separate commit. The ready prototype uses the same claim, checkpoint and guarded commit code for local execution, retries and replacement workers. Reservation adds a slot handoff, an in-transaction token, and a fallback when the pod has no slot. The lease becomes an additional recovery dependency during create. [Workflow adapter](../../../server/internal/infrastructure/goworkflows/registry.go) · [Worker and recovery scans](../../../server/internal/application/durable_executor.go)

These measurements cover a warm single-target workload on one host and a local database connection. They establish recovery behavior for the exercised crash window and compare work at this load. A cutover decision also needs multi-pod contention, remote delivery, signed intent, addon outputs and managed-resource removal exercised at their intended boundaries. The target must deduplicate and fence effects using the delivery identity and generation. [Target-side delivery contract](target_delivery_contract.md#guarantees)

## Next steps for fulfillment

1. **Use the scheduler model as the repository contract.** The standalone Quint model exercises create, abort, claim, report, park, lease takeover, supersession, crash and finish. It checks recoverability, fencing and per-key progress under fair service. The token-only counterexample loses a same-generation report when the old worker parks. The shared database contract carries these schedules through SQL, including both commit orders when a holder returns after lease expiry. [Scheduler model and checks](../../../server/models/scheduler/README.md) · [Target model boundary](../../../poc/fulfillment-delivery/README.md#model-boundary-and-next-refinements)
2. **Prototype one fulfillment end to end.** Compare today's managed-resource create and delivery report paths with direct transactional scheduling on SQLite and PostgreSQL. Compare a ready row claimed after commit with a claim reserved during create. Exercise rollback, process loss before a local hint, concurrent claims, duplicate external success before checkpoint, reports before and during a wait, a weeks-long sleep across restart, generation changes and delete/re-create. Carry the model traces for failed acknowledgement, addon restart after acceptance, and a stalled dispatch across lease expiry into the prototype tests. Use a deterministic clock. Record transactions and round trips per create, response and first-dispatch p50/p99, and work per retry. Use the existing workflow path as the baseline for recovery behavior, code complexity and write cost.
3. **Cut over create and delivery reports.** Proceed once the prototype demonstrates that a successful create guarantees advancement and a racing report cannot be lost. Give each fulfillment one engine owner during cutover. Drain existing go-workflows executions on their original code or migrate a quiescent checkpoint with its pending waits and delivery identities. Revisit a generic workflow abstraction if a concrete procedure becomes difficult to express or maintain with explicit state.
