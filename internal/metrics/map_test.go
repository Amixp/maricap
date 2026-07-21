package metrics_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/collector/host"
	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	"github.com/amixp/maricap/internal/metrics"
	"github.com/amixp/maricap/internal/topology"
)

func TestFromMySQLExportsOnlyAllowlistedStatus(t *testing.T) {
	snapshot := mysqlcollector.Snapshot{
		CapturedAt: time.Unix(10, 0), NodeID: "db1",
		NumericStatus: map[string]float64{
			"Threads_connected":  42,
			"Queries":            1000,
			"Secret_custom_stat": 123,
		},
	}
	got := metrics.FromMySQL("prod", "write", snapshot)
	if len(got) != 2 {
		t.Fatalf("metrics = %+v, want 2 allowlisted values", got)
	}
	if got[0].Cluster != "prod" || got[0].Node != "db1" || got[0].Labels["role"] != "write" {
		t.Fatalf("identity labels = %+v", got[0])
	}
	for _, sample := range got {
		if sample.Name == "Secret_custom_stat" || sample.Labels["schema"] != "" {
			t.Fatalf("unexpected high-cardinality metric = %+v", sample)
		}
	}
}

func TestFromMySQLExportsOnlyAllowlistedNumericVariables(t *testing.T) {
	snapshot := mysqlcollector.Snapshot{
		CapturedAt: time.Unix(10, 0), NodeID: "db1",
		Variables: map[string]string{
			"max_connections":         "200",
			"innodb_buffer_pool_size": "1073741824",
			"sql_mode":                "STRICT_TRANS_TABLES",
			"secret_plugin_value":     "123",
		},
	}
	got := metrics.FromMySQL("prod", "write", snapshot)
	if len(got) != 2 {
		t.Fatalf("metrics = %+v, want two numeric allowlisted variables", got)
	}
	for _, sample := range got {
		if sample.Labels["kind"] != "variable" {
			t.Fatalf("variable metric is not labeled: %+v", sample)
		}
	}
}

func TestFromMySQLExportsBoundedGaleraHealthMetrics(t *testing.T) {
	snapshot := mysqlcollector.Snapshot{
		CapturedAt: time.Unix(10, 0), NodeID: "db1",
		Topology: topology.NodeView{ClusterStatus: "Primary", LocalState: "Synced", ClusterSize: 3},
	}
	got := metrics.FromMySQL("prod", "write", snapshot)
	values := make(map[string]float64)
	for _, sample := range got {
		values[sample.Name] = sample.Value
	}
	if values["maricap_wsrep_primary"] != 1 || values["maricap_wsrep_synced"] != 1 || values["maricap_wsrep_cluster_size"] != 3 {
		t.Fatalf("health metrics=%v", values)
	}
}

func TestFromHostAddsBoundedDeviceAndFilesystemLabels(t *testing.T) {
	snapshot := host.Snapshot{
		CapturedAt: time.Unix(10, 0), NodeID: "db1",
		Memory:       host.Memory{Total: 1000, Available: 400},
		CPU:          host.CPU{Total: 100, Busy: 50},
		Disks:        map[string]host.Disk{"sda": {Reads: 10, Writes: 20}},
		Networks:     map[string]host.Network{"eth0": {ReceiveBytes: 30, TransmitBytes: 40}},
		Filesystems:  []host.Filesystem{{Device: "/dev/sda1", Mountpoint: "/var/lib/mysql", Size: 1000, Available: 600}},
		QualityFlags: []string{"memory_psi:not_available"},
	}
	got := metrics.FromHost("prod", "write", snapshot)
	if len(got) == 0 {
		t.Fatal("FromHost() returned no metrics")
	}
	var foundDisk, foundFS bool
	for _, sample := range got {
		if sample.Labels["device"] == "sda" {
			foundDisk = true
		}
		if sample.Labels["mountpoint"] == "/var/lib/mysql" {
			foundFS = true
		}
		if len(sample.QualityFlags) != 1 {
			t.Fatalf("quality flags not propagated: %+v", sample)
		}
	}
	if !foundDisk || !foundFS {
		t.Fatalf("missing bounded labels: %+v", got)
	}
}

func TestFromHostOmitsUnavailableSourceInsteadOfExportingZero(t *testing.T) {
	snapshot := host.Snapshot{
		CapturedAt: time.Unix(10, 0), NodeID: "db1", CPU: host.CPU{Total: 100, Busy: 50, Cores: 2},
		QualityFlags: []string{"meminfo:permission_denied"},
	}
	got := metrics.FromHost("prod", "write", snapshot)
	for _, sample := range got {
		if sample.Name == "maricap_host_memory_total_bytes" || sample.Name == "maricap_host_memory_available_bytes" {
			t.Fatalf("unavailable memory exported as zero: %+v", sample)
		}
	}
	foundCPU := false
	for _, sample := range got {
		foundCPU = foundCPU || sample.Name == "maricap_host_cpu_cores"
	}
	if !foundCPU {
		t.Fatalf("healthy CPU source was omitted: %+v", got)
	}
}
