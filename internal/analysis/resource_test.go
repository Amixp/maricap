package analysis_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

func TestAnalyzeReportsNMinusOneCPUShortage(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	nodes := []config.NodeConfig{{ID: "db1", Role: "both", Weight: 1}, {ID: "db2", Role: "both", Weight: 1}}
	series := map[string][]model.MetricSample{
		"maricap_mysql_threads_connected": {
			{Timestamp: from, Node: "db1", Value: 1}, {Timestamp: from, Node: "db2", Value: 1},
			{Timestamp: from.Add(15 * time.Second), Node: "db1", Value: 1}, {Timestamp: from.Add(15 * time.Second), Node: "db2", Value: 1},
		},
		"maricap_host_cpu_total_ticks_total": {
			{Timestamp: from, Node: "db1", Value: 0}, {Timestamp: from.Add(15 * time.Second), Node: "db1", Value: 100},
			{Timestamp: from, Node: "db2", Value: 0}, {Timestamp: from.Add(15 * time.Second), Node: "db2", Value: 100},
		},
		"maricap_host_cpu_busy_ticks_total": {
			{Timestamp: from, Node: "db1", Value: 0}, {Timestamp: from.Add(15 * time.Second), Node: "db1", Value: 75},
			{Timestamp: from, Node: "db2", Value: 0}, {Timestamp: from.Add(15 * time.Second), Node: "db2", Value: 75},
		},
		"maricap_host_cpu_cores": {
			{Timestamp: from, Node: "db1", Value: 4}, {Timestamp: from, Node: "db2", Value: 4},
		},
	}
	report, err := analysis.Analyze(analysis.Dataset{
		Cluster: config.ClusterConfig{ID: "prod", Nodes: nodes}, From: from, To: from.Add(15 * time.Second),
		Interval: 15 * time.Second, Headroom: 0.30, ISTWindow: 2 * time.Hour, Series: series,
	})
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, finding := range report.Findings {
		if finding.RuleID == "resource.cpu_cores" {
			found++
			if finding.Recommended.Value != 9 {
				t.Fatalf("CPU finding = %+v", finding)
			}
		}
	}
	if found != 2 {
		t.Fatalf("CPU findings = %d, report=%+v", found, report.Findings)
	}
}
