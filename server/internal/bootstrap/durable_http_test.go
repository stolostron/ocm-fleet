package bootstrap

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/addon/scripted"
	"github.com/stolostron/ocm-fleet/server/internal/application"
	"github.com/stolostron/ocm-fleet/server/internal/domain"
)

func TestDurableFulfillmentHTTP(t *testing.T) {
	for _, dialect := range []string{"sqlite", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			database, _ := durableTestDB(t, dialect)
			var in ConfigInput
			switch db := database.(type) {
			case SQLite:
				in.DBPath = db.Path
			case Postgres:
				in.DatabaseURL = db.DriverDSN
			}
			target := newTestDeliveryTarget()
			var reporter domain.DeliveryReporter
			srv := startTestServerWithConfig(t, in,
				WithDurableManagedResource(scripted.ResourceType, true),
				WithAddonAssembly(func(_ context.Context, deps AddonDeps) ([]AddonSpec, error) {
					reporter = deps.DeliveryReporter
					return []AddonSpec{{
						Descriptor: scripted.Descriptor(),
						Connect: application.ConnectInput{
							Agent:   target,
							Targets: []domain.TargetInfo{scriptedTestTarget()},
							Schemas: []domain.ExtensionResourceSchema{scripted.Schema()},
						},
					}}, nil
				}),
			)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			url := "http://" + srv.Endpoints().HTTP.Dial +
				"/apis/" + string(scripted.AddonID) + "/v1alpha/scriptedResources?scriptedResource_id=api"
			req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(`{"spec":{}}`))
			require.NoError(t, err)
			req.Header.Set("Authorization", "Bearer integration-test")
			req.Header.Set("Content-Type", "application/json")
			resp, err := http.DefaultClient.Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
			require.Contains(t, string(body), "scriptedResources/api")
			select {
			case delivery := <-target.calls:
				require.NoError(t, reporter.ReportResult(ctx, delivery.id, delivery.generation, domain.DeliveryResult{
					State: domain.DeliveryStateDelivered,
				}))
			case <-ctx.Done():
				t.Fatal("HTTP create did not reach the target")
			}
		})
	}
}
