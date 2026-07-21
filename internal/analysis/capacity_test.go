package analysis_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/analysis"
)

func TestConnectionCapacityUsesWorstWeightedNMinusOne(t *testing.T) {
	result, err := analysis.ConnectionCapacity(analysis.ConnectionInput{
		PoolPeak: 150,
		Headroom: 0.30,
		Nodes: []analysis.ConnectionNode{
			{ID: "db1", Weight: 100, ObservedPeak: 60, MemorySafeCap: 500},
			{ID: "db2", Weight: 100, ObservedPeak: 60, MemorySafeCap: 500},
			{ID: "db3", Weight: 100, ObservedPeak: 60, MemorySafeCap: 500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, node := range result.Nodes {
		if node.ProjectedNMinusOne != 75 || node.RequiredLimit != 113 || node.RecommendedLimit != 113 {
			t.Fatalf("node result = %+v", node)
		}
	}
}

func TestConnectionCapacityReportsMemoryShortageInsteadOfUnsafeLimit(t *testing.T) {
	result, err := analysis.ConnectionCapacity(analysis.ConnectionInput{
		PoolPeak: 100, Headroom: 0.30,
		Nodes: []analysis.ConnectionNode{
			{ID: "db1", Weight: 1, ObservedPeak: 60, MemorySafeCap: 80},
			{ID: "db2", Weight: 1, ObservedPeak: 60, MemorySafeCap: 80},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !result.Nodes[0].NeedsMoreMemory || result.Nodes[0].RecommendedLimit != 80 || result.Nodes[0].RequiredLimit <= 80 {
		t.Fatalf("node result = %+v", result.Nodes[0])
	}
}

func TestConnectionCapacityDoesNotRouteWriteOnlyFailureToReadOnlyNode(t *testing.T) {
	result, err := analysis.ConnectionCapacity(analysis.ConnectionInput{
		PoolPeak: 150, Headroom: 0.30,
		Nodes: []analysis.ConnectionNode{
			{ID: "read1", Role: "read", Weight: 1, ObservedPeak: 10, MemorySafeCap: 500},
			{ID: "write1", Role: "write", Weight: 1, ObservedPeak: 10, MemorySafeCap: 500},
			{ID: "write2", Role: "write", Weight: 1, ObservedPeak: 10, MemorySafeCap: 500},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if result.Nodes[0].ProjectedNMinusOne != 0 {
		t.Fatalf("read-only node inherited write-only traffic: %+v", result.Nodes[0])
	}
}

func TestMemorySafeConnectionCap(t *testing.T) {
	const gib = uint64(1024 * 1024 * 1024)
	got := analysis.MemorySafeConnectionCap(analysis.MemoryBudget{
		RAMLimit: 16 * gib, Headroom: 0.30, OtherRSSP99: 2 * gib,
		BaseMariaDBRSS: 6 * gib, PerConnection: 32 * 1024 * 1024,
	})
	if got != 102 {
		t.Fatalf("safe cap = %d, want 102", got)
	}
}

func TestGCacheSizeUsesP95ISTWindowAndHeadroom(t *testing.T) {
	got := analysis.GCacheSize([]float64{100, 100, 100, 200, 1000}, 2*time.Hour, 0.30)
	if got != 8_388_608 {
		t.Fatalf("gcache size = %d, want 8388608 bytes rounded to MiB", got)
	}
}

func TestRequiredResourceAppliesHeadroom(t *testing.T) {
	if got := analysis.RequiredResource(7.1, 0.30); got != 11 {
		t.Fatalf("required resource = %d, want 11", got)
	}
}
