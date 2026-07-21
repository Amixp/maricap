package analysis

import (
	"fmt"
	"math"
	"sort"
	"time"

	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/model"
)

type Dataset struct {
	Cluster   config.ClusterConfig
	From      time.Time
	To        time.Time
	Interval  time.Duration
	Headroom  float64
	ISTWindow time.Duration
	Backend   string
	Series    map[string][]model.MetricSample
	Digests   []model.DigestAggregate
}

func Analyze(dataset Dataset) (model.Report, error) {
	if dataset.Cluster.ID == "" || !dataset.To.After(dataset.From) || dataset.Interval <= 0 {
		return model.Report{}, fmt.Errorf("cluster, evidence window and interval are required")
	}
	if dataset.Headroom <= 0 || dataset.Headroom >= 1 {
		return model.Report{}, fmt.Errorf("headroom must be between 0 and 1")
	}
	if dataset.ISTWindow <= 0 {
		dataset.ISTWindow = 2 * time.Hour
	}
	connectionSeries := dataset.Series["maricap_mysql_threads_connected"]
	nodeIDs := make([]string, 0, len(dataset.Cluster.Nodes))
	for _, node := range dataset.Cluster.Nodes {
		nodeIDs = append(nodeIDs, node.ID)
	}
	completeness := WorstNodeCompleteness(connectionSeries, nodeIDs, dataset.From, dataset.To, dataset.Interval)
	evidence := model.EvidenceWindow{From: dataset.From, To: dataset.To, Completeness: completeness}
	report := model.Report{
		SchemaVersion: 1, GeneratedAt: dataset.To.UTC(), Cluster: dataset.Cluster.ID,
		SourceBackend: dataset.Backend, Evidence: evidence, QueryDigests: dataset.Digests,
	}
	connectionFindings, err := analyzeConnections(dataset, evidence)
	if err != nil {
		return model.Report{}, err
	}
	report.Findings = append(report.Findings, connectionFindings...)
	if finding, ok := analyzeGCache(dataset, evidence); ok {
		report.Findings = append(report.Findings, finding)
	}
	report.Findings = append(report.Findings, analyzeBufferPool(dataset, evidence)...)
	report.Findings = append(report.Findings, analyzeTempTables(dataset, evidence)...)
	report.Findings = append(report.Findings, analyzeGaleraFlowControl(dataset, evidence)...)
	report.Findings = append(report.Findings, analyzeCachesAndIO(dataset, evidence)...)
	report.Findings = append(report.Findings, analyzeResources(dataset, evidence)...)
	sort.SliceStable(report.Findings, func(i, j int) bool {
		if report.Findings[i].RuleID == report.Findings[j].RuleID {
			return report.Findings[i].Scope.Node < report.Findings[j].Scope.Node
		}
		return report.Findings[i].RuleID < report.Findings[j].RuleID
	})
	return report, nil
}

func analyzeConnections(dataset Dataset, _ model.EvidenceWindow) ([]model.Finding, error) {
	samples := dataset.Series["maricap_mysql_threads_connected"]
	if len(samples) == 0 || len(dataset.Cluster.Nodes) < 2 {
		return nil, nil
	}
	poolPeak := alignedSumPeak(samples, dataset.From, dataset.Interval)
	nodes := make([]ConnectionNode, 0, len(dataset.Cluster.Nodes))
	for _, node := range dataset.Cluster.Nodes {
		nodes = append(nodes, ConnectionNode{
			ID: node.ID, Role: node.Role, Weight: node.Weight, ObservedPeak: peakForNode(samples, node.ID),
			MemorySafeCap: memorySafeCapFor(dataset, node.ID),
		})
	}
	capacity, err := ConnectionCapacity(ConnectionInput{
		PoolPeak: poolPeak, PoolPeakByRole: connectionPoolPeaksByRole(dataset, samples),
		Headroom: dataset.Headroom, Nodes: nodes,
	})
	if err != nil {
		return nil, err
	}
	current := dataset.Series["maricap_mysql_variable_max_connections"]
	findings := make([]model.Finding, 0, len(capacity.Nodes)*2)
	for _, result := range capacity.Nodes {
		ruleEvidence := evidenceForNode(dataset, result.ID,
			"maricap_mysql_threads_connected",
			"maricap_host_memory_total_bytes",
			"maricap_host_memory_available_bytes",
			"maricap_host_cgroup_memory_limit_bytes",
			"maricap_host_mariadb_rss_bytes",
			"maricap_mysql_variable_thread_stack_bytes",
			"maricap_mysql_variable_net_buffer_length_bytes",
			"maricap_mysql_variable_sort_buffer_size_bytes",
			"maricap_mysql_variable_join_buffer_size_bytes",
			"maricap_mysql_variable_read_buffer_size_bytes",
			"maricap_mysql_variable_read_rnd_buffer_size_bytes",
			"maricap_mysql_variable_tmp_table_size_bytes",
			"maricap_mysql_variable_max_heap_table_size_bytes",
		)
		currentLimit := latestForNode(current, result.ID)
		severity := model.SeverityInfo
		reason := "Текущий лимит покрывает расчётный N-1 спрос"
		if currentLimit < float64(result.RequiredLimit) {
			severity = model.SeverityWarning
			reason = "Текущий лимит ниже расчётного N-1 спроса с запасом 30%"
		}
		if result.NeedsMoreMemory {
			severity = model.SeverityCritical
			reason = "Требуемый лимит соединений превышает безопасную ёмкость памяти; нужен pool или дополнительная RAM"
		}
		finding := model.Finding{
			RuleID: "connections.max", Severity: severity,
			Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
			Scope:       model.Scope{Cluster: dataset.Cluster.ID, Node: result.ID},
			Observed:    model.Value{Value: result.ObservedPeak, Unit: "connections"},
			Recommended: model.Value{Value: float64(result.RecommendedLimit), Unit: "connections"},
			Formula:     fmt.Sprintf("ceil(max(%.2f, %.2f) / %.2f) + max(5, 2%%)", result.ObservedPeak, result.ProjectedNMinusOne, 1-dataset.Headroom),
			Reason:      reason, ChangeClass: model.ChangeDynamic, Evidence: ruleEvidence,
		}
		if result.MemorySafeCap == 0 {
			finding.ChangeClass = model.ChangeManual
			finding.SuppressedBy = []string{"missing_memory_budget"}
			finding.Reason += "; auto-apply отключён без полной модели RAM/RSS/session buffers"
		} else if result.NeedsMoreMemory {
			finding.SuppressedBy = []string{"memory_safe_cap"}
		}
		findings = append(findings, finding)
	}
	return findings, nil
}

func connectionPoolPeaksByRole(dataset Dataset, samples []model.MetricSample) map[string]float64 {
	rolesByNode := make(map[string]string, len(dataset.Cluster.Nodes))
	for _, node := range dataset.Cluster.Nodes {
		rolesByNode[node.ID] = node.Role
	}
	result := make(map[string]float64, 2)
	for _, role := range []string{"read", "write"} {
		eligible := make([]model.MetricSample, 0, len(samples))
		for _, sample := range samples {
			if roleCompatible(rolesByNode[sample.Node], role) {
				eligible = append(eligible, sample)
			}
		}
		result[role] = alignedSumPeak(eligible, dataset.From, dataset.Interval)
	}
	return result
}

func analyzeGCache(dataset Dataset, _ model.EvidenceWindow) (model.Finding, bool) {
	var rates []float64
	for _, node := range dataset.Cluster.Nodes {
		rates = append(rates, CounterRates(samplesForNode(dataset.Series["maricap_wsrep_received_bytes_total"], node.ID), dataset.Interval)...)
	}
	if len(rates) == 0 {
		return model.Finding{}, false
	}
	p95 := Quantile(rates, 0.95)
	size := GCacheSize(rates, dataset.ISTWindow, dataset.Headroom)
	ruleEvidence := evidenceForCluster(dataset, "maricap_wsrep_received_bytes_total")
	return model.Finding{
		RuleID: "galera.gcache_size", Severity: model.SeverityInfo,
		Confidence:  Confidence(dataset.To.Sub(dataset.From), ruleEvidence.Completeness),
		Scope:       model.Scope{Cluster: dataset.Cluster.ID},
		Observed:    model.Value{Value: p95, Unit: "bytes_per_second"},
		Recommended: model.Value{Value: float64(size), Unit: "bytes"},
		Formula:     fmt.Sprintf("p95(write_set_bytes_per_second) * %s * %.2f", dataset.ISTWindow, 1+dataset.Headroom),
		Reason:      "Размер покрывает согласованное IST-окно и снижает вероятность SST",
		ChangeClass: model.ChangeRestartNeeded, RequiresRestart: true, Evidence: ruleEvidence,
	}, true
}

func evidenceForNode(dataset Dataset, node string, metricNames ...string) model.EvidenceWindow {
	completeness := 1.0
	if len(metricNames) == 0 {
		completeness = 0
	}
	for _, name := range metricNames {
		value := Completeness(samplesForNode(dataset.Series[name], node), dataset.From, dataset.To, dataset.Interval)
		if value < completeness {
			completeness = value
		}
	}
	return model.EvidenceWindow{From: dataset.From, To: dataset.To, Completeness: completeness}
}

func evidenceForCluster(dataset Dataset, metricNames ...string) model.EvidenceWindow {
	completeness := 1.0
	if len(dataset.Cluster.Nodes) == 0 || len(metricNames) == 0 {
		completeness = 0
	}
	for _, node := range dataset.Cluster.Nodes {
		value := evidenceForNode(dataset, node.ID, metricNames...).Completeness
		if value < completeness {
			completeness = value
		}
	}
	return model.EvidenceWindow{From: dataset.From, To: dataset.To, Completeness: completeness}
}

func alignedSumPeak(samples []model.MetricSample, from time.Time, interval time.Duration) float64 {
	buckets := make(map[int64]float64)
	for _, sample := range samples {
		bucket := int64(sample.Timestamp.Sub(from) / interval)
		buckets[bucket] += sample.Value
	}
	peak := 0.0
	for _, value := range buckets {
		if value > peak {
			peak = value
		}
	}
	return peak
}

func peakForNode(samples []model.MetricSample, node string) float64 {
	peak := 0.0
	for _, sample := range samples {
		if sample.Node == node && sample.Value > peak {
			peak = sample.Value
		}
	}
	return peak
}

func latestForNode(samples []model.MetricSample, node string) float64 {
	var latest time.Time
	value := 0.0
	for _, sample := range samples {
		if sample.Node == node && (latest.IsZero() || sample.Timestamp.After(latest)) {
			latest, value = sample.Timestamp, sample.Value
		}
	}
	return value
}

func valuesForNode(samples []model.MetricSample, node string) []float64 {
	var result []float64
	for _, sample := range samples {
		if sample.Node == node {
			result = append(result, sample.Value)
		}
	}
	return result
}

func memorySafeCapFor(dataset Dataset, node string) int {
	ram := latestForNode(dataset.Series["maricap_host_memory_total_bytes"], node)
	if len(samplesForNode(dataset.Series["maricap_host_cgroup_memory_limit_bytes"], node)) == 0 {
		return 0
	}
	cgroup := latestForNode(dataset.Series["maricap_host_cgroup_memory_limit_bytes"], node)
	if cgroup > 0 && (ram == 0 || cgroup < ram) {
		ram = cgroup
	}
	if ram == 0 {
		return 0
	}
	rssValues := valuesForNode(dataset.Series["maricap_host_mariadb_rss_bytes"], node)
	if len(rssValues) == 0 {
		return 0
	}
	baseRSS := Quantile(rssValues, 0.10)
	usedValues := valuesForNode(dataset.Series["maricap_host_memory_available_bytes"], node)
	if len(usedValues) == 0 {
		return 0
	}
	var other []float64
	for index, available := range usedValues {
		rss := baseRSS
		if index < len(rssValues) {
			rss = rssValues[index]
		}
		value := ram - available - rss
		if value > 0 {
			other = append(other, value)
		}
	}
	perConnectionNames := []string{
		"maricap_mysql_variable_thread_stack_bytes", "maricap_mysql_variable_net_buffer_length_bytes",
		"maricap_mysql_variable_sort_buffer_size_bytes", "maricap_mysql_variable_join_buffer_size_bytes",
		"maricap_mysql_variable_read_buffer_size_bytes", "maricap_mysql_variable_read_rnd_buffer_size_bytes",
	}
	perConnection := 0.0
	for _, name := range perConnectionNames {
		value := latestForNode(dataset.Series[name], node)
		if value <= 0 {
			return 0
		}
		perConnection += value
	}
	tmpTable := latestForNode(dataset.Series["maricap_mysql_variable_tmp_table_size_bytes"], node)
	maxHeap := latestForNode(dataset.Series["maricap_mysql_variable_max_heap_table_size_bytes"], node)
	if tmpTable <= 0 || maxHeap <= 0 {
		return 0
	}
	tmp := math.Min(tmpTable, maxHeap)
	perConnection += tmp
	if perConnection <= 0 {
		return 0
	}
	return MemorySafeConnectionCap(MemoryBudget{
		RAMLimit: uint64(ram), Headroom: dataset.Headroom, OtherRSSP99: uint64(Quantile(other, 0.99)),
		BaseMariaDBRSS: uint64(baseRSS), PerConnection: uint64(perConnection),
	})
}
