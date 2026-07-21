package analysis_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

func TestAnalyzeReportsNMinusOneMemoryDiskAndNetworkCapacity(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	nodes := []config.NodeConfig{
		{ID: "db1", Role: "both", Weight: 1},
		{ID: "db2", Role: "both", Weight: 1},
		{ID: "db3", Role: "both", Weight: 1},
	}
	series := map[string][]model.MetricSample{}
	for _, node := range nodes {
		add := func(name string, first, second float64, labels map[string]string) {
			series[name] = append(series[name],
				model.MetricSample{Timestamp: from, Node: node.ID, Value: first, Labels: labels},
				model.MetricSample{Timestamp: from.Add(15 * time.Second), Node: node.ID, Value: second, Labels: labels})
		}
		add("maricap_mysql_threads_connected", 10, 10, nil)
		add("maricap_host_memory_total_bytes", 1000, 1000, nil)
		add("maricap_host_memory_available_bytes", 200, 200, nil)
		add("maricap_host_disk_written_bytes_total", 0, 1500, map[string]string{"device": "sda"})
		add("maricap_host_disk_written_bytes_total", 0, 1500, map[string]string{"device": "sdb"})
		add("maricap_host_network_receive_bytes_total", 0, 900, map[string]string{"interface": "eth0"})
		add("maricap_host_network_transmit_bytes_total", 0, 600, map[string]string{"interface": "eth0"})
		add("maricap_host_network_receive_bytes_total", 0, 900, map[string]string{"interface": "eth1"})
		add("maricap_host_network_transmit_bytes_total", 0, 600, map[string]string{"interface": "eth1"})
	}
	report, err := analysis.Analyze(analysis.Dataset{
		Cluster: config.ClusterConfig{ID: "prod", Nodes: nodes}, From: from, To: from.Add(15 * time.Second),
		Interval: 15 * time.Second, Headroom: 0.30, ISTWindow: 2 * time.Hour, Series: series,
	})
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for _, finding := range report.Findings {
		counts[finding.RuleID]++
		if (finding.RuleID == "resource.disk_write" || finding.RuleID == "resource.network") && finding.Observed.Value != 200 {
			t.Fatalf("%s did not sum devices: observed=%v", finding.RuleID, finding.Observed.Value)
		}
	}
	for _, rule := range []string{"resource.memory", "resource.disk_write", "resource.network"} {
		if counts[rule] != 3 {
			t.Fatalf("rule %s count=%d findings=%+v", rule, counts[rule], report.Findings)
		}
	}
}
