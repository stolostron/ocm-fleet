# Resource, Fulfillment, Rollout, and Delivery

A managed Resource expresses user intent. Its Fulfillment says what Fleet wants to deliver. **One stable Rollout per Fulfillment** reconciles successive generations of that intent. Each Delivery records what Fleet asked one target to do and what the target reported. Workers claim Rollouts. An edit or report can commit while a worker is deciding its next step.

The opt-in durable engine implements this split for immediate rollouts over static placement. It uses post-commit claims and retries over SQLite and PostgreSQL. Its managed-resource create returns after the resource, fulfillment, and initial rollout commit. Wire the four aggregates together in ordinary database transactions. [Current prototype](durable_work.md#current-prototype)

## Ownership and identity

| Aggregate   | Authoritative state                                                                                                                                     | What a successful write establishes                                                                                                                                                                                              |
| ----------- | ------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Resource    | Resource incarnation, versioned user intent, relation to its derived Fulfillment                                                                        | The accepted intent exists. If it changes desired delivery, the corresponding Fulfillment changes in the same transaction. Resource here means a managed resource instance, currently an `ExtensionResource` with managed state. |
| Fulfillment | Desired generation and the versioned manifest, placement and rollout strategies for that generation                                                     | A generation identifies one coherent set of desired inputs. An edit can advance it while an earlier generation is executing. Its Rollout is owed a turn.                                                   |
| Rollout     | Executing generation and pinned inputs, resolved placement, plan or checkpoint, gates, admitted delivery references, waits, and last completed coverage | One worker advances the execution at a time. Its admissions obey the executing policy and account for outstanding work. Completion names the inputs actually covered, including placement membership.                            |
| Delivery    | Target, operation, generation, immutable payload or reference for that operation, acknowledgement and outcome           | A report applies to the matching delivery operation. Duplicate or stale reports cannot reset progress, satisfy a different gate, or replace newer target work.                                                                   |

Use the Fulfillment incarnation's identity as the unique key for its Rollout. A resource name can be reused after deletion. A new incarnation gets a fresh identity. A converged Rollout stays addressable. An explicit static placement expansion can wake it even if the template is unchanged. Fleet can expose desired generation, executing generation, completion coverage, and per-placement progress in one resource view by joining their owners. Polling that view or receiving a delivery report requires no worker claim.

A single-target ManifestWork maps to one target Delivery. ManifestWorkReplicaSet watches `PlacementDecision` and reconciles ManifestWorks as selected clusters change. For each placement reference it refreshes the selection, runs the rollout strategy, and accounts for clusters added to or removed from the selection. This can happen after a cluster's labels or eligibility change while the workload template stays the same. [OCM controller watch](https://github.com/open-cluster-management-io/ocm/blob/main/pkg/work/hub/controllers/manifestworkreplicasetcontroller/manifestworkreplicaset_controller.go#L214-L220) · [OCM rollout reconciliation](https://github.com/open-cluster-management-io/ocm/blob/main/pkg/work/hub/controllers/manifestworkreplicasetcontroller/manifestworkreplicaset_deploy_reconcile.go#L122-L191)

A future Fleet mapping could wake the stable Rollout when a placement decision changes and record new membership coverage under the same intent generation. It can track placement revisions separately if needed. The prototype pins static placement when it adopts a generation and exercises expansion through an explicit desired strategy edit. Dynamic placement invalidation is future work.

## What a turn needs to read

| Turn                             | Inputs                                                                                                                                                                                                                             |
| -------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Adopt a generation               | Read the Fulfillment's desired generation and strategy versions. Resolve placement and invoke the relevant strategies. Persist the execution's input references and resolved membership so later turns can reproduce the decision. |
| Admit a batch                    | Read the pinned plan or addon checkpoint, outstanding admissions, and the evidence for this gate. Resolve an immutable manifest input if the payload for a newly admitted target has yet to be materialized.                       |
| Retry an unacknowledged delivery | Read the admitted Delivery's identity, generation and payload, its acceptance state, applicable dispatch authorization, and retry deadline. A restart can resend the same operation.                                               |
| Switch or complete               | At a strategy boundary check the latest desired revision. Record the coverage and outcome of the executing inputs. Load new strategy bodies when adopting them.                                                                    |

Aggregate methods own decisions. The application worker loads the requested projections and invokes addon or target code. In particular, a Rollout can use already resolved placement and an admitted Delivery without querying all three Fulfillment strategies or reading unrelated targets' manifests. Keep referenced strategy versions, plan data, and delivery inputs available as long as an execution can still need them.

The conflict policy pinned to the executing generation governs its handoff. With `complete_all`, generation 7 can finish after Fulfillment reaches 8. Its completion acknowledges 7. With `restart`, observing 8 at a step boundary can end 7 at the policy's safe handoff point. In either case, keep enough information about issued deliveries and removals to finish or transfer their obligations. An intervening edit makes another turn due. Several edits can coalesce when a policy reconciles the latest desired state.

## What a health gate promises

A future progressive strategy can establish health from the evidence it **observed**. It could evaluate an expression over inventory conditions. For a production canary, the strategy needs the canary identity, executing generation, and the evidence for its latest continuously healthy interval. That evidence is separate from the Delivery lifecycle. A continuously healthy interval starts again after a regression. Repeated reports of the same healthy condition preserve the original transition time. Record enough evidence with the batch decision to explain why it opened.

Suppose a turn observes a soaked, healthy canary, then the target becomes unhealthy. Its report can reach Fleet just before or just after the follow-on batch commits. The batch may start in either order. The regression is durable and wakes the Rollout. On its next decision the strategy evaluates the new evidence before further gated admissions. Already issued deliveries remain accounted for. Automatic cancellation or rollback is a separate strategy decision. For an operator, “this batch began on this canary observation” is a promise Fleet can explain even when feedback is delayed.

A progressive strategy could express that decision this way. The operation reference identifies the admitted canary for this placement and execution. The health observation includes the transition time for its current continuous interval.

```go
func (g CanaryGate) Ready(e HealthObservation, now time.Time) bool {
	return e.Operation == g.Canary &&
		e.Healthy &&
		!e.HealthySince.IsZero() &&
		!now.Before(e.HealthySince.Add(g.MinHealthy))
}
```

## Go sketch

The snippets illustrate proposed interfaces and transaction bodies. `Tx` follows the server's existing Store convention. The caller commits on success and rolls back on error. A conflicting aggregate write retries from fresh state. [Store and transaction lifetime](../../../server/internal/domain/store.go) · [Aggregate conventions](../../../server/docs/domain.md)

```go
// RolloutClaim binds one worker to the rollout version it read. WakeSequence
// identifies the notifications this attempt can acknowledge.
type RolloutClaim struct {
	ID           RolloutID
	Token        ClaimToken
	BaseVersion  int64
	WakeSequence int64
}

type RolloutRepository interface {
	Create(context.Context, *Rollout) error // Creates an initially due rollout.
	Get(context.Context, RolloutID) (*Rollout, error)
	Update(context.Context, *Rollout, RolloutClaim) error
	Delete(context.Context, RolloutID, int64) error // Checks the loaded version.

	Claim(context.Context, ClaimOptions) (*Rollout, RolloutClaim, error)
	Wake(context.Context, RolloutID) (bool, error) // Reports whether it found a live schedule.
}
```

Fulfillment keeps ordinary create, get, update, and delete operations. Each aggregate update checks its loaded storage version or takes a write lock before reading. Fulfillment's `Get` reads under that lock in a write transaction. Use the domain generation to identify desired inputs and a storage version to detect competing RMW writes, including ones at the same generation. A worker's claimed `Update` also checks its token. The repository persists decisions made on Rollout. Admission, switching, completion and parking are domain behaviors.

### Create and edit

```go
// The caller has recorded the first intent and derived f's strategies from it.
func persistManaged(ctx context.Context, tx Tx, resource *ExtensionResource, f *Fulfillment) error {
	if err := tx.Fulfillments().Create(ctx, f); err != nil {
		return err
	}
	if err := tx.ExtensionResources().Create(ctx, resource); err != nil {
		return err
	}
	rollout, err := NewRollout(f)
	if err != nil {
		return err
	}
	return tx.Rollouts().Create(ctx, rollout)
}

// f was loaded and changed in this transaction. A resource edit also saves
// its new intent here.
func persistDesired(ctx context.Context, tx Tx, f *Fulfillment) error {
	if err := tx.Fulfillments().Update(ctx, f); err != nil {
		return err
	}
	woke, err := tx.Rollouts().Wake(ctx, RolloutID(f.ID()))
	if err != nil {
		return err
	}
	if !woke {
		return ErrNotFound
	}
	return nil
}
```

A successful create makes the Resource, Fulfillment, and unclaimed, ready Rollout readable together. The first claim happens after commit. A process-local notification can reduce latency. Startup and periodic due scans recover after a lost notification. An edit writes the desired state and wakes by key without loading the rollout plan. The edit rolls back if its wake finds no live schedule.

### Claim and advance

In one short transaction, `Claim` selects an eligible Rollout, grants its lease, and returns the normal `*Rollout` together with its `RolloutClaim`. The claim records the incarnation, base version, token, and wake sequence read in that transaction. After the claim commits, the worker can use the aggregate's ordinary methods while gathering inputs and computing its decision. Only that holder can advance the plan, gates, admissions, waits, or completion coverage. Fulfillment edits and Delivery reports may change the worker's evidence and wake the Rollout independently.

This is a narrow exception to the usual transaction-scoped aggregate lifetime. The claimed Rollout owns its in-memory state, including mutable slices and maps, and has no open transaction, lazy database reader, or borrowed row buffers. Keep the instance and its original claim together for one turn. If the claim transaction fails, discard both. Ordinary `Get` retains its transaction-scoped semantics.

```go
func (w *Worker) runTurn(ctx context.Context, opts ClaimOptions) error {
	claimTx, err := w.store.Begin(ctx)
	if err != nil {
		return err
	}
	defer claimTx.RollbackOnExit()
	r, claim, err := claimTx.Rollouts().Claim(ctx, opts)
	if err != nil {
		return err
	}
	if err := claimTx.Commit(); err != nil {
		return err
	}

	inputs, err := w.loadInputs(ctx, r)
	if err != nil {
		return err
	}
	effects, err := r.Advance(inputs) // Also sets the next wait or completion.
	if err != nil {
		return err
	}
	// A dispatch here sends an operation from an earlier committed admission.

	tx, err := w.store.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.RollbackOnExit()
	if err := tx.Rollouts().Update(ctx, r, claim); err != nil {
		return err
	}
	for _, admission := range effects.Admissions {
		if err := tx.Deliveries().Admit(ctx, admission); err != nil {
			return err
		}
	}
	return tx.Commit()
}
```

The save transaction checks the original claim, writes the new checkpoint and delivery admissions, sets the next wake or deadline, and consumes the token atomically. Discard the detached instance when the turn ends. On a conflict, discard its pending admissions too. A retry starts with a fresh claim and recomputes the decision from the Rollout returned by that claim.

`Admit` preserves an existing operation's payload and progress on retry and rejects an incompatible use of its identity. A later turn can send a committed pending Delivery outside the transaction. Process loss before the send leaves it due. Loss after the send can repeat the same operation. Acceptance transfers responsibility for completing it to the addon. [Delivery recovery model](../../../server/models/fulfillment-delivery/README.md)

### Report and wake

```go
func recordReport(ctx context.Context, tx Tx, report DeliveryReport) error {
	d, err := tx.Deliveries().GetForReport(ctx, report.DeliveryID)
	if err != nil {
		return err
	}
	changed, err := d.ApplyReport(report) // Checks generation and transition.
	if err != nil || !changed {
		return err
	}
	if err := tx.Deliveries().Update(ctx, d); err != nil {
		return err
	}
	_, err = tx.Rollouts().Wake(ctx, d.RolloutID())
	return err
}
```

Load only the information needed for a report. Save its outcome and wake the live owning incarnation in the same transaction. The worker correlates evidence with the actual admitted target, operation and generation. During `complete_all` a valid report can be older than the latest desired generation. A retained Delivery can accept a late report after retirement. Waking a missing or retired Rollout is a no-op and cannot recreate it. A live, converged Rollout remains eligible for a new wake.

The examples show domain call order. The Go report service wakes the schedule using the immutable owner key before it locks and updates Delivery. A duplicate or obsolete report rolls that wake back. The worker takes the schedule lock before inserting admissions, in the same order as the report. SQLite keeps these writes short because it serializes writers at the database level.

## A wake concurrent with a save

The base version protects the aggregate's read/modify/write cycle. The token identifies the worker entitled to commit. The wake sequence identifies the notifications this turn can consume. `Wake` advances that sequence while preserving the execution version and current token.

| Concurrent event                                                                 | Result at `Update`                                                                                           |
| -------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------ |
| A Fulfillment edit or Delivery report advances only the wake sequence            | Save the decision, consume the claim, and leave another turn due immediately.                                |
| The lease expires and the original holder saves before takeover                  | Accept the save if the live incarnation, base version and token still match. Expiry makes takeover possible. |
| A replacement worker claims the same execution version                           | Reject the entire turn because the token changed.                                                            |
| The execution version changed, or the claimed incarnation was retired or deleted | Reject the entire turn, including its admissions. A later incarnation has its own identity.                  |

1. A worker claims rollout version 5 at wake sequence 10. It sees an accepted Delivery and decides to park for its terminal outcome.
2. The terminal report commits. Its wake increments the sequence to 11 and makes the key due, preserving the worker's token.
3. In its save transaction, the worker checks rollout identity, version 5 and token. It can commit the checkpoint it computed. Since 11 is newer than 10, it releases the claim **and leaves the Rollout due now**. The next worker observes the outcome.

If the worker parks first, the report makes it due afterwards. The same ordering applies when the worker records completion. Keep outstanding absolute deadlines in the checkpoint so an intervening wake cannot reset a weeks-long wait. An explicit release after a failed attempt checks that attempt's token and preserves the due state. After a crash, lease expiry makes the work discoverable again.

## Storage and implementation checks

Start with indexed scheduling fields for eligible time, token, lease and wake sequence, and a versioned execution checkpoint. A JSON column can hold a strategy's private state with a strategy identity and format version. Fleet owns correlation of admissions, executing input references, and recovery deadlines. An addon upgrade must resume or migrate checkpoints already asleep. Large plans, immutable manifest bodies and target sets can live behind references. A wake should update a narrow row. A retry for one target should read its payload without fetching every delivery body. These choices work in a single SQLite process and allow PostgreSQL workers to claim unrelated Rollouts independently.

The opt-in implementation uses the [Rollout repository](../../../server/internal/domain/repository.go), [turn decisions](../../../server/internal/domain/rollout_turn.go), [turn persistence](../../../server/internal/infrastructure/rolloutsql/repository.go), and [report service](../../../server/internal/application/delivery_report_service.go). The adapters preserve delivery identities, outstanding leases, and deadlines across migration. Existing resource views and filters project Rollout status using the existing API fields. The prototype keeps one current delivery per target and uses direct transaction-bound wakes. A future journal subscriber could durably hand off the same wake with its cursor. Revisiting create visibility would be a separate API decision. [Journal handoff](change_journal.md#transactional-handoff-to-work-items)

Exercise the following interleavings against both SQLite and PostgreSQL with a deterministic clock.

- Roll back a create or a report transaction. None of its derived records or wakes survive. Crash after a successful create and recover the first turn without waiting for a lease granted during create.
- Advance the returned Rollout after its claim transaction closes and save it in a fresh transaction. After lease expiry, race the original worker's save against a replacement's claim in both orders. A replaced token, changed base version, or retired incarnation must reject the whole admission batch. A second save with a consumed token must also fail.
- Run report-before-park and park-before-report. After reopening the database the wake is discoverable in both orders. Repeated reports and retries preserve delivery identity, original payload, and transition time.
- Advance desired generation during a batch. Check both conflict policies, explicit static placement expansion after convergence, late completion for older coverage, and retirement followed by a late report.

Use the three Quint models as correctness references. The scheduler checks that a valid claim can commit while preserving a concurrent wake and that a replacement token excludes the old worker. The admission model separates observation from commit. It checks that sampled evidence justifies the decision and that fair worker service eventually processes each input revision or a later one. The delivery model covers acknowledgement and recovery. The canary races, changes to resolved membership at the same generation, and retryable acknowledgement errors exercise future designs in Quint. The Go prototype exercises immediate rollouts and uses hand-written storage scenarios. Automatic trace replay is a separate follow-up. [Scheduler](../../../server/models/scheduler/README.md) · [Rollout admission](../../../server/models/rollout-admission/README.md) · [Go storage contract](../../../server/internal/domain/workrepotest/contract.go)
