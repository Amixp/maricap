package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	storepkg "github.com/amixp/maricap/internal/storage/sqlite"
)

type fakeDigestSource struct{ items []mysqlcollector.Digest }

func (s fakeDigestSource) CollectDigests(context.Context, int) ([]mysqlcollector.Digest, error) {
	return s.items, nil
}

func TestCollectDigestsPersistsLocalHourlyAggregate(t *testing.T) {
	store, err := storepkg.Open(filepath.Join(t.TempDir(), "maricap.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	now := time.Date(2026, 7, 21, 1, 23, 0, 0, time.UTC)
	runtime := &Runtime{
		Store: store,
		now:   func() time.Time { return now },
		digests: []digestBinding{{
			cluster: "prod",
			node:    "db1",
			source: fakeDigestSource{items: []mysqlcollector.Digest{{
				Digest: "abc", DigestText: "SELECT ?", Count: 12, TimerWait: 99,
			}}},
		}},
	}
	if err := runtime.collectDigests(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := store.QueryDigests(context.Background(), "prod", now.Add(-time.Hour), now.Add(time.Hour), 10)
	if err != nil || len(got) != 1 || got[0].Hour != now.Truncate(time.Hour) || got[0].Count != 12 {
		t.Fatalf("digests=%+v err=%v", got, err)
	}
}
