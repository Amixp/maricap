package analysis_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

func TestAnalyzeRecommendsThreadTableIOAndRedoCapacity(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	nodes := []config.NodeConfig{{ID: "db1", Role: "both", Weight: 1}, {ID: "db2", Role: "both", Weight: 1}}
	series := map[string][]model.MetricSample{}
	for _, node := range nodes {
		series["maricap_mysql_threads_connected"] = append(series["maricap_mysql_threads_connected"],
			model.MetricSample{Timestamp: from, Node: node.ID, Value: 20},
			model.MetricSample{Timestamp: from.Add(15 * time.Second), Node: node.ID, Value: 20})
		for name, values := range map[string][2]float64{
			"maricap_mysql_connections_total":                   {0, 100},
			"maricap_mysql_threads_created_total":               {0, 20},
			"maricap_mysql_table_open_cache_overflows_total":    {0, 10},
			"maricap_mysql_opened_tables_total":                 {0, 100},
			"maricap_host_disk_writes_total":                    {0, 1500},
			"maricap_mysql_innodb_os_log_written_bytes_total":   {0, 15 * 1024 * 1024},
			"maricap_mysql_variable_thread_cache_size":          {8, 8},
			"maricap_mysql_variable_table_open_cache":           {100, 100},
			"maricap_mysql_open_tables":                         {90, 90},
			"maricap_mysql_variable_innodb_io_capacity":         {50, 50},
			"maricap_mysql_variable_innodb_io_capacity_max":     {100, 100},
			"maricap_mysql_variable_innodb_log_file_size_bytes": {64 * 1024 * 1024, 64 * 1024 * 1024},
		} {
			series[name] = append(series[name],
				model.MetricSample{Timestamp: from, Node: node.ID, Value: values[0], Labels: map[string]string{"device": "sda"}},
				model.MetricSample{Timestamp: from.Add(15 * time.Second), Node: node.ID, Value: values[1], Labels: map[string]string{"device": "sda"}})
		}
	}
	report, err := analysis.Analyze(analysis.Dataset{
		Cluster: config.ClusterConfig{ID: "prod", Nodes: nodes}, From: from, To: from.Add(15 * time.Second),
		Interval: 15 * time.Second, Headroom: 0.30, ISTWindow: 2 * time.Hour, Series: series,
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"cache.thread_cache_size": false,
		"cache.table_open_cache":  false,
		"innodb.io_capacity":      false,
		"innodb.io_capacity_max":  false,
		"innodb.redo_log_size":    false,
	}
	for _, finding := range report.Findings {
		if _, ok := want[finding.RuleID]; ok {
			want[finding.RuleID] = true
		}
	}
	for rule, found := range want {
		if !found {
			t.Errorf("missing %s; findings=%+v", rule, report.Findings)
		}
	}
}
