package db

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/rlinf/rlark/apps/rlark/astribot/network/observability"
	"github.com/stretchr/testify/require"
)

// TestNetworkObservabilityPostgres exercises the migration and immutable-window
// contract against an isolated PostgreSQL database. Set RLARK_TEST_POSTGRES_DSN
// to opt in. The test deliberately never creates or resets a schema.
func TestNetworkObservabilityPostgres(t *testing.T) {
	dsn := os.Getenv("RLARK_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("set RLARK_TEST_POSTGRES_DSN to an isolated PostgreSQL database")
	}
	cfg := DefaultConfig()
	// DSN is parsed here only for this integration-test connection.
	parsed, err := url.Parse(dsn)
	require.NoError(t, err)
	port, err := strconv.Atoi(parsed.Port())
	require.NoError(t, err)
	cfg.Host = parsed.Hostname()
	cfg.Port = port
	cfg.Database = strings.TrimPrefix(parsed.Path, "/")
	cfg.User = parsed.User.Username()
	cfg.Password, _ = parsed.User.Password()
	cfg.MaxOpenConns = 1
	db, err := Open(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, db.Close()) })
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	failedCtx, cancelFailedMigration := context.WithCancel(ctx)
	cancelFailedMigration()
	require.Error(t, db.Migrate(failedCtx), "a canceled migration attempt must be recoverable")
	secondDB, err := Open(cfg)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, secondDB.Close()) })
	var migrations sync.WaitGroup
	migrationErrors := make(chan error, 2)
	for _, client := range []*DB{db, secondDB} {
		migrations.Add(1)
		go func(client *DB) {
			defer migrations.Done()
			migrationErrors <- client.Migrate(ctx)
		}(client)
	}
	migrations.Wait()
	close(migrationErrors)
	for migrationErr := range migrationErrors {
		require.NoError(t, migrationErr)
	}

	now := time.Now().UTC().Truncate(time.Microsecond)
	source := observability.NodeRef{ClusterID: "pg-it", Name: "source", UID: uuid.NewString()}
	destination := observability.NodeRef{ClusterID: "pg-it", Name: "destination", UID: uuid.NewString()}
	batch := observability.Batch{
		Version: observability.BatchVersion, Source: source, Epoch: "e4f9d9db-a58f-4c7c-b1ca-d73746ab1001",
		Windows: []observability.Window{
			{Sequence: 1, Destination: destination, Transport: observability.DirectTCP, RouteID: "route-1", Start: now.Add(-time.Minute), End: now.Add(-time.Second), Business: &observability.BusinessWindow{}},
			{Sequence: 2, Destination: destination, Transport: observability.DirectTCP, RouteID: "route-1", Start: now.Add(-time.Minute), End: now.Add(-time.Second), Probe: &observability.ProbeWindow{TimeoutCount: 1}},
		},
	}
	failureToken := strings.ReplaceAll(uuid.NewString(), "-", "")
	functionName := "network_failure_" + failureToken
	triggerName := "network_failure_" + failureToken
	_, err = db.ExecContext(ctx, fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $body$
		BEGIN
			IF NEW.source_uid = '%s' THEN RAISE EXCEPTION 'injected telemetry write failure'; END IF;
			RETURN NEW;
		END
		$body$`, functionName, source.UID))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, fmt.Sprintf("CREATE TRIGGER %s BEFORE INSERT ON network_windows FOR EACH ROW EXECUTE FUNCTION %s()", triggerName, functionName))
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(context.Background(), fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON network_windows", triggerName))
		_, _ = db.ExecContext(context.Background(), fmt.Sprintf("DROP FUNCTION IF EXISTS %s()", functionName))
	})
	failedInsertCtx, cancelFailedInsert := context.WithCancel(ctx)
	cancelFailedInsert()
	require.Error(t, db.InsertNetworkBatch(failedInsertCtx, batch, now), "a failed write must be retryable")
	require.ErrorContains(t, db.InsertNetworkBatch(ctx, batch, now), "injected telemetry write failure")
	_, err = db.ExecContext(ctx, fmt.Sprintf("DROP TRIGGER %s ON network_windows", triggerName))
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, fmt.Sprintf("DROP FUNCTION %s()", functionName))
	require.NoError(t, err)
	require.NoError(t, db.InsertNetworkBatch(ctx, batch, now))
	require.NoError(t, db.InsertNetworkBatch(ctx, batch, now.Add(time.Second)))
	var count int
	count, err = db.NewSelect().Model((*NetworkWindow)(nil)).Where("source_uid = ?", source.UID).Count(ctx)
	require.NoError(t, err)
	require.Equal(t, 2, count, "retry must not count either window twice")

	var observations []NetworkWindow
	require.NoError(t, db.NewSelect().Model(&observations).Where("source_uid = ?", source.UID).Order("sequence ASC").Scan(ctx))
	require.Len(t, observations, 2)
	require.NotNil(t, observations[0].Window.Business, "zero business traffic is an observation")
	require.Nil(t, observations[0].Window.Probe)
	require.NotNil(t, observations[1].Window.Probe, "empty samples still represent a probe observation")
	require.Empty(t, observations[1].Window.Probe.RTTMicroseconds)
	require.Equal(t, 1, observations[1].Window.Probe.TimeoutCount)

	// A stored snapshot must exclude a later commit even when its event time
	// falls inside the snapshot's query window.
	snapshot := NetworkSnapshot{
		ID: uuid.NewString(), CapturedAt: now, ClusterID: source.ClusterID, NodeUID: source.UID,
		Inventory: []byte(`{"clusters":[],"nodes":[]}`),
	}
	require.NoError(t, db.CreateNetworkSnapshot(ctx, &snapshot))
	late := batch
	late.Epoch = "7a1af5c0-2e72-4c1e-96e5-4e0705830171"
	late.Windows = []observability.Window{{Sequence: 3, Destination: destination, Transport: observability.DirectTCP, RouteID: "route-late", Start: now.Add(-time.Minute), End: now.Add(-time.Second), Business: &observability.BusinessWindow{UpBytes: 91}}}
	require.NoError(t, db.InsertNetworkBatch(ctx, late, now))
	visible, err := db.ReadNetworkWindows(ctx, snapshot, nil, observability.Retention)
	require.NoError(t, err)
	require.Len(t, visible, 2, "a write committed after snapshot capture is excluded")

	require.NoError(t, db.DeleteExpiredNetworkWindows(ctx, now))
	count, err = db.NewSelect().Model((*NetworkWindow)(nil)).Where("source_uid = ?", source.UID).Count(ctx)
	require.NoError(t, err)
	require.Zero(t, count, "retention cleanup deletes windows older than cutoff")
}
