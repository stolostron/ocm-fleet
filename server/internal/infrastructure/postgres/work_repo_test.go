package postgres_test

import (
	"testing"
	"time"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/internal/domain/workrepotest"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/postgres"
)

func TestRolloutRepository(t *testing.T) {
	workrepotest.Run(t, func(t *testing.T, now func() time.Time) domain.Store {
		return &postgres.Store{DB: postgres.OpenTestDB(t), WorkClock: now}
	})
}
