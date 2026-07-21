package analysis_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

func TestAnalyzeProducesConnectionAndGCacheFindings(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	nodes := []config.NodeConfig{
		{ID: "db1", Role: "both", Weight: 100},
		{ID: "db2", Role: "both", Weight: 100},
		{ID: "db3", Role: "both", Weight: 100},
	}
	var connections, writeBytes []model.MetricSample
	for index := 0; index < 3; index++ {
		timestamp := from.Add(time.Duration(index) * 15 * time.Second)
		for _, node := range nodes {
			connections = append(connections, model.MetricSample{Timestamp: timestamp, Node: node.ID, Value: 50})
		}
		writeBytes = append(writeBytes, model.MetricSample{Timestamp: timestamp, Node: "db1", Value: float64(index * 1500)})
	}
	dataset := analysis.Dataset{
		Cluster: config.ClusterConfig{ID: "prod", Nodes: nodes},
		From:    from, To: from.Add(30 * time.Second), Interval: 15 * time.Second,
		Headroom: 0.30, ISTWindow: 2 * time.Hour, Backend: "sqlite",
		Series: map[string][]model.MetricSample{
			"maricap_mysql_threads_connected":        connections,
			"maricap_wsrep_received_bytes_total":     writeBytes,
			"maricap_mysql_variable_max_connections": variableSamples(from, nodes, 200),
		},
	}

	report, err := analysis.Analyze(dataset)
	if err != nil {
		t.Fatal(err)
	}
	if report.SourceBackend != "sqlite" || report.SchemaVersion != 1 {
		t.Fatalf("report metadata = %+v", report)
	}
	connectionCount, gcacheCount := 0, 0
	for _, finding := range report.Findings {
		switch finding.RuleID {
		case "connections.max":
			connectionCount++
			if finding.Recommended.Value != 113 {
				t.Fatalf("connection finding = %+v", finding)
			}
			if finding.ChangeClass != model.ChangeManual || len(finding.SuppressedBy) == 0 || finding.SuppressedBy[0] != "missing_memory_budget" {
				t.Fatalf("connection auto-apply was not suppressed without memory evidence: %+v", finding)
			}
		case "galera.gcache_size":
			gcacheCount++
			if finding.Recommended.Value != 1_048_576 {
				t.Fatalf("gcache finding = %+v", finding)
			}
		}
	}
	if connectionCount != 3 || gcacheCount != 1 {
		t.Fatalf("findings = %+v", report.Findings)
	}
}

func variableSamples(at time.Time, nodes []config.NodeConfig, value float64) []model.MetricSample {
	result := make([]model.MetricSample, 0, len(nodes))
	for _, node := range nodes {
		result = append(result, model.MetricSample{Timestamp: at, Node: node.ID, Value: value})
	}
	return result
}
