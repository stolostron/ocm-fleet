package sqlite_test

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/stolostron/ocm-fleet/server/internal/domain"
	"github.com/stolostron/ocm-fleet/server/internal/domain/workrepotest"
	"github.com/stolostron/ocm-fleet/server/internal/infrastructure/sqlite"
)

func TestRolloutRepository(t *testing.T) {
	workrepotest.Run(t, func(t *testing.T, now func() time.Time) domain.Store {
		db, err := sqlite.Open(filepath.Join(t.TempDir(), "fleet.db"))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, db.Close()) })
		return &sqlite.Store{DB: db, WorkClock: now}
	})
}
