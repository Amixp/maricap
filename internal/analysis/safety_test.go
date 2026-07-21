package analysis_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

func TestMemorySensitiveFindingsAreNotAutomaticWithoutHostEvidence(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	nodes := []config.NodeConfig{{ID: "db1", Role: "both", Weight: 1}, {ID: "db2", Role: "both", Weight: 1}}
	series := map[string][]model.MetricSample{}
	for _, node := range nodes {
		addPair := func(name string, first, second float64) {
			series[name] = append(series[name],
				model.MetricSample{Timestamp: from, Node: node.ID, Value: first},
				model.MetricSample{Timestamp: from.Add(15 * time.Second), Node: node.ID, Value: second})
		}
		addPair("maricap_mysql_threads_connected", 20, 20)
		addPair("maricap_mysql_innodb_buffer_pool_reads_total", 0, 20)
		addPair("maricap_mysql_innodb_buffer_pool_read_requests_total", 0, 100)
		addPair("maricap_mysql_variable_innodb_buffer_pool_size_bytes", 1024, 1024)
		addPair("maricap_mysql_created_tmp_tables_total", 0, 100)
		addPair("maricap_mysql_created_tmp_disk_tables_total", 0, 50)
		addPair("maricap_mysql_variable_tmp_table_size_bytes", 128, 128)
		addPair("maricap_mysql_variable_max_heap_table_size_bytes", 128, 128)
		addPair("maricap_wsrep_flow_control_paused_ratio", 0.2, 0.2)
		addPair("maricap_wsrep_local_recv_queue_avg", 2, 2)
		addPair("maricap_wsrep_cert_deps_distance", 16, 16)
		addPair("maricap_mysql_variable_wsrep_applier_threads", 4, 4)
		addPair("maricap_mysql_connections_total", 0, 100)
		addPair("maricap_mysql_threads_created_total", 0, 10)
		addPair("maricap_mysql_variable_thread_cache_size", 8, 8)
		addPair("maricap_mysql_variable_max_connections", 100, 100)
		addPair("maricap_mysql_table_open_cache_overflows_total", 0, 10)
		addPair("maricap_mysql_variable_table_open_cache", 128, 128)
		addPair("maricap_mysql_open_tables", 128, 128)
	}
	report, err := analysis.Analyze(analysis.Dataset{
		Cluster: config.ClusterConfig{ID: "prod", Nodes: nodes}, From: from, To: from.Add(15 * time.Second),
		Interval: 15 * time.Second, Headroom: 0.30, ISTWindow: 2 * time.Hour, Series: series,
	})
	if err != nil {
		t.Fatal(err)
	}
	checked := 0
	for _, finding := range report.Findings {
		switch finding.RuleID {
		case "innodb.buffer_pool_size", "session.tmp_table_size", "galera.applier_threads", "cache.thread_cache_size", "cache.table_open_cache":
			checked++
			if finding.ChangeClass != model.ChangeManual || len(finding.SuppressedBy) == 0 {
				t.Errorf("unsafe automatic finding: %+v", finding)
			}
		}
	}
	if checked != 10 {
		t.Fatalf("checked=%d findings=%+v", checked, report.Findings)
	}
}
