package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/controller"
	"github.com/amixp/maricap/internal/model"
	"github.com/amixp/maricap/internal/pipeline"
)

type statusSampler struct{}

func (statusSampler) ClusterID() string { return "prod" }
func (statusSampler) NodeID() string    { return "db1" }
func (statusSampler) Sample(context.Context) ([]model.MetricSample, error) {
	return []model.MetricSample{{Cluster: "prod", Node: "db1", Name: "metric", Value: 1}}, nil
}

type statusStore struct{ pending []model.MetricSample }

func (store *statusStore) AppendSamples(_ context.Context, samples []model.MetricSample) error {
	for _, sample := range samples {
		sample.ID = int64(len(store.pending) + 1)
		store.pending = append(store.pending, sample)
	}
	return nil
}
func (store *statusStore) PendingSamples(context.Context, int) ([]model.MetricSample, error) {
	return store.pending, nil
}
func (store *statusStore) AckSamples(context.Context, []int64) error { return nil }

type failingRemote struct{}

func (failingRemote) Push(context.Context, []model.MetricSample) error {
	return errors.New("remote unavailable")
}

func TestRuntimeStatusReportsRemoteWriteFailure(t *testing.T) {
	pipe := pipeline.New(&statusStore{}, failingRemote{}, 100)
	control := controller.New([]controller.Sampler{statusSampler{}}, pipe, time.Now)
	control.CollectOnce(context.Background())
	runtime := &Runtime{Controller: control, Pipeline: pipe}
	status := runtime.Status()
	if status.Healthy || status.RemoteWriteError != "remote unavailable" {
		t.Fatalf("status=%+v", status)
	}
}
