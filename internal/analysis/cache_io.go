package analysis

import (
	"fmt"
	"math"

	"github.com/amixp/maricap/internal/model"
)

func analyzeCachesAndIO(dataset Dataset, evidence model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	confidence := Confidence(dataset.To.Sub(dataset.From), evidence.Completeness)
	for _, node := range dataset.Cluster.Nodes {
		connectionRate := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_connections_total"], node.ID), dataset.Interval), 0.95)
		threadRate := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_threads_created_total"], node.ID), dataset.Interval), 0.95)
		if connectionRate > 0 && threadRate/connectionRate > 0.05 {
			current := latestForNode(dataset.Series["maricap_mysql_variable_thread_cache_size"], node.ID)
			connected := Quantile(valuesForNode(dataset.Series["maricap_mysql_threads_connected"], node.ID), 0.99)
			recommended := math.Ceil(math.Max(current+8, connected*1.25))
			maxConnections := latestForNode(dataset.Series["maricap_mysql_variable_max_connections"], node.ID)
			if maxConnections > 0 {
				recommended = math.Min(recommended, maxConnections)
			}
			findings = append(findings, model.Finding{
				RuleID: "cache.thread_cache_size", Severity: model.SeverityWarning, Confidence: confidence,
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: threadRate / connectionRate, Unit: "created_threads_per_connection"},
				Recommended: model.Value{Value: recommended, Unit: "threads"},
				Formula:     "min(max_connections, max(current+8, ceil(p99(threads_connected)*1.25)))",
				Reason:      "Более 5% соединений создают новый thread; увеличьте cache без превышения max_connections",
				ChangeClass: model.ChangeDynamic, Evidence: evidence,
			})
		}

		overflows := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_table_open_cache_overflows_total"], node.ID), dataset.Interval), 0.95)
		if overflows > 0 {
			current := latestForNode(dataset.Series["maricap_mysql_variable_table_open_cache"], node.ID)
			openTables := Quantile(valuesForNode(dataset.Series["maricap_mysql_open_tables"], node.ID), 0.99)
			if current > 0 {
				recommended := math.Ceil(math.Max(current*1.25, openTables/(1-dataset.Headroom)))
				findings = append(findings, model.Finding{
					RuleID: "cache.table_open_cache", Severity: model.SeverityWarning, Confidence: confidence,
					Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
					Observed:    model.Value{Value: overflows, Unit: "overflows_per_second"},
					Recommended: model.Value{Value: recommended, Unit: "tables"},
					Formula:     "ceil(max(current*1.25, p99(open_tables)/(1-headroom)))",
					Reason:      "Table_open_cache_overflows растёт; проверьте также open_files_limit и лимит файлов systemd",
					ChangeClass: model.ChangeDynamic, Evidence: evidence,
				})
			}
		}

		writeIOPS := Quantile(ratesForNodeAnyLabel(dataset.Series["maricap_host_disk_writes_total"], node.ID, dataset.Interval), 0.99)
		currentIO := latestForNode(dataset.Series["maricap_mysql_variable_innodb_io_capacity"], node.ID)
		requiredIO := math.Ceil(writeIOPS / (1 - dataset.Headroom))
		if writeIOPS > 0 && requiredIO > currentIO {
			findings = append(findings,
				model.Finding{
					RuleID: "innodb.io_capacity", Severity: model.SeverityWarning, Confidence: confidence,
					Scope:    model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
					Observed: model.Value{Value: writeIOPS, Unit: "iops"}, Recommended: model.Value{Value: requiredIO, Unit: "iops"},
					Formula:     "ceil(p99(host_write_iops)/(1-headroom))",
					Reason:      "Фоновая InnoDB ёмкость ниже измеренной записи; подтвердите IOPS отдельным storage benchmark",
					ChangeClass: model.ChangeDynamic, Evidence: evidence,
				},
				model.Finding{
					RuleID: "innodb.io_capacity_max", Severity: model.SeverityInfo, Confidence: confidence,
					Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
					Observed:    model.Value{Value: latestForNode(dataset.Series["maricap_mysql_variable_innodb_io_capacity_max"], node.ID), Unit: "iops"},
					Recommended: model.Value{Value: requiredIO * 2, Unit: "iops"},
					Formula:     "2 * recommended(innodb_io_capacity)",
					Reason:      "Кратковременный ceiling для flushing при сохранении измеренного базового I/O budget",
					ChangeClass: model.ChangeDynamic, Evidence: evidence,
				},
			)
		}

		redoRate := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_innodb_os_log_written_bytes_total"], node.ID), dataset.Interval), 0.95)
		currentRedo := latestForNode(dataset.Series["maricap_mysql_variable_innodb_log_file_size_bytes"], node.ID)
		const extent = 16 * 1024 * 1024
		recommendedRedo := math.Ceil(redoRate*3600*(1+dataset.Headroom)/extent) * extent
		if redoRate > 0 && recommendedRedo > currentRedo {
			findings = append(findings, model.Finding{
				RuleID: "innodb.redo_log_size", Severity: model.SeverityInfo, Confidence: confidence,
				Scope:    model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed: model.Value{Value: currentRedo, Unit: "bytes"}, Recommended: model.Value{Value: recommendedRedo, Unit: "bytes"},
				Formula:     fmt.Sprintf("round_16MiB(p95(redo_bytes_per_second) * 1h * %.2f)", 1+dataset.Headroom),
				Reason:      "Redo покрывает около часа p95 записи; изменение log file выполняется только через штатный rolling maintenance",
				ChangeClass: model.ChangeRestartNeeded, RequiresRestart: true, Evidence: evidence,
			})
		}
	}
	return findings
}
