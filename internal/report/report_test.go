package report_test

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
	"github.com/amixp/maricap/internal/report"
)

type source struct {
	series map[string][]model.MetricSample
}

func (s source) QueryRange(_ context.Context, _, name string, _, _ time.Time, _ time.Duration) ([]model.MetricSample, string, error) {
	return s.series[name], "sqlite", nil
}

type digestSource struct{ items []model.DigestAggregate }

func (s digestSource) QueryDigests(context.Context, string, time.Time, time.Time, int) ([]model.DigestAggregate, error) {
	return s.items, nil
}

func TestBuilderAndRenderersUseSameReport(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	nodes := []config.NodeConfig{{ID: "db1", Role: "both", Weight: 1}, {ID: "db2", Role: "both", Weight: 1}}
	connections := []model.MetricSample{
		{Timestamp: from, Node: "db1", Value: 20}, {Timestamp: from, Node: "db2", Value: 20},
		{Timestamp: from.Add(15 * time.Second), Node: "db1", Value: 30}, {Timestamp: from.Add(15 * time.Second), Node: "db2", Value: 30},
	}
	builder := report.Builder{Source: source{series: map[string][]model.MetricSample{
		"maricap_mysql_threads_connected": connections,
	}}, Digests: digestSource{items: []model.DigestAggregate{{Digest: "abc", DigestText: "SELECT ?"}}}}
	cfg := config.Config{Policy: config.PolicyConfig{SampleInterval: 15 * time.Second, Headroom: 0.30, ISTWindow: 2 * time.Hour}}
	got, err := builder.Build(context.Background(), cfg, config.ClusterConfig{ID: "prod", Nodes: nodes}, from, from.Add(15*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if got.SourceBackend != "sqlite" || len(got.Findings) != 2 || len(got.QueryDigests) != 1 {
		t.Fatalf("report = %+v", got)
	}
	var textOutput, jsonOutput bytes.Buffer
	if err := report.RenderText(&textOutput, got); err != nil {
		t.Fatal(err)
	}
	if err := report.RenderJSON(&jsonOutput, got); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(textOutput.String(), "connections.max") || !strings.Contains(jsonOutput.String(), `"rule_id": "connections.max"`) {
		t.Fatalf("text=%s json=%s", textOutput.String(), jsonOutput.String())
	}
}
