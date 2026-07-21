package analysis

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

func analyzeBufferPool(dataset Dataset, _ model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		ruleEvidence := evidenceForNode(dataset, node.ID,
			"maricap_mysql_innodb_buffer_pool_reads_total",
			"maricap_mysql_innodb_buffer_pool_read_requests_total",
			"maricap_mysql_innodb_buffer_pool_wait_free_total",
			"maricap_mysql_variable_innodb_buffer_pool_size_bytes",
			"maricap_host_memory_total_bytes",
			"maricap_host_memory_available_bytes",
		)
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
		totalMemory := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
		recommended := current * 1.25
		changeClass := model.ChangeDynamic
		var suppressedBy []string
		if available <= 0 || totalMemory <= 0 {
			changeClass = model.ChangeManual
			suppressedBy = []string{"missing_memory_evidence"}
		} else if safeGrowth := available - totalMemory*dataset.Headroom; safeGrowth <= 0 {
			changeClass = model.ChangeManual
			suppressedBy = []string{"memory_headroom"}
		} else {
			recommended = math.Min(recommended, current+safeGrowth*0.5)
		}
		findings = append(findings, model.Finding{
			RuleID: "innodb.buffer_pool_size", Severity: model.SeverityWarning,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
			Observed:    model.Value{Value: current, Unit: "bytes"},
			Recommended: model.Value{Value: math.Ceil(recommended/(1024*1024)) * 1024 * 1024, Unit: "bytes"},
			Formula:     fmt.Sprintf("min(current * 1.25, current + p10(memory_available) * 0.5); miss_ratio=%.4f", missRatio),
			Reason:      "Физические чтения или ожидания свободной страницы показывают давление на прогретый buffer pool",
			ChangeClass: changeClass, SuppressedBy: suppressedBy, Evidence: ruleEvidence,
		})
	}
	return findings
}

func analyzeTempTables(dataset Dataset, _ model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		ruleEvidence := evidenceForNode(dataset, node.ID,
			"maricap_mysql_created_tmp_disk_tables_total",
			"maricap_mysql_created_tmp_tables_total",
			"maricap_mysql_variable_tmp_table_size_bytes",
			"maricap_mysql_variable_max_heap_table_size_bytes",
			"maricap_mysql_threads_connected",
			"maricap_mysql_variable_max_connections",
			"maricap_host_memory_total_bytes",
			"maricap_host_memory_available_bytes",
		)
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
		available := Quantile(valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID), 0.10)
		totalMemory := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
		activeConnections := Quantile(valuesForNode(dataset.Series["maricap_mysql_threads_connected"], node.ID), 0.99)
		budgetConnections := math.Max(activeConnections, latestForNode(dataset.Series["maricap_mysql_variable_max_connections"], node.ID))
		recommended := current * 2
		changeClass := model.ChangeDynamic
		var suppressedBy []string
		if available <= 0 || totalMemory <= 0 || budgetConnections <= 0 {
			changeClass = model.ChangeManual
			suppressedBy = []string{"missing_memory_evidence"}
		} else if available <= totalMemory*dataset.Headroom {
			changeClass = model.ChangeManual
			suppressedBy = []string{"memory_headroom"}
		} else {
			// Temporary-table limits are per-session. Spend no more than 25% of
			// p10 available memory if all currently active sessions use the cap.
			recommended = math.Min(recommended, current+(available-totalMemory*dataset.Headroom)*0.25/budgetConnections)
		}
		findings = append(findings, model.Finding{
			RuleID: "session.tmp_table_size", Severity: model.SeverityWarning,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
			Observed:    model.Value{Value: diskRate / allRate, Unit: "ratio"},
			Recommended: model.Value{Value: math.Floor(recommended), Unit: "bytes"},
			Formula:     "min(current*2, current + (p10(memory_available)-memory_total*headroom)*0.25/max(p99(threads_connected), max_connections))",
			Reason:      "Высокая доля disk temporary tables; сначала проверьте top digest и типы BLOB/TEXT",
			ChangeClass: changeClass, SuppressedBy: suppressedBy, Evidence: ruleEvidence,
		})
	}
	return findings
}

func analyzeGaleraFlowControl(dataset Dataset, _ model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	for _, node := range dataset.Cluster.Nodes {
		ruleEvidence := evidenceForNode(dataset, node.ID,
			"maricap_wsrep_flow_control_paused_ratio",
			"maricap_wsrep_local_recv_queue_avg",
			"maricap_wsrep_cert_deps_distance",
			"maricap_host_cpu_cores",
			"maricap_host_cpu_busy_ticks_total",
			"maricap_host_cpu_total_ticks_total",
		)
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
		cores := latestForNode(dataset.Series["maricap_host_cpu_cores"], node.ID)
		cpuBusySamples := samplesForNode(dataset.Series["maricap_host_cpu_busy_ticks_total"], node.ID)
		cpuTotalSamples := samplesForNode(dataset.Series["maricap_host_cpu_total_ticks_total"], node.ID)
		changeClass := model.ChangeDynamic
		var suppressedBy []string
		if cores <= 0 || len(cpuBusySamples) < 2 || len(cpuTotalSamples) < 2 {
			changeClass = model.ChangeManual
			suppressedBy = []string{"missing_cpu_evidence"}
		} else if busyCores(dataset, node.ID) >= cores*(1-dataset.Headroom) {
			changeClass = model.ChangeManual
			suppressedBy = []string{"cpu_headroom"}
		}
		findings = append(findings, model.Finding{
			RuleID: "galera.applier_threads", Severity: model.SeverityWarning,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
			Observed:    model.Value{Value: current, Unit: "threads"},
			Recommended: model.Value{Value: math.Ceil(recommended), Unit: "threads"},
			Formula:     "min(max(current+1, current*2), max(current, p95(wsrep_cert_deps_distance)))",
			Reason:      fmt.Sprintf("p95 flow-control %.4f, recv queue %.2f; подтвердите свободный CPU перед увеличением", paused, recvQueue),
			ChangeClass: changeClass, SuppressedBy: suppressedBy, Evidence: ruleEvidence,
		})
	}
	return findings
}

func analyzeResources(dataset Dataset, _ model.EvidenceWindow) []model.Finding {
	var findings []model.Finding
	busyByNode := make(map[string]float64, len(dataset.Cluster.Nodes))
	memoryUsedByNode := make(map[string]float64, len(dataset.Cluster.Nodes))
	diskWriteByNode := make(map[string]float64, len(dataset.Cluster.Nodes))
	networkByNode := make(map[string]float64, len(dataset.Cluster.Nodes))
	for _, node := range dataset.Cluster.Nodes {
		busyByNode[node.ID] = busyCores(dataset, node.ID)
		total := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
		available := Quantile(valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID), 0.10)
		if total > available {
			memoryUsedByNode[node.ID] = total - available
		}
		diskWriteByNode[node.ID] = Quantile(ratesForNodeAnyLabel(dataset.Series["maricap_host_disk_written_bytes_total"], node.ID, dataset.Interval), 0.99)
		networkByNode[node.ID] = Quantile(ratesForNodeSeries([][]model.MetricSample{
			dataset.Series["maricap_host_network_receive_bytes_total"],
			dataset.Series["maricap_host_network_transmit_bytes_total"],
		}, node.ID, dataset.Interval), 0.99)
	}
	cpuEvidence := evidenceForCluster(dataset,
		"maricap_host_cpu_cores", "maricap_host_cpu_busy_ticks_total", "maricap_host_cpu_total_ticks_total")
	memoryEvidence := evidenceForCluster(dataset,
		"maricap_host_memory_total_bytes", "maricap_host_memory_available_bytes")
	diskEvidence := evidenceForCluster(dataset, "maricap_host_disk_written_bytes_total")
	networkEvidence := evidenceForCluster(dataset,
		"maricap_host_network_receive_bytes_total", "maricap_host_network_transmit_bytes_total")
	for _, node := range dataset.Cluster.Nodes {
		cores := latestForNode(dataset.Series["maricap_host_cpu_cores"], node.ID)
		projected := projectedNMinusOne(busyByNode, node.ID, dataset.Cluster.Nodes)
		requiredCores := RequiredResource(math.Max(busyByNode[node.ID], projected), dataset.Headroom)
		if cores > 0 && requiredCores > int(cores) {
			findings = append(findings, model.Finding{
				RuleID: "resource.cpu_cores", Severity: model.SeverityCritical,
				Confidence:  Confidence(dataset.To.Sub(dataset.From), cpuEvidence.Completeness),
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: cores, Unit: "cores"},
				Recommended: model.Value{Value: float64(requiredCores), Unit: "cores"},
				Formula:     fmt.Sprintf("ceil(max(p99_busy_cores=%.2f, N-1=%.2f) / %.2f)", busyByNode[node.ID], projected, 1-dataset.Headroom),
				Reason:      "После потери одного узла текущего CPU недостаточно для нагрузки с запасом 30%",
				ChangeClass: model.ChangeManual, Evidence: cpuEvidence,
			})
		}
		total := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node.ID)
		availableValues := valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node.ID)
		available := Quantile(availableValues, 0.10)
		memoryPSI := p95ByLabel(dataset.Series["maricap_host_psi_some_avg10"], node.ID, "resource", "memory")
		projectedMemory := projectedNMinusOne(memoryUsedByNode, node.ID, dataset.Cluster.Nodes)
		requiredMemory := math.Ceil(math.Max(memoryUsedByNode[node.ID], projectedMemory)/(1-dataset.Headroom)/(1024*1024)) * 1024 * 1024
		if total > 0 && (requiredMemory > total || available/total < dataset.Headroom || memoryPSI > 0.10) {
			findings = append(findings, model.Finding{
				RuleID: "resource.memory", Severity: model.SeverityCritical,
				Confidence: Confidence(dataset.To.Sub(dataset.From), memoryEvidence.Completeness),
				Scope:      model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:   model.Value{Value: total, Unit: "bytes"}, Recommended: model.Value{Value: requiredMemory, Unit: "bytes"},
				Formula:     fmt.Sprintf("round_MiB(max(p99(memory_used)=%.0f, N-1=%.0f) / %.2f)", memoryUsedByNode[node.ID], projectedMemory, 1-dataset.Headroom),
				Reason:      "Узел не покрывает N-1 память с запасом 30% или испытывает memory PSI",
				ChangeClass: model.ChangeManual, Evidence: memoryEvidence,
			})
		}
		ioPSI := p95ByLabel(dataset.Series["maricap_host_psi_some_avg10"], node.ID, "resource", "io")
		projectedDisk := projectedNMinusOne(diskWriteByNode, node.ID, dataset.Cluster.Nodes)
		if diskWriteByNode[node.ID] > 0 {
			required := math.Max(diskWriteByNode[node.ID], projectedDisk) / (1 - dataset.Headroom)
			severity := model.SeverityInfo
			if ioPSI > 0.10 {
				severity = model.SeverityWarning
			}
			findings = append(findings, model.Finding{
				RuleID: "resource.disk_write", Severity: severity,
				Confidence:  Confidence(dataset.To.Sub(dataset.From), diskEvidence.Completeness),
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: diskWriteByNode[node.ID], Unit: "bytes_per_second"},
				Recommended: model.Value{Value: required, Unit: "bytes_per_second"},
				Formula:     fmt.Sprintf("max(p99(write_bytes_per_second)=%.0f, N-1=%.0f) / %.2f", diskWriteByNode[node.ID], projectedDisk, 1-dataset.Headroom),
				Reason:      "Требуемая N-1 пропускная способность диска с запасом; при warning I/O PSI уже показывает очередь",
				ChangeClass: model.ChangeManual, Evidence: diskEvidence,
			})
		}
		dropRate := Quantile(ratesForNodeSeries([][]model.MetricSample{
			dataset.Series["maricap_host_network_receive_drops_total"],
			dataset.Series["maricap_host_network_transmit_drops_total"],
		}, node.ID, dataset.Interval), 0.99)
		projectedNetwork := projectedNMinusOne(networkByNode, node.ID, dataset.Cluster.Nodes)
		if networkByNode[node.ID] > 0 {
			severity := model.SeverityInfo
			if dropRate > 0 {
				severity = model.SeverityWarning
			}
			findings = append(findings, model.Finding{
				RuleID: "resource.network", Severity: severity,
				Confidence:  Confidence(dataset.To.Sub(dataset.From), networkEvidence.Completeness),
				Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: node.ID},
				Observed:    model.Value{Value: networkByNode[node.ID], Unit: "bytes_per_second"},
				Recommended: model.Value{Value: math.Max(networkByNode[node.ID], projectedNetwork) / (1 - dataset.Headroom), Unit: "bytes_per_second"},
				Formula:     fmt.Sprintf("max(p99(rx+tx)=%.0f, N-1=%.0f) / %.2f", networkByNode[node.ID], projectedNetwork, 1-dataset.Headroom),
				Reason:      fmt.Sprintf("Требуемая N-1 пропускная способность сети с запасом; p99 drops %.2f/s", dropRate),
				ChangeClass: model.ChangeManual, Evidence: networkEvidence,
			})
		}
	}
	return findings
}

func projectedNMinusOne(loadByNode map[string]float64, nodeID string, nodes []config.NodeConfig) float64 {
	if len(loadByNode) == 0 || len(nodes) < 2 {
		return 0
	}
	projected := 0.0
	for _, failed := range nodes {
		if failed.ID == nodeID {
			continue
		}
		var target config.NodeConfig
		for _, candidate := range nodes {
			if candidate.ID == nodeID {
				target = candidate
				break
			}
		}
		if !roleCompatible(target.Role, failed.Role) {
			continue
		}
		remainingWeight := 0
		targetWeight := 0
		poolLoad := 0.0
		for _, survivor := range nodes {
			if survivor.ID != failed.ID && roleCompatible(survivor.Role, failed.Role) {
				remainingWeight += survivor.Weight
			}
			if roleCompatible(survivor.Role, failed.Role) {
				poolLoad += loadByNode[survivor.ID]
			}
			if survivor.ID == nodeID {
				targetWeight = survivor.Weight
			}
		}
		if remainingWeight > 0 && targetWeight > 0 {
			candidate := poolLoad * float64(targetWeight) / float64(remainingWeight)
			if candidate > projected {
				projected = candidate
			}
		}
	}
	return projected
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
	return ratesForNodeSeries([][]model.MetricSample{samples}, node, interval)
}

func ratesForNodeSeries(series [][]model.MetricSample, node string, interval time.Duration) []float64 {
	groups := make(map[string][]model.MetricSample)
	for seriesIndex, samples := range series {
		for _, sample := range samples {
			if sample.Node != node {
				continue
			}
			key := fmt.Sprintf("%d\x00%s\x00%s\x00%s", seriesIndex, sample.Labels["device"], sample.Labels["mountpoint"], sample.Labels["interface"])
			groups[key] = append(groups[key], sample)
		}
	}
	summed := make(map[int64]float64)
	for _, group := range groups {
		sort.Slice(group, func(i, j int) bool { return group[i].Timestamp.Before(group[j].Timestamp) })
		for index := 1; index < len(group); index++ {
			previous, current := group[index-1], group[index]
			deltaTime := current.Timestamp.Sub(previous.Timestamp)
			if deltaTime <= 0 || deltaTime > interval*2 || current.Value < previous.Value {
				continue
			}
			bucket := current.Timestamp.UTC().UnixNano() / interval.Nanoseconds()
			summed[bucket] += (current.Value - previous.Value) / deltaTime.Seconds()
		}
	}
	buckets := make([]int64, 0, len(summed))
	for bucket := range summed {
		buckets = append(buckets, bucket)
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i] < buckets[j] })
	rates := make([]float64, 0, len(buckets))
	for _, bucket := range buckets {
		rates = append(rates, summed[bucket])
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
