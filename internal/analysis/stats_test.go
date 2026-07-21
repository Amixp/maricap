package analysis_test

import (
	"math"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
	"github.com/amixp/maricap/internal/model"
)

func TestCounterRatesSkipResetsAndLongGaps(t *testing.T) {
	start := time.Unix(0, 0)
	samples := []model.MetricSample{
		{Timestamp: start, Value: 100},
		{Timestamp: start.Add(10 * time.Second), Value: 200},
		{Timestamp: start.Add(20 * time.Second), Value: 5},
		{Timestamp: start.Add(30 * time.Second), Value: 25},
		{Timestamp: start.Add(2 * time.Minute), Value: 1000},
	}
	got := analysis.CounterRates(samples, 15*time.Second)
	want := []float64{10, 2}
	if len(got) != len(want) {
		t.Fatalf("rates = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("rates = %v, want %v", got, want)
		}
	}
}

func TestQuantileAndCompleteness(t *testing.T) {
	values := []float64{1, 2, 3, 4, 100}
	if got := analysis.Quantile(values, 0.95); math.Abs(got-80.8) > 0.001 {
		t.Fatalf("p95 = %f, want 80.8", got)
	}
	from := time.Unix(0, 0)
	samples := []model.MetricSample{{Timestamp: from}, {Timestamp: from.Add(15 * time.Second)}, {Timestamp: from.Add(30 * time.Second)}}
	if got := analysis.Completeness(samples, from, from.Add(45*time.Second), 15*time.Second); got != 0.75 {
		t.Fatalf("completeness = %f, want 0.75", got)
	}
}

func TestConfidenceRequiresDurationAndCompleteness(t *testing.T) {
	if got := analysis.Confidence(12*time.Hour, 1); got != model.ConfidenceLow {
		t.Fatalf("12h confidence = %s", got)
	}
	if got := analysis.Confidence(48*time.Hour, 0.95); got != model.ConfidenceMedium {
		t.Fatalf("48h confidence = %s", got)
	}
	if got := analysis.Confidence(7*24*time.Hour, 0.95); got != model.ConfidenceHigh {
		t.Fatalf("7d confidence = %s", got)
	}
	if got := analysis.Confidence(7*24*time.Hour, 0.60); got != model.ConfidenceLow {
		t.Fatalf("incomplete confidence = %s", got)
	}
}

func TestWorstNodeCompletenessDoesNotHideFailedNode(t *testing.T) {
	from := time.Unix(0, 0)
	samples := []model.MetricSample{
		{Timestamp: from, Node: "db1"},
		{Timestamp: from.Add(15 * time.Second), Node: "db1"},
		{Timestamp: from, Node: "db2"},
	}
	got := analysis.WorstNodeCompleteness(samples, []string{"db1", "db2"}, from, from.Add(15*time.Second), 15*time.Second)
	if got != 0.5 {
		t.Fatalf("worst completeness=%f, want 0.5", got)
	}
}
