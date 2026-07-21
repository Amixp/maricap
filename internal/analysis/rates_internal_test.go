package analysis

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/model"
)

func TestRatesForNodeSeriesCalculatesP99AfterSummingDirections(t *testing.T) {
	from := time.Unix(0, 0).UTC()
	receive := []model.MetricSample{
		{Timestamp: from, Node: "db1", Value: 0},
		{Timestamp: from.Add(15 * time.Second), Node: "db1", Value: 1500},
		{Timestamp: from.Add(30 * time.Second), Node: "db1", Value: 1500},
	}
	transmit := []model.MetricSample{
		{Timestamp: from, Node: "db1", Value: 0},
		{Timestamp: from.Add(15 * time.Second), Node: "db1", Value: 0},
		{Timestamp: from.Add(30 * time.Second), Node: "db1", Value: 1500},
	}
	rates := ratesForNodeSeries([][]model.MetricSample{receive, transmit}, "db1", 15*time.Second)
	if len(rates) != 2 || Quantile(rates, 0.99) != 100 {
		t.Fatalf("summed rates=%v", rates)
	}
}
