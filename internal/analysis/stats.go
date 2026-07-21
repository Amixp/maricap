package analysis

import (
	"math"
	"sort"
	"time"

	"github.com/amixp/maricap/internal/model"
)

func CounterRates(samples []model.MetricSample, expectedInterval time.Duration) []float64 {
	if len(samples) < 2 {
		return nil
	}
	ordered := append([]model.MetricSample(nil), samples...)
	sort.Slice(ordered, func(i, j int) bool { return ordered[i].Timestamp.Before(ordered[j].Timestamp) })
	maxGap := expectedInterval * 2
	var rates []float64
	for index := 1; index < len(ordered); index++ {
		previous, current := ordered[index-1], ordered[index]
		deltaTime := current.Timestamp.Sub(previous.Timestamp)
		if deltaTime <= 0 || expectedInterval > 0 && deltaTime > maxGap || current.Value < previous.Value {
			continue
		}
		rates = append(rates, (current.Value-previous.Value)/deltaTime.Seconds())
	}
	return rates
}

func Quantile(values []float64, quantile float64) float64 {
	if len(values) == 0 {
		return 0
	}
	ordered := append([]float64(nil), values...)
	sort.Float64s(ordered)
	if quantile <= 0 {
		return ordered[0]
	}
	if quantile >= 1 {
		return ordered[len(ordered)-1]
	}
	position := quantile * float64(len(ordered)-1)
	lower := int(math.Floor(position))
	upper := int(math.Ceil(position))
	if lower == upper {
		return ordered[lower]
	}
	fraction := position - float64(lower)
	return ordered[lower] + (ordered[upper]-ordered[lower])*fraction
}

func Completeness(samples []model.MetricSample, from, to time.Time, interval time.Duration) float64 {
	if interval <= 0 || !to.After(from) {
		return 0
	}
	expected := int(to.Sub(from)/interval) + 1
	if expected <= 0 {
		return 0
	}
	seen := make(map[int64]struct{})
	for _, sample := range samples {
		if sample.Timestamp.Before(from) || sample.Timestamp.After(to) {
			continue
		}
		bucket := sample.Timestamp.Sub(from) / interval
		seen[int64(bucket)] = struct{}{}
	}
	result := float64(len(seen)) / float64(expected)
	if result > 1 {
		return 1
	}
	return result
}

func WorstNodeCompleteness(samples []model.MetricSample, nodes []string, from, to time.Time, interval time.Duration) float64 {
	if len(nodes) == 0 {
		return Completeness(samples, from, to, interval)
	}
	byNode := make(map[string][]model.MetricSample, len(nodes))
	for _, sample := range samples {
		byNode[sample.Node] = append(byNode[sample.Node], sample)
	}
	worst := 1.0
	for _, node := range nodes {
		value := Completeness(byNode[node], from, to, interval)
		if value < worst {
			worst = value
		}
	}
	return worst
}

func Confidence(duration time.Duration, completeness float64) model.Confidence {
	if duration < 24*time.Hour || completeness < 0.80 {
		return model.ConfidenceLow
	}
	if duration < 72*time.Hour || completeness < 0.90 {
		return model.ConfidenceMedium
	}
	return model.ConfidenceHigh
}
