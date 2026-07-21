package report

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

type SeriesSource interface {
	QueryRange(context.Context, string, string, time.Time, time.Time, time.Duration) ([]model.MetricSample, string, error)
}

type DigestSource interface {
	QueryDigests(context.Context, string, time.Time, time.Time, int) ([]model.DigestAggregate, error)
}

type Builder struct {
	Source  SeriesSource
	Digests DigestSource
}

var metricNames = []string{
	"maricap_mysql_threads_connected",
	"maricap_mysql_variable_max_connections",
	"maricap_mysql_connections_total",
	"maricap_mysql_connection_errors_max_connections_total",
	"maricap_mysql_threads_created_total",
	"maricap_mysql_open_tables",
	"maricap_mysql_opened_tables_total",
	"maricap_mysql_table_open_cache_overflows_total",
	"maricap_mysql_created_tmp_tables_total",
	"maricap_mysql_created_tmp_disk_tables_total",
	"maricap_mysql_innodb_buffer_pool_reads_total",
	"maricap_mysql_innodb_buffer_pool_read_requests_total",
	"maricap_mysql_innodb_buffer_pool_wait_free_total",
	"maricap_mysql_innodb_os_log_written_bytes_total",
	"maricap_mysql_innodb_log_waits_total",
	"maricap_wsrep_received_bytes_total",
	"maricap_wsrep_flow_control_paused_ratio",
	"maricap_wsrep_local_recv_queue_avg",
	"maricap_wsrep_local_send_queue_avg",
	"maricap_wsrep_cert_deps_distance",
	"maricap_host_memory_total_bytes",
	"maricap_host_memory_available_bytes",
	"maricap_host_cgroup_memory_limit_bytes",
	"maricap_host_mariadb_rss_bytes",
	"maricap_host_cpu_total_ticks_total",
	"maricap_host_cpu_busy_ticks_total",
	"maricap_host_cpu_cores",
	"maricap_host_psi_some_avg10",
	"maricap_host_disk_written_bytes_total",
	"maricap_host_disk_writes_total",
	"maricap_host_network_receive_bytes_total",
	"maricap_host_network_transmit_bytes_total",
	"maricap_host_network_receive_drops_total",
	"maricap_host_network_transmit_drops_total",
	"maricap_mysql_variable_innodb_buffer_pool_size_bytes",
	"maricap_mysql_variable_tmp_table_size_bytes",
	"maricap_mysql_variable_max_heap_table_size_bytes",
	"maricap_mysql_variable_thread_stack_bytes",
	"maricap_mysql_variable_thread_cache_size",
	"maricap_mysql_variable_table_open_cache",
	"maricap_mysql_variable_open_files_limit",
	"maricap_mysql_variable_innodb_io_capacity",
	"maricap_mysql_variable_innodb_io_capacity_max",
	"maricap_mysql_variable_innodb_log_file_size_bytes",
	"maricap_mysql_variable_net_buffer_length_bytes",
	"maricap_mysql_variable_sort_buffer_size_bytes",
	"maricap_mysql_variable_join_buffer_size_bytes",
	"maricap_mysql_variable_read_buffer_size_bytes",
	"maricap_mysql_variable_read_rnd_buffer_size_bytes",
	"maricap_mysql_variable_wsrep_applier_threads",
	"maricap_mysql_variable_wsrep_slave_threads",
}

func (b Builder) Build(ctx context.Context, cfg config.Config, cluster config.ClusterConfig, from, to time.Time) (model.Report, error) {
	if b.Source == nil {
		return model.Report{}, fmt.Errorf("series source is required")
	}
	series := make(map[string][]model.MetricSample, len(metricNames))
	backend := ""
	var failures []string
	for _, name := range metricNames {
		samples, sourceBackend, err := b.Source.QueryRange(ctx, cluster.ID, name, from, to, cfg.Policy.SampleInterval)
		if err != nil {
			failures = append(failures, name+": "+err.Error())
			continue
		}
		series[name] = samples
		if sourceBackend != "" {
			if backend == "" {
				backend = sourceBackend
			} else if backend != sourceBackend {
				backend = "mixed"
			}
		}
	}
	if len(series["maricap_mysql_threads_connected"]) == 0 && len(failures) > 0 {
		return model.Report{}, fmt.Errorf("required connection history unavailable: %s", strings.Join(failures, "; "))
	}
	var digests []model.DigestAggregate
	if b.Digests != nil {
		var err error
		digests, err = b.Digests.QueryDigests(ctx, cluster.ID, from, to, 100)
		if err != nil {
			return model.Report{}, fmt.Errorf("query digest history: %w", err)
		}
	}
	return analysis.Analyze(analysis.Dataset{
		Cluster: cluster, From: from, To: to, Interval: cfg.Policy.SampleInterval,
		Headroom: cfg.Policy.Headroom, ISTWindow: cfg.Policy.ISTWindow,
		Backend: backend, Series: series, Digests: digests,
	})
}

func RenderJSON(writer io.Writer, value model.Report) error {
	encoder := json.NewEncoder(writer)
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}

func RenderText(writer io.Writer, value model.Report) error {
	if _, err := fmt.Fprintf(writer,
		"MariCap: кластер %s\nПериод: %s — %s\nИсточник: %s, полнота: %.1f%%\n\n",
		value.Cluster, value.Evidence.From.Format(time.RFC3339), value.Evidence.To.Format(time.RFC3339),
		value.SourceBackend, value.Evidence.Completeness*100,
	); err != nil {
		return err
	}
	for _, finding := range value.Findings {
		scope := finding.Scope.Cluster
		if finding.Scope.Node != "" {
			scope += "/" + finding.Scope.Node
		}
		if _, err := fmt.Fprintf(writer,
			"[%s] %s (%s, уверенность=%s)\n  Сейчас: %.4g %s; рекомендация: %.4g %s\n  %s\n  Формула: %s\n\n",
			strings.ToUpper(string(finding.Severity)), finding.RuleID, scope, finding.Confidence,
			finding.Observed.Value, finding.Observed.Unit, finding.Recommended.Value, finding.Recommended.Unit,
			finding.Reason, finding.Formula,
		); err != nil {
			return err
		}
	}
	if len(value.QueryDigests) > 0 {
		if _, err := fmt.Fprintln(writer, "Тяжёлые query digests:"); err != nil {
			return err
		}
		items := append([]model.DigestAggregate(nil), value.QueryDigests...)
		sort.Slice(items, func(i, j int) bool { return items[i].TimerWait > items[j].TimerWait })
		for index, digest := range items {
			if index >= 10 {
				break
			}
			text := digest.DigestText
			if len(text) > 160 {
				text = text[:160] + "…"
			}
			if _, err := fmt.Fprintf(writer, "  %s count=%d timer=%d: %s\n", digest.Digest, digest.Count, digest.TimerWait, text); err != nil {
				return err
			}
		}
	}
	return nil
}
