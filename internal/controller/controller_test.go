package controller_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/controller"
	"github.com/amixp/maricap/internal/model"
)

type sampler struct {
	cluster string
	node    string
	samples []model.MetricSample
	err     error
}

func (s sampler) ClusterID() string { return s.cluster }
func (s sampler) NodeID() string    { return s.node }
func (s sampler) Sample(context.Context) ([]model.MetricSample, error) {
	return s.samples, s.err
}

type sink struct{ samples []model.MetricSample }

func (s *sink) Ingest(_ context.Context, samples []model.MetricSample) error {
	s.samples = append(s.samples, samples...)
	return nil
}

func TestCollectOncePersistsHealthyNodesAndRecordsPartialFailure(t *testing.T) {
	output := &sink{}
	now := time.Date(2026, 7, 21, 1, 2, 3, 0, time.UTC)
	c := controller.New([]controller.Sampler{
		sampler{cluster: "prod", node: "db1", samples: []model.MetricSample{{Node: "db1", Name: "metric", Value: 1}}},
		sampler{cluster: "prod", node: "db2", err: errors.New("SQL offline")},
	}, output, func() time.Time { return now })

	result := c.CollectOnce(context.Background())
	if result.Samples != 1 || len(output.samples) != 3 {
		t.Fatalf("result=%+v samples=%+v", result, output.samples)
	}
	if output.samples[1].Name != "maricap_controller_node_up" || output.samples[1].Value != 1 ||
		output.samples[2].Name != "maricap_controller_node_up" || output.samples[2].Value != 0 {
		t.Fatalf("health metrics=%+v", output.samples[1:])
	}
	if result.StartedAt != now || result.CompletedAt.Before(result.StartedAt) {
		t.Fatalf("times = %+v", result)
	}
	if result.NodeErrors["db2"] != "SQL offline" {
		t.Fatalf("node errors = %+v", result.NodeErrors)
	}
	status := c.Status()
	if status.LastCycle.Samples != 1 || status.Healthy {
		t.Fatalf("status = %+v", status)
	}
}

func TestCollectOnceReportsSinkFailureWithoutLosingNodeResults(t *testing.T) {
	badSink := errorSink{err: errors.New("disk full")}
	c := controller.New([]controller.Sampler{
		sampler{cluster: "prod", node: "db1", samples: []model.MetricSample{{Node: "db1", Name: "metric"}}},
	}, badSink, time.Now)
	result := c.CollectOnce(context.Background())
	if result.StorageError != "disk full" || result.Samples != 1 {
		t.Fatalf("result = %+v", result)
	}
}

type errorSink struct{ err error }

func (s errorSink) Ingest(context.Context, []model.MetricSample) error { return s.err }
