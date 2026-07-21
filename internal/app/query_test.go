package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/model"
	storepkg "github.com/amixp/maricap/internal/storage/sqlite"
)

type fakeRangeClient struct {
	samples []model.MetricSample
	err     error
}

func (client fakeRangeClient) QueryRange(context.Context, string, string, time.Time, time.Time, time.Duration) ([]model.MetricSample, error) {
	return client.samples, client.err
}

func TestQueryRangeUsesSQLiteWhenVictoriaMetricsReturnsEmptySuccess(t *testing.T) {
	store, err := storepkg.Open(filepath.Join(t.TempDir(), "state", "maricap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Now().UTC()
	want := model.MetricSample{Timestamp: now, Cluster: "prod", Node: "db1", Name: "metric", Value: 42}
	if err := store.AppendSamples(context.Background(), []model.MetricSample{want}); err != nil {
		t.Fatal(err)
	}
	runtime := &Runtime{Store: store, VM: fakeRangeClient{}}
	got, backend, err := runtime.QueryRange(context.Background(), "prod", "metric", now.Add(-time.Second), now.Add(time.Second), 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if backend != "sqlite" || len(got) != 1 || got[0].Value != want.Value {
		t.Fatalf("backend=%q samples=%+v", backend, got)
	}
}

func TestQueryRangeMergesPartialVictoriaMetricsAndSQLiteHistory(t *testing.T) {
	store, err := storepkg.Open(filepath.Join(t.TempDir(), "state", "maricap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	start := time.Now().UTC().Truncate(time.Second)
	local := []model.MetricSample{
		{Timestamp: start, Cluster: "prod", Node: "db1", Name: "metric", Value: 1},
		{Timestamp: start.Add(15 * time.Second), Cluster: "prod", Node: "db1", Name: "metric", Value: 2},
	}
	if err := store.AppendSamples(context.Background(), local); err != nil {
		t.Fatal(err)
	}
	remote := []model.MetricSample{{Timestamp: start, Cluster: "prod", Node: "db1", Name: "metric", Value: 1}}
	runtime := &Runtime{Store: store, VM: fakeRangeClient{samples: remote}}
	got, backend, err := runtime.QueryRange(context.Background(), "prod", "metric", start, start.Add(15*time.Second), 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if backend != "mixed" || len(got) != 2 {
		t.Fatalf("backend=%q samples=%+v", backend, got)
	}
}

func TestQueryRangeDeduplicatesSQLiteNanosecondsAgainstRemoteWriteMilliseconds(t *testing.T) {
	store, err := storepkg.Open(filepath.Join(t.TempDir(), "state", "maricap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	timestamp := time.Unix(1_753_060_923, 123_456_789).UTC()
	local := model.MetricSample{Timestamp: timestamp, Cluster: "prod", Node: "db1", Name: "metric", Value: 42}
	if err := store.AppendSamples(context.Background(), []model.MetricSample{local}); err != nil {
		t.Fatal(err)
	}
	remote := local
	remote.Timestamp = timestamp.Truncate(time.Millisecond)
	runtime := &Runtime{Store: store, VM: fakeRangeClient{samples: []model.MetricSample{remote}}}
	got, backend, err := runtime.QueryRange(context.Background(), "prod", "metric", timestamp.Add(-time.Second), timestamp.Add(time.Second), 15*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if backend != "victoriametrics" || len(got) != 1 {
		t.Fatalf("backend=%q samples=%+v", backend, got)
	}
}
