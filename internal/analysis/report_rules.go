package analysis

import (
	"fmt"
	"math"
	"time"

	"github.com/amixp/maricap/internal/model"
)

func analyzeBufferPool(dataset Dataset, evidence model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		physical := CounterRates(samplesForNode(dataset.Series["maricap_mysql_innodb_buffer_pool_reads_total"], node.ID), dataset.Interval)
		logical := CounterRates(samplesForNode(dataset.Series["maricap_mysql_innodb_buffer_pool_read_requests_total"], node.ID), dataset.Interval)
		waits := CounterRates(samplesForNode(dataset.Series["maricap_mysql_innodb_buffer_pool_wait_free_total"], node.ID), dataset.Interval)
		physicalRate, logicalRate := Quantile(physical, 0.95), Quantile(logical, 0.95)
		missRatio := 0.0
		if logicalRate > 0 {
			missRatio = physicalRate / logicalRate
		}
		if missRatio <= 0.01 && Quantile(waits, 0.95) == 0 {
			continue
		}
		current := latestForNode(dataset.Series["maricap_mysql_variable_innodb_buffer_pool_size_bytes"], node.ID)
		if current <= 0 {
			continue
		}
		available := Quantile(valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID), 0.10)
		recommended := current * 1.25
		if available > 0 {
			recommended = math.Min(recommended, current+available*0.5)
		}
		findings = append(findings, model.Finding{
			RuleID: "innodb.buffer_pool_size", Severity: model.SeverityWarning,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), evidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
			Observed:    model.Value{Value: current, Unit: "bytes"},
			Recommended: model.Value{Value: math.Ceil(recommended/(1024*1024)) * 1024 * 1024, Unit: "bytes"},
			Formula:     fmt.Sprintf("min(current * 1.25, current + p10(memory_available) * 0.5); miss_ratio=%.4f", missRatio),
			Reason:      "Физические чтения или ожидания свободной страницы показывают давление на прогретый buffer pool",
			ChangeClass: model.ChangeDynamic, Evidence: evidence,
		})
	}
	return findings
}

func analyzeTempTables(dataset Dataset, evidence model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		diskRates := CounterRates(samplesForNode(dataset.Series["maricap_mysql_created_tmp_disk_tables_total"], node.ID), dataset.Interval)
		allRates := CounterRates(samplesForNode(dataset.Series["maricap_mysql_created_tmp_tables_total"], node.ID), dataset.Interval)
		diskRate, allRate := Quantile(diskRates, 0.95), Quantile(allRates, 0.95)
		if allRate <= 0 || diskRate/allRate <= 0.20 {
			continue
		}
		current := math.Min(
			latestForNode(dataset.Series["maricap_mysql_variable_tmp_table_size_bytes"], node.ID),
			latestForNode(dataset.Series["maricap_mysql_variable_max_heap_table_size_bytes"], node.ID),
		)
		if current <= 0 {
			continue
		}
		findings = append(findings, model.Finding{
			RuleID: "session.tmp_table_size", Severity: model.SeverityWarning,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), evidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
			Observed:    model.Value{Value: diskRate / allRate, Unit: "ratio"},
			Recommended: model.Value{Value: current * 2, Unit: "bytes"},
			Formula:     "if p95(disk_tmp_rate / tmp_rate) > 0.20, test one doubling within memory-safe cap",
			Reason:      "Высокая доля disk temporary tables; сначала проверьте top digest и типы BLOB/TEXT",
			ChangeClass: model.ChangeDynamic, Evidence: evidence,
		})
	}
	return findings
}

func analyzeGaleraFlowControl(dataset Dataset, evidence model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		paused := Quantile(valuesForNode(dataset.Series["maricap_wsrep_flow_control_paused_ratio"], node.ID), 0.95)
		recvQueue := Quantile(valuesForNode(dataset.Series["maricap_wsrep_local_recv_queue_avg"], node.ID), 0.95)
		if paused <= 0.01 && recvQueue <= 1 {
			continue
		}
		current := latestForNode(dataset.Series["maricap_mysql_variable_wsrep_applier_threads"], node.ID)
		if current == 0 {
			current = latestForNode(dataset.Series["maricap_mysql_variable_wsrep_slave_threads"], node.ID)
		}
		if current == 0 {
			current = 4
		}
		certDistance := Quantile(valuesForNode(dataset.Series["maricap_wsrep_cert_deps_distance"], node.ID), 0.95)
		recommended := math.Min(math.Max(current+1, current*2), math.Max(current, certDistance))
		findings = append(findings, model.Finding{
			RuleID: "galera.applier_threads", Severity: model.SeverityWarning,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), evidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
			Observed:    model.Value{Value: current, Unit: "threads"},
			Recommended: model.Value{Value: math.Ceil(recommended), Unit: "threads"},
			Formula:     "min(max(current+1, current*2), max(current, p95(wsrep_cert_deps_distance)))",
			Reason:      fmt.Sprintf("p95 flow-control %.4f, recv queue %.2f; подтвердите свободный CPU перед увеличением", paused, recvQueue),
			ChangeClass: model.ChangeDynamic, Evidence: evidence,
		})
	}
	return findings
}

func analyzeResources(dataset Dataset, evidence model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	busyByNode := make(map[string]float64, len(dataset.Cluster.Nodes))
	totalBusy := 0.0
	for _, node := range dataset.Cluster.Nodes {
		busyByNode[node.ID] = busyCores(dataset, node.ID)
		totalBusy += busyByNode[node.ID]
	}
	for _, node := range dataset.Cluster.Nodes {
		cores := latestForNode(dataset.Series["maricap_host_cpu_cores"], node.ID)
		projected := 0.0
		for _, failed := range dataset.Cluster.Nodes {
			if failed.ID == node.ID {
				continue
			}
			remainingWeight := 0
			for _, survivor := range dataset.Cluster.Nodes {
				if survivor.ID != failed.ID {
					remainingWeight += survivor.Weight
				}
			}
			if remainingWeight > 0 {
				candidate := totalBusy * float64(node.Weight) / float64(remainingWeight)
				if candidate > projected {
					projected = candidate
				}
			}
		}
		requiredCores := RequiredResource(math.Max(busyByNode[node.ID], projected), dataset.Headroom)
		if cores > 0 && requiredCores > int(cores) {
			findings = append(findings, model.Finding{
				RuleID: "resource.cpu_cores", Severity: model.SeverityCritical,
				Confidence:  Confidence(dataset.To.Sub(dataset.From), evidence.Completeness),
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: cores, Unit: "cores"},
				Recommended: model.Value{Value: float64(requiredCores), Unit: "cores"},
				Formula:     fmt.Sprintf("ceil(max(p99_busy_cores=%.2f, N-1=%.2f) / %.2f)", busyByNode[node.ID], projected, 1-dataset.Headroom),
				Reason:      "После потери одного узла текущего CPU недостаточно для нагрузки с запасом 30%",
				ChangeClass: model.ChangeManual, Evidence: evidence,
			})
		}
		total := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
		availableValues := valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID)
		available := Quantile(availableValues, 0.10)
		memoryPSI := p95ByLabel(dataset.Series["maricap_host_psi_some_avg10"], node.ID, "resource", "memory")
		if total > 0 && (available/total < dataset.Headroom || memoryPSI > 0.10) {
			usedP99 := total - available
			required := math.Ceil(usedP99/(1-dataset.Headroom)/(1024*1024)) * 1024 * 1024
			findings = append(findings, model.Finding{
				RuleID: "resource.memory", Severity: model.SeverityCritical,
				Confidence: Confidence(dataset.To.Sub(dataset.From), evidence.Completeness),
				Scope:      model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:   model.Value{Value: total, Unit: "bytes"}, Recommended: model.Value{Value: required, Unit: "bytes"},
				Formula: "p99(memory_used) / 0.70", Reason: "Узел не сохраняет 30% запаса памяти или испытывает memory PSI",
				ChangeClass: model.ChangeManual, Evidence: evidence,
			})
		}
		ioPSI := p95ByLabel(dataset.Series["maricap_host_psi_some_avg10"], node.ID, "resource", "io")
		if ioPSI > 0.10 {
			writeRates := ratesForNodeAnyLabel(dataset.Series["maricap_host_disk_written_bytes_total"], node.ID, dataset.Interval)
			required := Quantile(writeRates, 0.99) / (1 - dataset.Headroom)
			findings = append(findings, model.Finding{
				RuleID: "resource.disk_write", Severity: model.SeverityWarning,
				Confidence:  Confidence(dataset.To.Sub(dataset.From), evidence.Completeness),
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: Quantile(writeRates, 0.99), Unit: "bytes_per_second"},
				Recommended: model.Value{Value: required, Unit: "bytes_per_second"},
				Formula:     "p99(write_bytes_per_second) / 0.70", Reason: "I/O PSI показывает очередь; требуется измеренная пропускная способность с запасом",
				ChangeClass: model.ChangeManual, Evidence: evidence,
			})
		}
	}
	return findings
}

func busyCores(dataset Dataset, node string) float64 {
	busyRates := CounterRates(samplesForNode(dataset.Series["maricap_host_cpu_busy_ticks_total"], node), dataset.Interval)
	totalRates := CounterRates(samplesForNode(dataset.Series["maricap_host_cpu_total_ticks_total"], node), dataset.Interval)
	busy, total := Quantile(busyRates, 0.99), Quantile(totalRates, 0.99)
	cores := latestForNode(dataset.Series["maricap_host_cpu_cores"], node)
	if total <= 0 || cores <= 0 {
		return 0
	}
	return math.Min(1, busy/total) * cores
}

func samplesForNode(samples []model.MetricSample, node string) []model.MetricSample {
	var result []model.MetricSample
	for _, sample := range samples {
		if sample.Node == node {
			result = append(result, sample)
		}
	}
	return result
}

func ratesForNodeAnyLabel(samples []model.MetricSample, node string, interval time.Duration) []float64 {
	groups := make(map[string][]model.MetricSample)
	for _, sample := range samples {
		if sample.Node != node {
			continue
		}
		key := sample.Labels["device"] + sample.Labels["mountpoint"]
		groups[key] = append(groups[key], sample)
	}
	var rates []float64
	for _, group := range groups {
		rates = append(rates, CounterRates(group, interval)...)
	}
	return rates
}

func p95ByLabel(samples []model.MetricSample, node, label, value string) float64 {
	var values []float64
	for _, sample := range samples {
		if sample.Node == node && sample.Labels[label] == value {
			values = append(values, sample.Value)
		}
	}
	return Quantile(values, 0.95)
}
