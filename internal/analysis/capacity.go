package analysis

import (
	"fmt"
	"math"
	"time"
)

type ConnectionNode struct {
	ID            string
	Weight        int
	ObservedPeak  float64
	MemorySafeCap int
}

type ConnectionInput struct {
	PoolPeak float64
	Headroom float64
	Nodes    []ConnectionNode
}

type ConnectionNodeResult struct {
	ID                 string  `json:"id"`
	ObservedPeak       float64 `json:"observed_peak"`
	ProjectedNMinusOne float64 `json:"projected_n_minus_one"`
	RequiredLimit      int     `json:"required_limit"`
	RecommendedLimit   int     `json:"recommended_limit"`
	MemorySafeCap      int     `json:"memory_safe_cap"`
	NeedsMoreMemory    bool    `json:"needs_more_memory"`
}

type ConnectionResult struct {
	Nodes []ConnectionNodeResult `json:"nodes"`
}

func ConnectionCapacity(input ConnectionInput) (ConnectionResult, error) {
	if len(input.Nodes) < 2 {
		return ConnectionResult{}, fmt.Errorf("N-1 connection capacity requires at least two nodes")
	}
	if input.Headroom < 0 || input.Headroom >= 1 {
		return ConnectionResult{}, fmt.Errorf("headroom must be between 0 and 1")
	}
	for _, node := range input.Nodes {
		if node.ID == "" || node.Weight <= 0 {
			return ConnectionResult{}, fmt.Errorf("node id and positive weight are required")
		}
	}
	result := ConnectionResult{Nodes: make([]ConnectionNodeResult, 0, len(input.Nodes))}
	for survivorIndex, survivor := range input.Nodes {
		worst := 0.0
		for failedIndex := range input.Nodes {
			if failedIndex == survivorIndex {
				continue
			}
			remainingWeight := 0
			for index, node := range input.Nodes {
				if index != failedIndex {
					remainingWeight += node.Weight
				}
			}
			projected := input.PoolPeak * float64(survivor.Weight) / float64(remainingWeight)
			if projected > worst {
				worst = projected
			}
		}
		demand := math.Max(survivor.ObservedPeak, worst)
		base := int(math.Ceil(demand / (1 - input.Headroom)))
		reserve := int(math.Ceil(float64(base) * 0.02))
		if reserve < 5 {
			reserve = 5
		}
		required := base + reserve
		recommended := required
		needsMemory := survivor.MemorySafeCap > 0 && required > survivor.MemorySafeCap
		if needsMemory {
			recommended = survivor.MemorySafeCap
		}
		result.Nodes = append(result.Nodes, ConnectionNodeResult{
			ID: survivor.ID, ObservedPeak: survivor.ObservedPeak, ProjectedNMinusOne: worst,
			RequiredLimit: required, RecommendedLimit: recommended,
			MemorySafeCap: survivor.MemorySafeCap, NeedsMoreMemory: needsMemory,
		})
	}
	return result, nil
}

type MemoryBudget struct {
	RAMLimit       uint64
	Headroom       float64
	OtherRSSP99    uint64
	BaseMariaDBRSS uint64
	PerConnection  uint64
}

func MemorySafeConnectionCap(budget MemoryBudget) int {
	if budget.RAMLimit == 0 || budget.PerConnection == 0 || budget.Headroom < 0 || budget.Headroom >= 1 {
		return 0
	}
	usable := float64(budget.RAMLimit) * (1 - budget.Headroom)
	fixed := float64(budget.OtherRSSP99 + budget.BaseMariaDBRSS)
	if usable <= fixed {
		return 0
	}
	return int(math.Floor((usable - fixed) / float64(budget.PerConnection)))
}

func GCacheSize(writeSetBytesPerSecond []float64, istWindow time.Duration, headroom float64) uint64 {
	if len(writeSetBytesPerSecond) == 0 || istWindow <= 0 || headroom < 0 || headroom >= 1 {
		return 0
	}
	bytes := Quantile(writeSetBytesPerSecond, 0.95) * istWindow.Seconds() * (1 + headroom)
	const mebibyte = float64(1024 * 1024)
	return uint64(math.Ceil(bytes/mebibyte) * mebibyte)
}

func RequiredResource(projectedP99, headroom float64) int {
	if projectedP99 <= 0 || headroom < 0 || headroom >= 1 {
		return 0
	}
	return int(math.Ceil(projectedP99 / (1 - headroom)))
}
