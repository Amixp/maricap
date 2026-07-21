package sqlite_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/model"
	storepkg "github.com/amixp/maricap/internal/storage/sqlite"
)

func openStore(t *testing.T) *storepkg.Store {
	t.Helper()
	store, err := storepkg.Open(filepath.Join(t.TempDir(), "maricap.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestOpenEnforcesPrivateDirectoryAndDatabaseMode(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "maricap.db")
	store, err := storepkg.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("database mode=%v err=%v", info, err)
	}

	publicDir := filepath.Join(t.TempDir(), "public")
	if err := os.Mkdir(publicDir, 0o755); err != nil {
		t.Fatal(err)
	}
	publicStore, err := storepkg.Open(filepath.Join(publicDir, "fixed.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer publicStore.Close()
	info, err = os.Stat(publicDir)
	if err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("SQLite directory was not secured: mode=%v err=%v", info, err)
	}
}

func TestAppendIsIdempotentAndQueuesSamplesAtomically(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	ts := time.Date(2026, 7, 21, 1, 2, 3, 0, time.UTC)
	samples := []model.MetricSample{
		{Timestamp: ts, Cluster: "prod", Node: "db1", Name: "maricap_mysql_threads_connected", Value: 42, Labels: map[string]string{"role": "write"}},
		{Timestamp: ts, Cluster: "prod", Node: "db1", Name: "maricap_host_memory_available_bytes", Value: 1024},
	}

	if err := store.AppendSamples(ctx, samples); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendSamples(ctx, samples); err != nil {
		t.Fatal(err)
	}
	queued, err := store.PendingSamples(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 2 {
		t.Fatalf("queued samples = %d, want 2", len(queued))
	}
	if err := store.AckSamples(ctx, []int64{queued[0].ID}); err != nil {
		t.Fatal(err)
	}
	queued, err = store.PendingSamples(ctx, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(queued) != 1 {
		t.Fatalf("queued after ack = %d, want 1", len(queued))
	}

	from := ts.Add(-time.Minute)
	to := ts.Add(time.Minute)
	got, err := store.QuerySamples(ctx, "prod", "maricap_mysql_threads_connected", from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Value != 42 || got[0].Labels["role"] != "write" {
		t.Fatalf("samples = %+v", got)
	}
}

func TestPruneDeletesExpiredRawAndKeepsRecent(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC)
	if err := store.AppendSamples(ctx, []model.MetricSample{
		{Timestamp: now.Add(-8 * 24 * time.Hour), Cluster: "prod", Node: "db1", Name: "metric", Value: 1},
		{Timestamp: now.Add(-6 * 24 * time.Hour), Cluster: "prod", Node: "db1", Name: "metric", Value: 2},
	}); err != nil {
		t.Fatal(err)
	}
	deleted, err := store.PruneSamples(ctx, now.Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("deleted = %d, want 1", deleted)
	}
	got, err := store.QuerySamples(ctx, "prod", "metric", now.Add(-10*24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Value != 2 {
		t.Fatalf("remaining = %+v", got)
	}
}

func TestUpsertAndQueryDigestHour(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	hour := time.Date(2026, 7, 21, 1, 0, 0, 0, time.UTC)
	item := model.DigestAggregate{Hour: hour, Cluster: "prod", Node: "db1", Digest: "abc", DigestText: "SELECT * FROM t WHERE id = ?", Count: 10, TimerWait: 100}
	if err := store.UpsertDigest(ctx, item); err != nil {
		t.Fatal(err)
	}
	item.Count = 12
	if err := store.UpsertDigest(ctx, item); err != nil {
		t.Fatal(err)
	}
	got, err := store.QueryDigests(ctx, "prod", hour.Add(-time.Hour), hour.Add(time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Count != 12 || got[0].DigestText != item.DigestText {
		t.Fatalf("digests = %+v", got)
	}
}

func TestPruneDigestsDeletesExpiredHours(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	now := time.Date(2026, 7, 21, 1, 0, 0, 0, time.UTC)
	for _, hour := range []time.Time{now.Add(-91 * 24 * time.Hour), now.Add(-89 * 24 * time.Hour)} {
		if err := store.UpsertDigest(ctx, model.DigestAggregate{
			Hour: hour, Cluster: "prod", Node: "db1", Digest: hour.String(), DigestText: "SELECT ?",
		}); err != nil {
			t.Fatal(err)
		}
	}
	deleted, err := store.PruneDigests(ctx, now.Add(-90*24*time.Hour))
	if err != nil || deleted != 1 {
		t.Fatalf("deleted=%d err=%v", deleted, err)
	}
	got, err := store.QueryDigests(ctx, "prod", now.Add(-100*24*time.Hour), now, 10)
	if err != nil || len(got) != 1 {
		t.Fatalf("digests=%+v err=%v", got, err)
	}
}

func TestQueryDigestsReturnsPeriodDeltaInsteadOfRepeatedCumulativeCounters(t *testing.T) {
	store := openStore(t)
	ctx := context.Background()
	from := time.Date(2026, 7, 21, 1, 0, 0, 0, time.UTC)
	for index, count := range []uint64{100, 130, 160} {
		if err := store.UpsertDigest(ctx, model.DigestAggregate{
			Hour: from.Add(time.Duration(index) * time.Hour), Cluster: "prod", Node: "db1",
			Digest: "abc", DigestText: "SELECT ?", Count: count, TimerWait: count * 10,
		}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.QueryDigests(ctx, "prod", from, from.Add(2*time.Hour), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Count != 60 || got[0].TimerWait != 600 {
		t.Fatalf("period digest=%+v", got)
	}
}
