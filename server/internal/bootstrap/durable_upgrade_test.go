package bootstrap

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/addon/scripted"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

func TestDurableFulfillmentUpgradesExistingRollouts(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			f := newDurableFixture(t, dialect)
			failed := seedOldDelivery(f, "old-failure", domain.DeliveryStateFailed)
			waiting := seedOldDelivery(f, "old-retry", domain.DeliveryStatePending)
			leased := seedOldDelivery(f, "old-lease", domain.DeliveryStatePending)
			completedDelivery := seedOldDelivery(f, "old-completion", domain.DeliveryStateDelivered)
			f.write(func(tx domain.Tx) {
				aggregate, err := tx.Fulfillments().Get(f.ctx, completedDelivery.FulfillmentID())
				require.NoError(t, err)
				aggregate.ApplyReconciliationResult(domain.ReconciliationResult{
					State: domain.FulfillmentStateActive, ResolvedTargets: []domain.TargetID{scripted.TargetID},
				})
				aggregate.CompleteReconciliation(completedDelivery.Generation(), f.now())
				require.NoError(t, tx.Fulfillments().Update(f.ctx, aggregate))
			})

			dbDialect := goose.DialectSQLite3
			oldVersion := int64(2)
			if dialect == "postgres" {
				dbDialect = goose.DialectPostgres
				oldVersion = 3
			}
			migrations := os.DirFS(filepath.Join("..", "infrastructure", dialect, "migrations"))
			provider, err := goose.NewProvider(dbDialect, f.db, migrations)
			require.NoError(t, err)
			_, err = provider.DownTo(f.ctx, oldVersion)
			require.NoError(t, err)
			deadline := f.now().Add(longWait)
			for _, row := range []struct {
				delivery domain.Delivery
				dueAt    time.Time
				retryAt  *int64
				message  string
				complete bool
			}{
				{delivery: failed, dueAt: f.now(), message: "recorded by the original prototype"},
				{delivery: waiting, dueAt: deadline, retryAt: new(deadline.UnixMicro())},
				{delivery: leased, dueAt: f.now()},
				{delivery: completedDelivery, complete: true},
			} {
				_, err := f.db.ExecContext(f.ctx, `
					INSERT INTO fulfillment_rollouts (fulfillment_id, generation, delivery_id, retry_at, result_message, complete)
					VALUES ($1, $2, $3, $4, $5, $6)`,
					row.delivery.FulfillmentID(), row.delivery.Generation(), row.delivery.ID(), row.retryAt, row.message, row.complete)
				require.NoError(t, err)
				if row.complete {
					continue
				}
				_, err = f.db.ExecContext(f.ctx, `
					INSERT INTO fulfillment_work (fulfillment_id, generation, revision, due_at)
					VALUES ($1, $2, 2, $3)`,
					row.delivery.FulfillmentID(), row.delivery.Generation(), row.dueAt.UnixMicro())
				require.NoError(t, err)
			}
			_, err = f.db.ExecContext(f.ctx, `UPDATE fulfillment_work SET token = $1, lease_until = $2 WHERE fulfillment_id = $3`,
				"before-upgrade", f.now().Add(testLease).UnixMicro(), leased.FulfillmentID())
			require.NoError(t, err)
			_, err = provider.Up(f.ctx)
			require.NoError(t, err)

			f.turn()
			completed := f.fulfillment(failed.FulfillmentID())
			observed := f.rollout(failed.FulfillmentID()).ObservedInputs()
			require.Equal(t, failed.Generation(), observed.Generation)
			require.Equal(t, completed.ManifestStrategyVersion(), observed.ManifestVersion)
			require.Equal(t, completed.PlacementStrategyVersion(), observed.PlacementVersion)
			require.Equal(t, "recorded by the original prototype", completed.StatusReason())
			require.Equal(t, completed.StatusReason(), f.delivery(failed.ID()).ResultMessage())
			f.completed(completedDelivery.FulfillmentID(), completedDelivery.Generation())
			f.write(func(tx domain.Tx) {
				woke, err := tx.Rollouts().Wake(f.ctx, completedDelivery.RolloutID())
				require.NoError(t, err)
				require.True(t, woke)
			})
			f.turn()
			f.noClaim()
			require.Equal(t, domain.ClaimToken("before-upgrade"), f.item(leased.FulfillmentID()).Token)
			f.advance(testLease)
			f.turn()
			require.Equal(t, leased.ID(), f.agent.attempt(0).id)
			f.report(f.agent.attempt(0), domain.DeliveryStateDelivered)
			f.turn()
			require.Equal(t, deadline.UnixMicro(), f.retryAt(waiting.FulfillmentID()))
			f.advance(longWait - testLease)
			f.turn()
			require.Equal(t, waiting.ID(), f.agent.attempt(1).id)
			require.Equal(t, waiting.Generation(), f.agent.attempt(1).generation)
		})
	}
}

func seedOldDelivery(f *durableFixture, name string, state domain.DeliveryState) domain.Delivery {
	f.t.Helper()
	var d domain.Delivery
	f.write(func(tx domain.Tx) {
		def, err := tx.ExtensionResources().GetType(f.ctx, scripted.ResourceType)
		require.NoError(f.t, err)
		input := inputFor(name)
		view, err := domain.PersistManagedResource(f.ctx, tx, domain.CreateManagedResourceInput{
			ResourceType: input.ResourceType, Name: input.Name, Spec: input.Spec, TypeDef: def,
		}, f.now())
		require.NoError(f.t, err)
		fulfillment := view.Fulfillment
		manifests, err := domain.GenerateManagedResourceManifests(f.ctx, tx.ExtensionResources(), fulfillment.ManifestStrategy().IntentRef)
		require.NoError(f.t, err)
		id := domain.DeliveryID(string(fulfillment.ID()) + ":" + string(scripted.TargetID))
		d = domain.NewDelivery(id, fulfillment.ID(), scripted.TargetID, manifests, fulfillment.Generation(), f.now())
		require.NoError(f.t, d.TransitionTo(state, f.now()))
		require.NoError(f.t, tx.Deliveries().Put(f.ctx, d))
	})
	return d
}
