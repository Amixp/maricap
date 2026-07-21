package pipeline_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/model"
	"github.com/amixp/maricap/internal/pipeline"
)

type memoryStore struct {
	samples []model.MetricSample
	acked   []int64
}

func (s *memoryStore) AppendSamples(_ context.Context, samples []model.MetricSample) error {
	for i := range samples {
		samples[i].ID = int64(len(s.samples) + 1)
		s.samples = append(s.samples, samples[i])
	}
	return nil
}

func (s *memoryStore) PendingSamples(_ context.Context, limit int) ([]model.MetricSample, error) {
	if limit > len(s.samples) {
		limit = len(s.samples)
	}
	return append([]model.MetricSample(nil), s.samples[:limit]...), nil
}

func (s *memoryStore) AckSamples(_ context.Context, ids []int64) error {
	s.acked = append(s.acked, ids...)
	s.samples = s.samples[len(ids):]
	return nil
}

type writer struct{ err error }

func (w writer) Push(_ context.Context, _ []model.MetricSample) error { return w.err }

func TestIngestKeepsSamplesPendingWhenRemoteWriteFails(t *testing.T) {
	store := &memoryStore{}
	p := pipeline.New(store, writer{err: errors.New("offline")}, 100)
	sample := model.MetricSample{Timestamp: time.Now(), Cluster: "p", Node: "n", Name: "m", Value: 1}

	if err := p.Ingest(context.Background(), []model.MetricSample{sample}); err != nil {
		t.Fatalf("Ingest() must preserve locally and not fail on remote outage: %v", err)
	}
	if len(store.samples) != 1 || len(store.acked) != 0 {
		t.Fatalf("store = %+v", store)
	}
	if p.LastRemoteError() == nil {
		t.Fatal("remote failure was not recorded")
	}
}

func TestFlushAcknowledgesOnlySuccessfulBatch(t *testing.T) {
	store := &memoryStore{samples: []model.MetricSample{{ID: 1}, {ID: 2}}}
	p := pipeline.New(store, writer{}, 100)

	count, err := p.Flush(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if count != 2 || len(store.samples) != 0 || len(store.acked) != 2 {
		t.Fatalf("count=%d store=%+v", count, store)
	}
}

func TestFlushDrainsMoreThanOnePendingBatch(t *testing.T) {
	store := &memoryStore{samples: []model.MetricSample{{ID: 1}, {ID: 2}, {ID: 3}, {ID: 4}, {ID: 5}}}
	p := pipeline.New(store, writer{}, 2)

	count, err := p.Flush(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if count != 5 || len(store.samples) != 0 || len(store.acked) != 5 {
		t.Fatalf("count=%d store=%+v", count, store)
	}
}
