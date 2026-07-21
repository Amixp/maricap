package metrics

import (
	"sort"
	"strconv"
	"strings"

	"github.com/amixp/maricap/internal/collector/host"
	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	"github.com/amixp/maricap/internal/model"
)

var mysqlStatusNames = map[string]string{
	"Aborted_connects":                  "maricap_mysql_aborted_connects_total",
	"Bytes_received":                    "maricap_mysql_bytes_received_total",
	"Bytes_sent":                        "maricap_mysql_bytes_sent_total",
	"Connection_errors_max_connections": "maricap_mysql_connection_errors_max_connections_total",
	"Connections":                       "maricap_mysql_connections_total",
	"Created_tmp_disk_tables":           "maricap_mysql_created_tmp_disk_tables_total",
	"Created_tmp_tables":                "maricap_mysql_created_tmp_tables_total",
	"Innodb_buffer_pool_pages_dirty":    "maricap_mysql_innodb_buffer_pool_pages_dirty",
	"Innodb_buffer_pool_pages_free":     "maricap_mysql_innodb_buffer_pool_pages_free",
	"Innodb_buffer_pool_pages_total":    "maricap_mysql_innodb_buffer_pool_pages_total",
	"Innodb_buffer_pool_read_requests":  "maricap_mysql_innodb_buffer_pool_read_requests_total",
	"Innodb_buffer_pool_reads":          "maricap_mysql_innodb_buffer_pool_reads_total",
	"Innodb_buffer_pool_wait_free":      "maricap_mysql_innodb_buffer_pool_wait_free_total",
	"Innodb_data_reads":                 "maricap_mysql_innodb_data_reads_total",
	"Innodb_data_writes":                "maricap_mysql_innodb_data_writes_total",
	"Innodb_log_waits":                  "maricap_mysql_innodb_log_waits_total",
	"Innodb_os_log_written":             "maricap_mysql_innodb_os_log_written_bytes_total",
	"Max_used_connections":              "maricap_mysql_max_used_connections",
	"Opened_tables":                     "maricap_mysql_opened_tables_total",
	"Open_tables":                       "maricap_mysql_open_tables",
	"Queries":                           "maricap_mysql_queries_total",
	"Questions":                         "maricap_mysql_questions_total",
	"Table_open_cache_overflows":        "maricap_mysql_table_open_cache_overflows_total",
	"Threads_connected":                 "maricap_mysql_threads_connected",
	"Threads_created":                   "maricap_mysql_threads_created_total",
	"Threads_running":                   "maricap_mysql_threads_running",
	"Uptime":                            "maricap_mysql_uptime_seconds",
	"wsrep_apply_waits":                 "maricap_wsrep_apply_waits_total",
	"wsrep_cert_deps_distance":          "maricap_wsrep_cert_deps_distance",
	"wsrep_flow_control_paused":         "maricap_wsrep_flow_control_paused_ratio",
	"wsrep_flow_control_paused_ns":      "maricap_wsrep_flow_control_paused_nanoseconds_total",
	"wsrep_flow_control_recv":           "maricap_wsrep_flow_control_received_total",
	"wsrep_flow_control_sent":           "maricap_wsrep_flow_control_sent_total",
	"wsrep_local_bf_aborts":             "maricap_wsrep_local_bf_aborts_total",
	"wsrep_local_cert_failures":         "maricap_wsrep_local_cert_failures_total",
	"wsrep_local_commits":               "maricap_wsrep_local_commits_total",
	"wsrep_local_recv_queue":            "maricap_wsrep_local_recv_queue",
	"wsrep_local_recv_queue_avg":        "maricap_wsrep_local_recv_queue_avg",
	"wsrep_local_send_queue":            "maricap_wsrep_local_send_queue",
	"wsrep_local_send_queue_avg":        "maricap_wsrep_local_send_queue_avg",
	"wsrep_received":                    "maricap_wsrep_received_total",
	"wsrep_received_bytes":              "maricap_wsrep_received_bytes_total",
	"wsrep_replicated":                  "maricap_wsrep_replicated_total",
	"wsrep_replicated_bytes":            "maricap_wsrep_replicated_bytes_total",
}

var mysqlVariableNames = map[string]string{
	"binlog_cache_size":       "maricap_mysql_variable_binlog_cache_size_bytes",
	"innodb_buffer_pool_size": "maricap_mysql_variable_innodb_buffer_pool_size_bytes",
	"innodb_io_capacity":      "maricap_mysql_variable_innodb_io_capacity",
	"innodb_io_capacity_max":  "maricap_mysql_variable_innodb_io_capacity_max",
	"innodb_log_buffer_size":  "maricap_mysql_variable_innodb_log_buffer_size_bytes",
	"innodb_log_file_size":    "maricap_mysql_variable_innodb_log_file_size_bytes",
	"join_buffer_size":        "maricap_mysql_variable_join_buffer_size_bytes",
	"max_connections":         "maricap_mysql_variable_max_connections",
	"max_heap_table_size":     "maricap_mysql_variable_max_heap_table_size_bytes",
	"net_buffer_length":       "maricap_mysql_variable_net_buffer_length_bytes",
	"open_files_limit":        "maricap_mysql_variable_open_files_limit",
	"read_buffer_size":        "maricap_mysql_variable_read_buffer_size_bytes",
	"read_rnd_buffer_size":    "maricap_mysql_variable_read_rnd_buffer_size_bytes",
	"sort_buffer_size":        "maricap_mysql_variable_sort_buffer_size_bytes",
	"table_definition_cache":  "maricap_mysql_variable_table_definition_cache",
	"table_open_cache":        "maricap_mysql_variable_table_open_cache",
	"thread_cache_size":       "maricap_mysql_variable_thread_cache_size",
	"thread_stack":            "maricap_mysql_variable_thread_stack_bytes",
	"tmp_table_size":          "maricap_mysql_variable_tmp_table_size_bytes",
	"wsrep_applier_threads":   "maricap_mysql_variable_wsrep_applier_threads",
	"wsrep_slave_threads":     "maricap_mysql_variable_wsrep_slave_threads",
}

func FromMySQL(cluster, role string, snapshot mysqlcollector.Snapshot) []model.MetricSample {
	keys := make([]string, 0, len(snapshot.NumericStatus))
	for source := range snapshot.NumericStatus {
		if _, ok := mysqlStatusNames[source]; ok {
			keys = append(keys, source)
		}
	}
	sort.Strings(keys)
	result := make([]model.MetricSample, 0, len(keys))
	for _, source := range keys {
		result = append(result, model.MetricSample{
			Timestamp: snapshot.CapturedAt, Cluster: cluster, Node: snapshot.NodeID,
			Name: mysqlStatusNames[source], Value: snapshot.NumericStatus[source],
			Labels: map[string]string{"role": role},
		})
	}
	variableKeys := make([]string, 0, len(snapshot.Variables))
	for source, raw := range snapshot.Variables {
		if _, ok := mysqlVariableNames[source]; !ok {
			continue
		}
		if _, err := strconv.ParseFloat(raw, 64); err == nil {
			variableKeys = append(variableKeys, source)
		}
	}
	sort.Strings(variableKeys)
	for _, source := range variableKeys {
		value, _ := strconv.ParseFloat(snapshot.Variables[source], 64)
		result = append(result, model.MetricSample{
			Timestamp: snapshot.CapturedAt, Cluster: cluster, Node: snapshot.NodeID,
			Name: mysqlVariableNames[source], Value: value,
			Labels: map[string]string{"role": role, "kind": "variable"},
		})
	}
	if snapshot.Topology.ClusterStatus != "" || snapshot.Topology.LocalState != "" {
		primary, synced := 0.0, 0.0
		if snapshot.Topology.ClusterStatus == "Primary" {
			primary = 1
		}
		if snapshot.Topology.LocalState == "Synced" {
			synced = 1
		}
		for name, value := range map[string]float64{
			"maricap_wsrep_primary": primary, "maricap_wsrep_synced": synced,
			"maricap_wsrep_cluster_size": float64(snapshot.Topology.ClusterSize),
		} {
			result = append(result, model.MetricSample{
				Timestamp: snapshot.CapturedAt, Cluster: cluster, Node: snapshot.NodeID,
				Name: name, Value: value, Labels: map[string]string{"role": role},
			})
		}
	}
	return result
}

func FromHost(cluster, role string, snapshot host.Snapshot) []model.MetricSample {
	var result []model.MetricSample
	available := func(source string) bool {
		prefix := source + ":"
		for _, flag := range snapshot.QualityFlags {
			if strings.HasPrefix(flag, prefix) {
				return false
			}
		}
		return true
	}
	add := func(name string, value float64, labels map[string]string) {
		if labels == nil {
			labels = make(map[string]string)
		}
		labels["role"] = role
		result = append(result, model.MetricSample{
			Timestamp: snapshot.CapturedAt, Cluster: cluster, Node: snapshot.NodeID,
			Name: name, Value: value, Labels: labels,
			QualityFlags: append([]string(nil), snapshot.QualityFlags...),
		})
	}
	if available("meminfo") {
		add("maricap_host_memory_total_bytes", float64(snapshot.Memory.Total), nil)
		add("maricap_host_memory_available_bytes", float64(snapshot.Memory.Available), nil)
		add("maricap_host_swap_used_bytes", float64(snapshot.Memory.SwapUsed), nil)
	}
	if available("cgroup") {
		add("maricap_host_cgroup_memory_limit_bytes", float64(snapshot.CgroupMemoryLimit), nil)
	}
	if available("mariadb_rss") {
		add("maricap_host_mariadb_rss_bytes", float64(snapshot.MariaDBRSS), nil)
	}
	if available("cpu_stat") {
		add("maricap_host_cpu_total_ticks_total", float64(snapshot.CPU.Total), nil)
		add("maricap_host_cpu_busy_ticks_total", float64(snapshot.CPU.Busy), nil)
		add("maricap_host_cpu_cores", float64(snapshot.CPU.Cores), nil)
	}
	for resource, item := range map[string]struct {
		source   string
		pressure host.Pressure
	}{
		"cpu": {"cpu_psi", snapshot.CPUPressure}, "memory": {"memory_psi", snapshot.MemoryPressure},
		"io": {"disk_psi", snapshot.DiskPressure},
	} {
		if !available(item.source) {
			continue
		}
		pressure := item.pressure
		add("maricap_host_psi_some_avg10", pressure.SomeAvg10, map[string]string{"resource": resource})
		add("maricap_host_psi_full_avg10", pressure.FullAvg10, map[string]string{"resource": resource})
	}
	diskNames := []string(nil)
	if available("diskstats") {
		diskNames = sortedKeys(snapshot.Disks)
	}
	for _, device := range diskNames {
		disk := snapshot.Disks[device]
		labels := func() map[string]string { return map[string]string{"device": device} }
		add("maricap_host_disk_reads_total", float64(disk.Reads), labels())
		add("maricap_host_disk_writes_total", float64(disk.Writes), labels())
		add("maricap_host_disk_read_bytes_total", float64(disk.SectorsRead*512), labels())
		add("maricap_host_disk_written_bytes_total", float64(disk.SectorsWritten*512), labels())
		add("maricap_host_disk_io_milliseconds_total", float64(disk.IOMillis), labels())
		add("maricap_host_disk_weighted_milliseconds_total", float64(disk.WeightedMillis), labels())
	}
	networkNames := []string(nil)
	if available("netdev") {
		networkNames = sortedKeys(snapshot.Networks)
	}
	for _, device := range networkNames {
		network := snapshot.Networks[device]
		labels := func() map[string]string { return map[string]string{"device": device} }
		add("maricap_host_network_receive_bytes_total", float64(network.ReceiveBytes), labels())
		add("maricap_host_network_transmit_bytes_total", float64(network.TransmitBytes), labels())
		add("maricap_host_network_receive_drops_total", float64(network.ReceiveDrops), labels())
		add("maricap_host_network_transmit_drops_total", float64(network.TransmitDrops), labels())
	}
	if !available("df") {
		return result
	}
	for _, filesystem := range snapshot.Filesystems {
		labels := func() map[string]string {
			return map[string]string{"device": filesystem.Device, "mountpoint": cleanMountpoint(filesystem.Mountpoint)}
		}
		add("maricap_host_filesystem_size_bytes", float64(filesystem.Size), labels())
		add("maricap_host_filesystem_available_bytes", float64(filesystem.Available), labels())
	}
	return result
}

func sortedKeys[T any](items map[string]T) []string {
	result := make([]string, 0, len(items))
	for key := range items {
		result = append(result, key)
	}
	sort.Strings(result)
	return result
}

func cleanMountpoint(value string) string {
	value = strings.TrimSpace(value)
	if len(value) > 128 {
		return value[:128]
	}
	return value
}
