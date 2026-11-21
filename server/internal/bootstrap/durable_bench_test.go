package bootstrap

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wfbackend "github.com/cschleiden/go-workflows/backend"
	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/addon/scripted"
	"github.com/stolostron/ocm-fleet/server/internal/application"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

const (
	benchRetry         = 250 * time.Millisecond
	benchScan          = 100 * time.Millisecond
	benchRecoveryLease = 500 * time.Millisecond
	crashMarker        = "FLEET RESOURCE COMMITTED"
	crashModeEnv       = "OCM_RM_DURABLE_CRASH_MODE"
	crashDBEnv         = "OCM_RM_DURABLE_CRASH_DB"
	crashDialectEnv    = "OCM_RM_DURABLE_CRASH_DIALECT"
)

func TestMeasureDurableFulfillment(t *testing.T) {
	mode := os.Getenv("OCM_RM_DURABLE_BENCH")
	if mode == "" {
		t.Skip("run via server:bench-durable-fulfillment")
	}
	n := 100
	if mode == "traffic" {
		n = 12
	}
	if override := os.Getenv("OCM_RM_DURABLE_BENCH_SAMPLES"); override != "" {
		var err error
		n, err = strconv.Atoi(override)
		require.NoError(t, err)
		require.Positive(t, n)
	}
	for _, dialect := range []string{"sqlite", "postgres"} {
		for _, strategy := range []string{"workflows", "ready", "reserved"} {
			if mode != "recovery" {
				t.Run(dialect+"/"+strategy+"/timing", func(t *testing.T) {
					measureDurableFulfillment(t, dialect, strategy, n, mode == "traffic")
				})
			}
			if mode != "traffic" {
				t.Run(dialect+"/"+strategy+"/process-loss", func(t *testing.T) {
					measureProcessLoss(t, dialect, strategy)
				})
			}
		}
	}
}

func measureDurableFulfillment(t *testing.T, dialect, strategy string, n int, measureRetry bool) {
	database, _ := durableTestDB(t, dialect)
	p, err := openPersistence(database, testLogger())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.db.Close()) })
	ctx := t.Context()
	seedScriptedResource(t, ctx, p.store)
	agent := newMeasurementTarget()
	retryInterval := 30 * time.Second
	if measureRetry {
		retryInterval = benchRetry
	}
	session := openMeasurementSession(t, database, p.store, p.store, agent, strategy, 5*time.Second, retryInterval)
	session.start(t)

	samples := make([]measurementSample, 0, n)
	for i := -3; i < n; i++ {
		in := inputFor(fmt.Sprintf("measure-%d", i+3))
		start := time.Now()
		traffic := captureSQLTraffic()
		view, err := session.create.Create(ctx, in)
		response := time.Since(start)
		responseTraffic := captureSQLTraffic()
		require.NoError(t, err)
		first := awaitMeasurement(t, agent)
		retry := first
		if measureRetry {
			retry = awaitMeasurement(t, agent)
			require.Equal(t, first.id, retry.id)
			require.Equal(t, first.generation, retry.generation)
		}

		require.NoError(t, session.report.ReportResult(ctx, first.id, first.generation, domain.DeliveryResult{State: domain.DeliveryStateDelivered}))
		session.awaitCompletion(t, view.Fulfillment.ID(), first.generation)
		if i >= 0 {
			samples = append(samples, measurementSample{
				response: response, dispatch: first.at.Sub(start), retry: retry.at.Sub(first.at),
				createTraffic: responseTraffic.minus(traffic), dispatchTraffic: first.traffic.minus(traffic),
				retryTraffic: retry.traffic.minus(first.traffic),
			})
		}
	}

	t.Logf("samples=%d response_ms=%s first_dispatch_ms=%s",
		n, percentilePair(samples, func(s measurementSample) time.Duration { return s.response }),
		percentilePair(samples, func(s measurementSample) time.Duration { return s.dispatch }))
	if !measureRetry {
		return
	}
	t.Logf("retry_ms=%s", percentilePair(samples, func(s measurementSample) time.Duration { return s.retry }))
	for _, window := range []struct {
		name string
		get  func(measurementSample) sqlTraffic
	}{
		{"through-response", func(s measurementSample) sqlTraffic { return s.createTraffic }},
		{"through-first-dispatch", func(s measurementSample) sqlTraffic { return s.dispatchTraffic }},
		{"between-dispatch-and-retry", func(s measurementSample) sqlTraffic { return s.retryTraffic }},
	} {
		logTraffic(t, window.name, samples, window.get)
	}
}

func measureProcessLoss(t *testing.T, dialect, strategy string) {
	database, _ := durableTestDB(t, dialect)
	p, err := openPersistence(database, testLogger())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.db.Close()) })
	seedScriptedResource(t, t.Context(), p.store)

	lostAt := crashRequestProcess(t, database, dialect, strategy)
	creator := application.NewExtensionResourceService(p.store, nil, nil, nil, nil)
	view, err := creator.Get(t.Context(), scripted.ResourceType, inputFor("crash").Name)
	require.NoError(t, err, "resource and first intent survived the killed process")
	require.Equal(t, domain.IntentVersion(1), view.Intent.Version)
	agent := newMeasurementTarget()
	duplicates := make(chan struct{}, 1)
	probe := retryProbeStore{Store: p.store, duplicates: duplicates}
	session := openMeasurementSession(t, database, p.store, probe, agent, strategy, benchRecoveryLease, benchRetry)
	session.start(t)

	if strategy == "workflows" {
		// The committed resource is absent from the activity history. The
		// replacement retries the activity and finds a duplicate resource.
		select {
		case <-duplicates:
			t.Logf("replayed persist hit the existing resource after %s", time.Since(lostAt))
		case <-time.After(10 * time.Second):
			t.Fatal("replacement did not retry the create activity")
		}
		select {
		case attempt := <-agent.calls:
			t.Fatalf("unexpected dispatch for interrupted legacy activity: %+v", attempt)
		case <-time.After(3 * time.Second):
			t.Logf("first dispatch unavailable after %s from process kill", time.Since(lostAt))
		}
		return
	}

	first := awaitMeasurement(t, agent)
	t.Logf("first dispatch after process kill: %s", first.at.Sub(lostAt))
	require.NoError(t, session.report.ReportResult(t.Context(), first.id, first.generation, domain.DeliveryResult{State: domain.DeliveryStateDelivered}))
	session.awaitCompletion(t, view.Fulfillment.ID(), first.generation)
}

func crashRequestProcess(t *testing.T, database Database, dialect, strategy string) time.Time {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	executable, err := os.Executable()
	require.NoError(t, err)
	var location string
	switch db := database.(type) {
	case SQLite:
		location = db.Path
	case Postgres:
		location = db.DriverDSN
	}
	child := exec.CommandContext(ctx, executable, "-test.run=^TestDurableCreateCrashChild$", "-test.v")
	child.Env = append(os.Environ(), crashModeEnv+"="+strategy, crashDBEnv+"="+location, crashDialectEnv+"="+dialect)
	log, err := child.StdoutPipe()
	require.NoError(t, err)
	child.Stderr = child.Stdout
	require.NoError(t, child.Start())

	var beforeCommit []string
	scanner := bufio.NewScanner(log)
	for scanner.Scan() {
		if scanner.Text() == crashMarker {
			at := time.Now()
			require.NoError(t, child.Process.Kill())
			var exit *exec.ExitError
			require.ErrorAs(t, child.Wait(), &exit)
			return at
		}
		beforeCommit = append(beforeCommit, scanner.Text())
	}
	err = child.Wait()
	t.Fatalf("child missed the commit boundary: %v\n%s", err, strings.Join(beforeCommit, "\n"))
	return time.Time{}
}

// TestDurableCreateCrashChild is the request process for the process-loss
// measurement. The parent kills it between the real SQL commit and the handoff.
func TestDurableCreateCrashChild(t *testing.T) {
	strategy := os.Getenv(crashModeEnv)
	if strategy == "" {
		t.Skip("subprocess entry point")
	}
	location := os.Getenv(crashDBEnv)
	var database Database = SQLite{Path: location}
	if os.Getenv(crashDialectEnv) == "postgres" {
		pg, err := parsePostgresURL(location)
		require.NoError(t, err)
		database = pg
	}
	p, err := openPersistence(database, testLogger())
	require.NoError(t, err)
	defer p.db.Close()
	intercepted := commitStore{Store: p.store, commit: func(tx domain.Tx) error {
		if err := tx.Commit(); err != nil {
			return err
		}
		fmt.Fprintln(os.Stdout, crashMarker)
		<-t.Context().Done()
		return t.Context().Err()
	}}
	session := openMeasurementSession(t, database, p.store, intercepted, newMeasurementTarget(), strategy, benchRecoveryLease, benchRetry)
	if strategy == "workflows" {
		session.start(t)
	}
	_, err = session.create.Create(t.Context(), inputFor("crash"))
	t.Fatalf("create returned before process kill: %v", err)
}

type measurementSession struct {
	create *application.ExtensionResourceService
	report *application.DeliveryReportService
	run    func(*testing.T)
	store  domain.Store
}

func (s measurementSession) start(t *testing.T) { s.run(t) }

func (s measurementSession) awaitCompletion(t *testing.T, id domain.FulfillmentID, gen domain.Generation) {
	t.Helper()
	// Completion polling happens after the measured dispatch window.
	require.Eventually(t, func() bool {
		tx, err := s.store.BeginReadOnly(t.Context())
		if err != nil {
			return false
		}
		defer tx.RollbackOnExit()
		f, err := tx.Fulfillments().Get(t.Context(), id)
		return err == nil && f.ObservedGeneration() == gen
	}, 10*time.Second, 5*time.Millisecond)
}

func openMeasurementSession(t *testing.T, database Database, store, createStore domain.Store, agent *measurementTarget, strategy string, lease, retry time.Duration) measurementSession {
	t.Helper()
	if strategy == "workflows" {
		var options []wfbackend.BackendOption
		if lease == benchRecoveryLease {
			options = append(options, wfbackend.WithActivityLockTimeout(lease), wfbackend.WithWorkflowLockTimeout(lease))
		}
		reg, err := newGoWorkflowRegistry(database, testLogger(), options...)
		require.NoError(t, err)
		orchestration, err := reg.RegisterOrchestration(domain.NewOrchestrationWorkflowSpec(
			store, agent, domain.StrategyFactory{Store: store}, reg,
			domain.WithAckRetryInterval(retry),
		))
		require.NoError(t, err)
		create, err := reg.RegisterCreateManagedResource(&domain.CreateManagedResourceWorkflowSpec{
			Store: createStore, Orchestration: orchestration,
		})
		require.NoError(t, err)
		return measurementSession{
			create: application.NewExtensionResourceService(store, create, nil, nil, nil),
			report: application.NewDeliveryReportService(store, reg),
			run: func(t *testing.T) {
				require.NoError(t, reg.Start(t.Context()))
				t.Cleanup(func() {
					ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
					defer cancel()
					require.NoError(t, reg.Close(ctx))
				})
			},
			store: store,
		}
	}

	worker := application.DurableFulfillmentWorker{Store: store, Delivery: agent, Lease: lease, RetryDelay: retry}
	executor := application.NewDurableExecutor(worker, 4, benchScan, strategy == "reserved", func(err error) {
		t.Errorf("durable executor: %v", err)
	})
	return measurementSession{
		create: application.NewExtensionResourceService(createStore, nil, nil, nil, nil,
			application.WithDurableManagedResource(scripted.ResourceType, executor)),
		report: application.NewDeliveryReportService(store, nil, application.WithDurableReportWake(executor.Notify)),
		run: func(t *testing.T) {
			done := make(chan struct{})
			go func() {
				defer close(done)
				executor.Run(t.Context())
			}()
			t.Cleanup(func() { <-done })
		},
		store: store,
	}
}

type measurementSample struct {
	response, dispatch, retry                    time.Duration
	createTraffic, dispatchTraffic, retryTraffic sqlTraffic
}

type measuredDispatch struct {
	at         time.Time
	id         domain.DeliveryID
	generation domain.Generation
	traffic    sqlTraffic
}

type measurementTarget struct {
	calls chan measuredDispatch
}

func newMeasurementTarget() *measurementTarget {
	return &measurementTarget{calls: make(chan measuredDispatch, 8)}
}

func (a *measurementTarget) Deliver(ctx context.Context, _ domain.TargetInfo, id domain.DeliveryID, _ []domain.Manifest, _ domain.DeliveryAuth, _ *domain.Attestation, gen domain.Generation) error {
	select {
	case a.calls <- measuredDispatch{at: time.Now(), id: id, generation: gen, traffic: captureSQLTraffic()}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (*measurementTarget) Remove(context.Context, domain.TargetInfo, domain.DeliveryID, []domain.Manifest, domain.DeliveryAuth, *domain.Attestation, domain.Generation) error {
	return errors.New("measurement target only delivers")
}

func awaitMeasurement(t *testing.T, agent *measurementTarget) measuredDispatch {
	t.Helper()
	select {
	case d := <-agent.calls:
		return d
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for delivery")
		return measuredDispatch{}
	}
}

func percentilePair(samples []measurementSample, value func(measurementSample) time.Duration) string {
	values := make([]time.Duration, len(samples))
	for i, s := range samples {
		values[i] = value(s)
	}
	slices.Sort(values)
	at := func(p float64) string {
		v := values[int(math.Ceil(p*float64(len(values))))-1]
		return strconv.FormatFloat(float64(v)/float64(time.Millisecond), 'f', 3, 64)
	}
	return at(.50) + "/" + at(.99)
}

type retryProbeStore struct {
	domain.Store
	duplicates chan struct{}
}

func (s retryProbeStore) Begin(ctx context.Context) (domain.Tx, error) {
	tx, err := s.Store.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return retryProbeTx{Tx: tx, duplicates: s.duplicates}, nil
}

type retryProbeTx struct {
	domain.Tx
	duplicates chan struct{}
}

func (tx retryProbeTx) ExtensionResources() domain.ExtensionResourceRepository {
	return retryProbeResources{ExtensionResourceRepository: tx.Tx.ExtensionResources(), duplicates: tx.duplicates}
}

type retryProbeResources struct {
	domain.ExtensionResourceRepository
	duplicates chan struct{}
}

func (r retryProbeResources) Create(ctx context.Context, resource *domain.ExtensionResource) error {
	err := r.ExtensionResourceRepository.Create(ctx, resource)
	if errors.Is(err, domain.ErrAlreadyExists) {
		select {
		case r.duplicates <- struct{}{}:
		default:
		}
	}
	return err
}

// Counts include polling and attempted statements inside each wall-clock
// window. One pgx frontend flush may carry several PostgreSQL messages.
type sqlTraffic struct {
	begins, commits, rollbacks, statements, writes, postgresFlushes int64
}

var measuredDB struct {
	begins, commits, rollbacks, statements, writes, postgresFlushes atomic.Int64
}

func captureSQLTraffic() sqlTraffic {
	return sqlTraffic{
		begins: measuredDB.begins.Load(), commits: measuredDB.commits.Load(),
		rollbacks: measuredDB.rollbacks.Load(), statements: measuredDB.statements.Load(),
		writes: measuredDB.writes.Load(), postgresFlushes: measuredDB.postgresFlushes.Load(),
	}
}

func (s sqlTraffic) minus(prior sqlTraffic) sqlTraffic {
	return sqlTraffic{
		begins: s.begins - prior.begins, commits: s.commits - prior.commits,
		rollbacks: s.rollbacks - prior.rollbacks, statements: s.statements - prior.statements,
		writes: s.writes - prior.writes, postgresFlushes: s.postgresFlushes - prior.postgresFlushes,
	}
}

func logTraffic(t *testing.T, name string, samples []measurementSample, get func(measurementSample) sqlTraffic) {
	t.Helper()
	var total sqlTraffic
	for _, sample := range samples {
		x := get(sample)
		total.begins += x.begins
		total.commits += x.commits
		total.rollbacks += x.rollbacks
		total.statements += x.statements
		total.writes += x.writes
		total.postgresFlushes += x.postgresFlushes
	}
	if total.begins == 0 {
		return
	}
	n := float64(len(samples))
	t.Logf("%s avg begins=%.2f commits=%.2f rollbacks=%.2f statements=%.2f writes=%.2f driver_requests=%.2f pgx_flushes=%.2f",
		name, float64(total.begins)/n, float64(total.commits)/n, float64(total.rollbacks)/n,
		float64(total.statements)/n, float64(total.writes)/n,
		float64(total.begins+total.commits+total.rollbacks+total.statements)/n, float64(total.postgresFlushes)/n)
}
