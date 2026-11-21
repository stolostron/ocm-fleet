package bootstrap

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/addon/scripted"
	"github.com/stolostron/ocm-fleet/server/internal/application"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
	pgstore "github.com/stolostron/ocm-fleet/server/internal/infrastructure/postgres"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/sqlite"
)

const (
	testLease = time.Minute
	longWait  = 21 * 24 * time.Hour
)

var testEpoch = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

func TestMain(m *testing.M) {
	code := m.Run()
	pgstore.TerminateTestContainer()
	os.Exit(code)
}

func TestDurableFulfillmentScenarios(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			for _, test := range []struct {
				name string
				run  func(*durableFixture)
			}{
				{"AtomicCreateAndReport", testAtomicCreateAndReport},
				{"ReportBeforePark", testReportBeforePark},
				{"ReportDuringWaitAndIndependentWork", testReportDuringWait},
				{"ConcurrentClaims", testConcurrentClaims},
				{"ExternalSuccessBeforeCheckpoint", testExternalSuccessBeforeCheckpoint},
				{"TimerSurvivesRestart", testTimerSurvivesRestart},
				{"GenerationChange", testGenerationChange},
				{"DeleteAndRecreate", testDeleteAndRecreate},
			} {
				t.Run(test.name, func(t *testing.T) { test.run(newDurableFixture(t, dialect)) })
			}
			for _, eager := range []bool{false, true} {
				t.Run(fmt.Sprintf("LostRequestPod/eager=%t", eager), func(t *testing.T) {
					testLostRequestPod(newDurableFixture(t, dialect), eager)
				})
			}
		})
	}
}

func testAtomicCreateAndReport(f *durableFixture) {
	errAborted := errors.New("commit aborted")
	abort := func(tx domain.Tx) error {
		if err := tx.Rollback(); err != nil {
			return err
		}
		return errAborted
	}
	store := commitStore{Store: f.store, commit: abort}
	executor := f.executor(true, time.Hour)
	_, err := f.creator(store, executor).Create(f.ctx, inputFor("aborted"))
	require.ErrorIs(f.t, err, errAborted)
	for _, table := range []string{"extension_resources", "resource_intents", "fulfillments", "fulfillment_rollouts", "fulfillment_work"} {
		var count int
		require.NoError(f.t, f.db.QueryRowContext(f.ctx, "SELECT count(*) FROM "+table).Scan(&count))
		require.Zero(f.t, count, table)
	}

	// A rollback returns the reserved slot. A second create can claim in its
	// transaction, and unrelated work falls back to ready when the slot is full.
	creator := f.creator(f.store, executor)
	id := f.create(creator, "first").Fulfillment.ID()
	_, err = creator.Delete(f.ctx, scripted.ResourceType, inputFor("first").Name)
	require.ErrorIs(f.t, err, domain.ErrUnimplemented)
	require.NotEmpty(f.t, f.item(id).Token)
	other := f.create(creator, "second").Fulfillment.ID()
	require.Empty(f.t, f.item(other).Token)

	f.turn()
	f.turn()
	attempt := f.agent.attempt(0)
	before := f.item(other)
	reports := application.NewDeliveryReportService(store, nil)
	err = reports.ReportResult(f.ctx, attempt.id, attempt.generation, domain.DeliveryResult{
		State: domain.DeliveryStateFailed, Message: "persistent message",
	})
	require.ErrorIs(f.t, err, errAborted)
	require.Equal(f.t, before, f.item(other))
	require.Equal(f.t, domain.DeliveryStatePending, f.delivery(attempt.id).State())
	require.Empty(f.t, f.checkpoint(other).ResultMessage)

	require.NoError(f.t, f.reporter.ReportResult(f.ctx, attempt.id, attempt.generation, domain.DeliveryResult{
		State: domain.DeliveryStateFailed, Message: "persistent message",
	}))
	require.Equal(f.t, before.Revision+1, f.item(other).Revision)
	f.turn()
	view, err := creator.Get(f.ctx, scripted.ResourceType, inputFor("second").Name)
	require.NoError(f.t, err)
	require.Equal(f.t, domain.FulfillmentStateFailed, view.Fulfillment.State())
	require.Equal(f.t, "persistent message", view.Fulfillment.StatusReason())
}

func testLostRequestPod(f *durableFixture, eager bool) {
	errLost := errors.New("process disappeared after database commit")
	crashed := commitStore{Store: f.store, commit: func(tx domain.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		return errLost
	}}
	// The database commits and the process loses its response before it can
	// hand the committed claim or ready hint to a local executor.
	creator := f.creator(crashed, f.executor(eager, time.Hour))
	_, err := creator.Create(f.ctx, inputFor("lost"))
	require.ErrorIs(f.t, err, errLost)
	f.restart()
	view, err := f.creator(f.store, nil).Get(f.ctx, scripted.ResourceType, inputFor("lost").Name)
	require.NoError(f.t, err)
	id := view.Fulfillment.ID()
	require.Equal(f.t, domain.IntentVersion(1), view.Intent.Version)
	require.Contains(f.t, string(view.Intent.Spec), "example")
	require.Equal(f.t, view.Fulfillment.Generation(), f.checkpoint(id).Generation)
	if eager {
		require.NotEmpty(f.t, f.item(id).Token)
		f.noClaim()
		f.advance(testLease)
	} else {
		require.Empty(f.t, f.item(id).Token)
	}

	// The replacement receives no local notification for the old create.
	// A startup scan is enough even with the periodic timer set an hour away.
	ctx, cancel := context.WithCancel(f.ctx)
	executor := f.executor(false, time.Hour)
	done := make(chan struct{})
	go func() {
		defer close(done)
		executor.Run(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()
	select {
	case <-f.agent.calls:
	case <-f.ctx.Done():
		f.t.Fatal("startup scan did not dispatch work")
	}
}

func testReportBeforePark(f *durableFixture) {
	id := f.start("early")
	claim, continueTurn, done := f.pauseDispatch()
	d := f.agent.attempt(0)
	f.report(d, domain.DeliveryStateDelivered)
	woken := f.item(id)
	require.Equal(f.t, claim.Revision+1, woken.Revision)
	require.Equal(f.t, claim.Token, woken.Token)
	continueTurn()
	require.NoError(f.t, <-done)
	released := f.item(id)
	require.Empty(f.t, released.Token)
	require.Equal(f.t, woken.DueAt, released.DueAt)
	require.Nil(f.t, f.checkpoint(id).RetryAt)
	f.turn()
	f.completed(id, d.generation)
	f.report(d, domain.DeliveryStateDelivered)
	f.noClaim()
}

func testReportDuringWait(f *durableFixture) {
	waiting := f.start("waiting")
	f.turn()
	d := f.agent.attempt(0)
	require.NotNil(f.t, f.item(waiting).DueAt)
	require.NoError(f.t, f.reporter.ReportEvent(f.ctx, d.id, d.generation, domain.DeliveryEvent{Kind: domain.DeliveryEventProgress}))
	f.turn()
	require.Nil(f.t, f.item(waiting).DueAt)
	revision := f.item(waiting).Revision
	require.NoError(f.t, f.reporter.ReportEvent(f.ctx, d.id, d.generation, domain.DeliveryEvent{Kind: domain.DeliveryEventProgress}))
	require.Equal(f.t, revision, f.item(waiting).Revision)
	f.noClaim()

	other := f.start("independent")
	f.turn()
	otherDelivery := f.agent.attempt(1)
	f.report(otherDelivery, domain.DeliveryStateDelivered)
	f.turn()
	f.completed(other, otherDelivery.generation)
	require.False(f.t, f.checkpoint(waiting).Complete)
	f.report(d, domain.DeliveryStateDelivered)
	f.turn()
	f.completed(waiting, d.generation)
}

func testConcurrentClaims(f *durableFixture) {
	id := f.create(f.creator(f.store, f.executor(false, time.Hour)), "claim").Fulfillment.ID()
	start := make(chan struct{})
	results := make(chan error, 2)
	replacementWorker := f.worker(f.openReplacement())
	for _, w := range []application.DurableFulfillmentWorker{f.worker(f.store), replacementWorker} {
		go func() {
			<-start
			_, err := w.Claim(f.ctx)
			results <- err
		}()
	}
	close(start)
	errs := []error{<-results, <-results}
	if errs[0] != nil {
		errs[0], errs[1] = errs[1], errs[0]
	}
	require.NoError(f.t, errs[0])
	require.ErrorIs(f.t, errs[1], domain.ErrNotFound)
	require.NotEmpty(f.t, f.item(id).Token)
}

func testExternalSuccessBeforeCheckpoint(f *durableFixture) {
	id := f.start("retry")
	claim := f.claim()
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	resume := make(chan struct{})
	f.agent.hold = resume
	done := make(chan error, 1)
	go func() { done <- f.worker(f.store).RunTurn(ctx, claim) }()
	select {
	case <-f.agent.calls:
	case <-f.ctx.Done():
		f.t.Fatal("send never reached target")
	}
	// External success is now durable at the target, but Fleet still owns
	// only its original checkpoint. Lose the worker before that save.
	require.Equal(f.t, 1, f.agent.effectCount())
	cancel()
	require.ErrorIs(f.t, <-done, context.Canceled)
	f.agent.hold = nil
	require.Nil(f.t, f.checkpoint(id).RetryAt)
	f.restart()
	f.noClaim()
	f.advance(testLease)
	f.turn()
	require.Equal(f.t, f.agent.attempt(0), f.agent.attempt(1))
	require.Equal(f.t, 1, f.agent.effectCount())
	d := f.agent.attempt(1)
	f.report(d, domain.DeliveryStateDelivered)
	f.turn()
	f.completed(id, d.generation)
}

func testTimerSurvivesRestart(f *durableFixture) {
	f.retryDelay = longWait
	id := f.start("timer")
	f.turn()
	d := f.agent.attempt(0)
	deadline := f.now().Add(longWait)
	require.Equal(f.t, &deadline, f.item(id).DueAt)
	require.Equal(f.t, &deadline, f.checkpoint(id).RetryAt)
	f.restart()
	f.advance(longWait - time.Microsecond)
	f.noClaim()
	f.write(func(tx domain.Tx) {
		woke, err := tx.Work().Wake(f.ctx, id, d.generation)
		require.NoError(f.t, err)
		require.True(f.t, woke)
	})
	f.turn()
	f.noClaim()
	require.Equal(f.t, &deadline, f.item(id).DueAt)
	require.Len(f.t, f.agent.attempts, 1)
	f.advance(time.Microsecond)
	f.turn()
	require.Equal(f.t, d, f.agent.attempt(1))
	f.report(d, domain.DeliveryStateDelivered)
	f.turn()
	f.completed(id, d.generation)
}

func testGenerationChange(f *durableFixture) {
	id := f.start("replan")
	old, continueTurn, done := f.pauseDispatch()
	d := f.agent.attempt(0)
	require.NoError(f.t, f.worker(f.store).Reconcile(f.ctx, id))
	updated := f.item(id)
	require.Equal(f.t, old.Generation+1, updated.Generation)
	require.Equal(f.t, old.Token, updated.Token)
	f.report(d, domain.DeliveryStateDelivered)
	require.Equal(f.t, updated, f.item(id))
	f.advance(testLease)
	current := f.claim()
	continueTurn()
	require.NoError(f.t, <-done)
	require.Equal(f.t, current, f.item(id).WorkClaim)
	require.NoError(f.t, f.worker(f.store).RunTurn(f.ctx, current))
	f.turn()
	newer := f.agent.attempt(1)
	require.Equal(f.t, d.id, newer.id)
	require.Equal(f.t, d.generation+1, newer.generation)
	f.report(d, domain.DeliveryStateDelivered)
	require.Equal(f.t, domain.DeliveryStatePending, f.delivery(newer.id).State())
	f.report(newer, domain.DeliveryStateDelivered)
	f.turn()
	f.completed(id, newer.generation)
}

func testDeleteAndRecreate(f *durableFixture) {
	id := f.start("recreated")
	_, continueTurn, done := f.pauseDispatch()
	d := f.agent.attempt(0)
	creator := f.creator(f.store, f.executor(false, time.Hour))
	previous, err := creator.Get(f.ctx, scripted.ResourceType, inputFor("recreated").Name)
	require.NoError(f.t, err)

	// Model administrative retirement after cleanup using real aggregate
	// deletes in one transaction. This is the storage boundary after delivery cleanup.
	f.write(func(tx domain.Tx) {
		_, err := tx.Rollouts().Lock(f.ctx, id)
		require.NoError(f.t, err)
		require.NoError(f.t, tx.Deliveries().DeleteByFulfillment(f.ctx, id))
		require.NoError(f.t, tx.ExtensionResources().Delete(f.ctx, scripted.ResourceType.FullName(previous.Resource.Name())))
		require.NoError(f.t, tx.Fulfillments().Delete(f.ctx, id))
	})
	next := f.create(creator, "recreated")
	require.NotEqual(f.t, previous.Resource.UID(), next.Resource.UID())
	require.NotEqual(f.t, id, next.Fulfillment.ID())
	claim := f.claim()
	continueTurn()
	require.NoError(f.t, <-done)
	require.ErrorIs(f.t, f.reporter.ReportResult(f.ctx, d.id, d.generation, domain.DeliveryResult{State: domain.DeliveryStateDelivered}), domain.ErrNotFound)
	require.Equal(f.t, claim, f.item(next.Fulfillment.ID()).WorkClaim)
	require.NoError(f.t, f.worker(f.store).RunTurn(f.ctx, claim))
	f.turn()
	newDelivery := f.agent.attempt(1)
	require.NotEqual(f.t, d.id, newDelivery.id)
	f.report(newDelivery, domain.DeliveryStateDelivered)
	f.turn()
	f.completed(next.Fulfillment.ID(), newDelivery.generation)
}

type durableFixture struct {
	t          *testing.T
	ctx        context.Context
	database   Database
	db         *sql.DB
	store      domain.Store
	agent      *testDeliveryTarget
	reporter   *application.DeliveryReportService
	ticks      atomic.Int64
	retryDelay time.Duration
}

func newDurableFixture(t *testing.T, dialect string) *durableFixture {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	database, db := durableTestDB(t, dialect)
	f := &durableFixture{t: t, ctx: ctx, database: database, db: db, agent: newTestDeliveryTarget(), retryDelay: time.Hour}
	f.store = f.wrap(db)
	f.reporter = application.NewDeliveryReportService(f.store, nil, application.WithDeliveryReportClock(f.now))
	seedScriptedResource(t, ctx, f.store)
	return f
}

func durableTestDB(t *testing.T, dialect string) (Database, *sql.DB) {
	t.Helper()
	if dialect == "postgres" {
		db, dsn := pgstore.OpenTestDBWithDSN(t)
		config, err := parsePostgresURL(dsn)
		require.NoError(t, err)
		return config, db
	}
	path := filepath.Join(t.TempDir(), "fleet.db")
	db, err := sqlite.Open(path)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	return SQLite{Path: path}, db
}

func seedScriptedResource(t *testing.T, ctx context.Context, store domain.Store) {
	t.Helper()
	tx, err := store.Begin(ctx)
	require.NoError(t, err)
	defer tx.RollbackOnExit()
	require.NoError(t, tx.Targets().Create(ctx, scriptedTestTarget()))
	schema := scripted.Schema()
	version, err := domain.NewAPIVersion(schema.Version)
	require.NoError(t, err)
	collection, err := domain.NewCollectionID(schema.CollectionID)
	require.NoError(t, err)
	def := domain.NewExtensionResourceType(schema.ResourceType, version, collection, testEpoch,
		domain.WithManagement(schema.Management.Relation, domain.Signature{}))
	require.NoError(t, tx.ExtensionResources().CreateType(ctx, def))
	require.NoError(t, tx.Commit())
}

func scriptedTestTarget() domain.TargetInfo {
	return domain.TargetInfoFromSnapshot(domain.TargetInfoSnapshot{
		ID: scripted.TargetID, Type: scripted.TargetType, Name: "Test delivery target",
		AcceptedManifestTypes: []domain.ManifestType{scripted.ManagedManifestType},
	})
}

func inputFor(id string) application.CreateExtensionResourceInput {
	return application.CreateExtensionResourceInput{
		ResourceType: scripted.ResourceType,
		Name:         domain.ResourceName(scripted.CollectionID + "/" + id),
		Spec:         json.RawMessage(`{"inventory":{"labels":{"example":"value"}}}`),
	}
}

func (f *durableFixture) wrap(db *sql.DB) domain.Store {
	if _, ok := f.database.(Postgres); ok {
		return &pgstore.Store{DB: db, WorkClock: f.now}
	}
	return &sqlite.Store{DB: db, WorkClock: f.now}
}

func (f *durableFixture) openReplacement() domain.Store {
	f.t.Helper()
	p, err := openPersistence(f.database, testLogger())
	require.NoError(f.t, err)
	f.t.Cleanup(func() { require.NoError(f.t, p.db.Close()) })
	return f.wrap(p.db)
}

func (f *durableFixture) restart() {
	f.t.Helper()
	require.NoError(f.t, f.db.Close())
	p, err := openPersistence(f.database, testLogger())
	require.NoError(f.t, err)
	f.db = p.db
	f.t.Cleanup(func() { require.NoError(f.t, p.db.Close()) })
	f.store = f.wrap(p.db)
	f.reporter = application.NewDeliveryReportService(f.store, nil, application.WithDeliveryReportClock(f.now))
}

func (f *durableFixture) worker(store domain.Store) application.DurableFulfillmentWorker {
	return application.DurableFulfillmentWorker{Store: store, Delivery: f.agent, Lease: testLease, RetryDelay: f.retryDelay}
}

func (f *durableFixture) executor(eager bool, scanInterval time.Duration) *application.DurableExecutor {
	return application.NewDurableExecutor(f.worker(f.store), 1, scanInterval, eager, func(err error) {
		f.t.Errorf("executor: %v", err)
	})
}

func (f *durableFixture) creator(store domain.Store, e *application.DurableExecutor) *application.ExtensionResourceService {
	return application.NewExtensionResourceService(
		store, nil, nil, nil, nil,
		application.WithDurableManagedResource(scripted.ResourceType, e),
		application.WithExtensionResourceClock(f.now),
	)
}

func (f *durableFixture) create(s *application.ExtensionResourceService, id string) domain.ExtensionResourceView {
	f.t.Helper()
	view, err := s.Create(f.ctx, inputFor(id))
	require.NoError(f.t, err)
	require.NotNil(f.t, view.Intent)
	require.NotNil(f.t, view.Fulfillment)
	return view
}

func (f *durableFixture) start(name string) domain.FulfillmentID {
	f.t.Helper()
	view := f.create(f.creator(f.store, f.executor(false, time.Hour)), name)
	f.turn() // Commit the planned delivery before opening the target call.
	return view.Fulfillment.ID()
}

func (f *durableFixture) turn() {
	f.t.Helper()
	require.NoError(f.t, f.worker(f.store).RunTurn(f.ctx, f.claim()))
}

func (f *durableFixture) claim() domain.WorkClaim {
	f.t.Helper()
	claim, err := f.worker(f.store).Claim(f.ctx)
	require.NoError(f.t, err)
	return claim
}

func (f *durableFixture) noClaim() {
	f.t.Helper()
	_, err := f.worker(f.store).Claim(f.ctx)
	require.ErrorIs(f.t, err, domain.ErrNotFound)
}

func (f *durableFixture) pauseDispatch() (domain.WorkClaim, func(), <-chan error) {
	f.t.Helper()
	claim := f.claim()
	hold := make(chan struct{})
	f.agent.hold = hold
	continueTurn := sync.OnceFunc(func() { close(hold) })
	f.t.Cleanup(continueTurn)
	done := make(chan error, 1)
	worker := f.worker(f.store)
	go func() { done <- worker.RunTurn(f.ctx, claim) }()
	select {
	case <-f.agent.calls:
	case <-f.ctx.Done():
		f.t.Fatal("send never reached target")
	}
	return claim, continueTurn, done
}

func (f *durableFixture) report(d deliveryAttempt, state domain.DeliveryState) {
	f.t.Helper()
	require.NoError(f.t, f.reporter.ReportResult(f.ctx, d.id, d.generation, domain.DeliveryResult{State: state}))
}

func (f *durableFixture) completed(id domain.FulfillmentID, generation domain.Generation) {
	f.t.Helper()
	f.read(func(tx domain.Tx) {
		checkpoint, err := tx.Rollouts().Get(f.ctx, id)
		require.NoError(f.t, err)
		require.True(f.t, checkpoint.Complete)
		aggregate, err := tx.Fulfillments().Get(f.ctx, id)
		require.NoError(f.t, err)
		require.Equal(f.t, domain.FulfillmentStateActive, aggregate.State())
		require.Equal(f.t, generation, aggregate.ObservedGeneration())
		_, err = tx.Work().Get(f.ctx, id)
		require.ErrorIs(f.t, err, domain.ErrNotFound)
	})
}

func (f *durableFixture) item(id domain.FulfillmentID) domain.WorkItem {
	f.t.Helper()
	var item domain.WorkItem
	f.read(func(tx domain.Tx) {
		var err error
		item, err = tx.Work().Get(f.ctx, id)
		require.NoError(f.t, err)
	})
	return item
}

func (f *durableFixture) checkpoint(id domain.FulfillmentID) domain.RolloutCheckpoint {
	f.t.Helper()
	var checkpoint domain.RolloutCheckpoint
	f.read(func(tx domain.Tx) {
		var err error
		checkpoint, err = tx.Rollouts().Get(f.ctx, id)
		require.NoError(f.t, err)
	})
	return checkpoint
}

func (f *durableFixture) delivery(id domain.DeliveryID) *domain.Delivery {
	f.t.Helper()
	var delivery domain.Delivery
	f.read(func(tx domain.Tx) {
		var err error
		delivery, err = tx.Deliveries().Get(f.ctx, id)
		require.NoError(f.t, err)
	})
	return &delivery
}

func (f *durableFixture) now() time.Time { return testEpoch.Add(time.Duration(f.ticks.Load())) }

func (f *durableFixture) advance(d time.Duration) { f.ticks.Add(int64(d)) }

func (f *durableFixture) read(fn func(domain.Tx)) {
	f.t.Helper()
	tx, err := f.store.BeginReadOnly(f.ctx)
	require.NoError(f.t, err)
	defer tx.RollbackOnExit()
	fn(tx)
	require.NoError(f.t, tx.Commit())
}

func (f *durableFixture) write(fn func(domain.Tx)) {
	f.t.Helper()
	tx, err := f.store.Begin(f.ctx)
	require.NoError(f.t, err)
	defer tx.RollbackOnExit()
	fn(tx)
	require.NoError(f.t, tx.Commit())
}

// commitStore lets a test stop at the commit boundary while using the real
// database, repositories, and transaction for everything else.
type commitStore struct {
	domain.Store
	commit func(domain.Tx) error
}

func (s commitStore) Begin(ctx context.Context) (domain.Tx, error) {
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return commitTx{Tx: tx, commit: s.commit}, nil
}

type commitTx struct {
	domain.Tx
	commit func(domain.Tx) error
}

func (tx commitTx) Commit() error { return tx.commit(tx.Tx) }

type deliveryAttempt struct {
	id         domain.DeliveryID
	generation domain.Generation
	payload    string
}

// testDeliveryTarget accepts each effect once and retains acceptance across
// Fleet restarts. The test can withhold reports and hold an in-flight send.
type testDeliveryTarget struct {
	mu       sync.Mutex
	attempts []deliveryAttempt
	effects  map[deliveryAttempt]struct{}
	calls    chan deliveryAttempt
	hold     <-chan struct{}
}

func newTestDeliveryTarget() *testDeliveryTarget {
	return &testDeliveryTarget{effects: make(map[deliveryAttempt]struct{}), calls: make(chan deliveryAttempt, 16)}
}

func (a *testDeliveryTarget) Deliver(ctx context.Context, _ domain.TargetInfo, id domain.DeliveryID, manifests []domain.Manifest, _ domain.DeliveryAuth, _ *domain.Attestation, generation domain.Generation) error {
	data, err := json.Marshal(manifests)
	if err != nil {
		return err
	}
	d := deliveryAttempt{id: id, generation: generation, payload: string(data)}
	a.mu.Lock()
	a.attempts = append(a.attempts, d)
	a.effects[d] = struct{}{}
	a.mu.Unlock()
	a.calls <- d
	if a.hold != nil {
		select {
		case <-a.hold:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (*testDeliveryTarget) Remove(context.Context, domain.TargetInfo, domain.DeliveryID, []domain.Manifest, domain.DeliveryAuth, *domain.Attestation, domain.Generation) error {
	return errors.New("test target only delivers")
}

func (a *testDeliveryTarget) attempt(index int) deliveryAttempt {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.attempts[index]
}

func (a *testDeliveryTarget) effectCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.effects)
}
