package analysis

import (
	"fmt"
	"math"

	"github.com/amixp/maricap/internal/model"
)

func analyzeCachesAndIO(dataset Dataset, _ model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		connectionRate := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_connections_total"], node.ID), dataset.Interval), 0.95)
		threadRate := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_threads_created_total"], node.ID), dataset.Interval), 0.95)
		if connectionRate > 0 && threadRate/connectionRate > 0.05 {
			ruleEvidence := evidenceForNode(dataset, node.ID,
				"maricap_mysql_connections_total",
				"maricap_mysql_threads_created_total",
				"maricap_mysql_variable_thread_cache_size",
				"maricap_mysql_threads_connected",
				"maricap_mysql_variable_max_connections",
				"maricap_mysql_variable_thread_stack_bytes",
				"maricap_host_memory_total_bytes",
				"maricap_host_memory_available_bytes",
			)
			current := latestForNode(dataset.Series["maricap_mysql_variable_thread_cache_size"], node.ID)
			connected := Quantile(valuesForNode(dataset.Series["maricap_mysql_threads_connected"], node.ID), 0.99)
			recommended := math.Ceil(math.Max(current+8, connected*1.25))
			maxConnections := latestForNode(dataset.Series["maricap_mysql_variable_max_connections"], node.ID)
			if maxConnections > 0 {
				recommended = math.Min(recommended, maxConnections)
			}
			available := Quantile(valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID), 0.10)
			totalMemory := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
			threadStack := latestForNode(dataset.Series["maricap_mysql_variable_thread_stack_bytes"], node.ID)
			changeClass := model.ChangeDynamic
			var suppressedBy []string
			if available <= 0 || totalMemory <= 0 || threadStack <= 0 {
				changeClass = model.ChangeManual
				suppressedBy = []string{"missing_memory_evidence"}
			} else if available <= totalMemory*dataset.Headroom {
				changeClass = model.ChangeManual
				suppressedBy = []string{"memory_headroom"}
			} else {
				maxSafeIncrease := math.Floor((available - totalMemory*dataset.Headroom) * 0.05 / threadStack)
				if maxSafeIncrease < 1 {
					changeClass = model.ChangeManual
					suppressedBy = []string{"memory_headroom"}
				} else {
					recommended = math.Min(recommended, current+maxSafeIncrease)
				}
			}
			findings = append(findings, model.Finding{
				RuleID: "cache.thread_cache_size", Severity: model.SeverityWarning,
				Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: threadRate / connectionRate, Unit: "created_threads_per_connection"},
				Recommended: model.Value{Value: recommended, Unit: "threads"},
				Formula:     "min(max_connections, max(current+8, ceil(p99(threads_connected)*1.25)), current+(p10(memory_available)-memory_total*headroom)*0.05/thread_stack)",
				Reason:      "Более 5% соединений создают новый thread; увеличьте cache без превышения max_connections",
				ChangeClass: changeClass, SuppressedBy: suppressedBy, Evidence: ruleEvidence,
			})
		}

		overflows := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_table_open_cache_overflows_total"], node.ID), dataset.Interval), 0.95)
		if overflows > 0 {
			ruleEvidence := evidenceForNode(dataset, node.ID,
				"maricap_mysql_table_open_cache_overflows_total",
				"maricap_mysql_variable_table_open_cache",
				"maricap_mysql_open_tables",
				"maricap_mysql_variable_open_files_limit",
				"maricap_host_memory_total_bytes",
				"maricap_host_memory_available_bytes",
			)
			current := latestForNode(dataset.Series["maricap_mysql_variable_table_open_cache"], node.ID)
			openTables := Quantile(valuesForNode(dataset.Series["maricap_mysql_open_tables"], node.ID), 0.99)
			if current > 0 {
				recommended := math.Ceil(math.Max(current*1.25, openTables/(1-dataset.Headroom)))
				openFilesLimit := latestForNode(dataset.Series["maricap_mysql_variable_open_files_limit"], node.ID)
				totalMemory := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
				availableMemory := Quantile(valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID), 0.10)
				changeClass := model.ChangeDynamic
				var suppressedBy []string
				if openFilesLimit <= 0 || totalMemory <= 0 || availableMemory <= 0 {
					changeClass = model.ChangeManual
					suppressedBy = []string{"missing_resource_evidence"}
				} else if availableMemory <= totalMemory*dataset.Headroom {
					changeClass = model.ChangeManual
					suppressedBy = []string{"memory_headroom"}
				} else {
					fileSafeCap := math.Floor(openFilesLimit * 0.50)
					recommended = math.Min(recommended, fileSafeCap)
					if recommended <= current {
						changeClass = model.ChangeManual
						suppressedBy = []string{"open_files_headroom"}
					}
				}
				findings = append(findings, model.Finding{
					RuleID: "cache.table_open_cache", Severity: model.SeverityWarning,
					Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
					Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
					Observed:    model.Value{Value: overflows, Unit: "overflows_per_second"},
					Recommended: model.Value{Value: recommended, Unit: "tables"},
					Formula:     "min(ceil(max(current*1.25, p99(open_tables)/(1-headroom))), floor(open_files_limit*0.50))",
					Reason:      "Table_open_cache_overflows растёт; проверьте также open_files_limit и лимит файлов systemd",
					ChangeClass: changeClass, SuppressedBy: suppressedBy, Evidence: ruleEvidence,
				})
			}
		}

		writeIOPS := Quantile(ratesForNodeAnyLabel(dataset.Series["maricap_host_disk_writes_total"], node.ID, dataset.Interval), 0.99)
		currentIO := latestForNode(dataset.Series["maricap_mysql_variable_innodb_io_capacity"], node.ID)
		requiredIO := math.Ceil(writeIOPS / (1 - dataset.Headroom))
		if writeIOPS > 0 && requiredIO > currentIO {
			ruleEvidence := evidenceForNode(dataset, node.ID,
				"maricap_host_disk_writes_total",
				"maricap_mysql_variable_innodb_io_capacity",
				"maricap_mysql_variable_innodb_io_capacity_max",
			)
			findings = append(findings,
				model.Finding{
					RuleID: "innodb.io_capacity", Severity: model.SeverityWarning,
					Confidence: Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
					Scope:      model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
					Observed:   model.Value{Value: writeIOPS, Unit: "iops"}, Recommended: model.Value{Value: requiredIO, Unit: "iops"},
					Formula:     "ceil(p99(host_write_iops)/(1-headroom))",
					Reason:      "Фоновая InnoDB ёмкость ниже измеренной записи; подтвердите IOPS отдельным storage benchmark",
					ChangeClass: model.ChangeManual, SuppressedBy: []string{"requires_storage_benchmark"}, Evidence: ruleEvidence,
				},
				model.Finding{
					RuleID: "innodb.io_capacity_max", Severity: model.SeverityInfo,
					Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
					Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
					Observed:    model.Value{Value: latestForNode(dataset.Series["maricap_mysql_variable_innodb_io_capacity_max"], node.ID), Unit: "iops"},
					Recommended: model.Value{Value: requiredIO * 2, Unit: "iops"},
					Formula:     "2 * recommended(innodb_io_capacity)",
					Reason:      "Кратковременный ceiling для flushing при сохранении измеренного базового I/O budget",
					ChangeClass: model.ChangeManual, SuppressedBy: []string{"requires_storage_benchmark"}, Evidence: ruleEvidence,
				},
			)
		}

		redoRate := Quantile(CounterRates(samplesForNode(dataset.Series["maricap_mysql_innodb_os_log_written_bytes_total"], node.ID), dataset.Interval), 0.95)
		currentRedo := latestForNode(dataset.Series["maricap_mysql_variable_innodb_log_file_size_bytes"], node.ID)
		const extent = 16 * 1024 * 1024
		recommendedRedo := math.Ceil(redoRate*3600*(1+dataset.Headroom)/extent) * extent
		if redoRate > 0 && recommendedRedo > currentRedo {
			ruleEvidence := evidenceForNode(dataset, node.ID,
				"maricap_mysql_innodb_os_log_written_bytes_total",
				"maricap_mysql_variable_innodb_log_file_size_bytes",
			)
			findings = append(findings, model.Finding{
				RuleID: "innodb.redo_log_size", Severity: model.SeverityInfo,
				Confidence: Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
				Scope:      model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:   model.Value{Value: currentRedo, Unit: "bytes"}, Recommended: model.Value{Value: recommendedRedo, Unit: "bytes"},
				Formula:     fmt.Sprintf("round_16MiB(p95(redo_bytes_per_second) * 1h * %.2f)", 1+dataset.Headroom),
				Reason:      "Redo покрывает около часа p95 записи; изменение log file выполняется только через штатный rolling maintenance",
				ChangeClass: model.ChangeRestartNeeded, RequiresRestart: true, Evidence: ruleEvidence,
			})
		}
	}
	return findings
}
