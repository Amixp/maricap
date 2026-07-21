package controller_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/collector/host"
	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	"github.com/amixp/maricap/internal/controller"
	"github.com/amixp/maricap/internal/topology"
)

type mysqlSource struct {
	snapshot mysqlcollector.Snapshot
	err      error
}

func (s mysqlSource) Collect(context.Context) (mysqlcollector.Snapshot, error) {
	return s.snapshot, s.err
}

type hostSource struct {
	snapshot host.Snapshot
	err      error
}

func (s hostSource) Collect(context.Context) (host.Snapshot, error) { return s.snapshot, s.err }

func TestNodeSamplerReturnsHealthySourceWhenOtherSourceFails(t *testing.T) {
	now := time.Unix(10, 0)
	sampler := controller.NewNodeSampler("prod", "db1", "write",
		mysqlSource{err: errors.New("SQL offline")},
		hostSource{snapshot: host.Snapshot{CapturedAt: now, NodeID: "db1", Memory: host.Memory{Total: 1000, Available: 500}}},
	)

	got, err := sampler.Sample(context.Background())
	if err == nil || !strings.Contains(err.Error(), "mysql") {
		t.Fatalf("Sample() error = %v, want partial mysql error", err)
	}
	if len(got) == 0 {
		t.Fatal("healthy host source was discarded")
	}
}

func TestNodeSamplerCombinesMySQLAndHostMetrics(t *testing.T) {
	now := time.Unix(10, 0)
	sampler := controller.NewNodeSampler("prod", "db1", "both",
		mysqlSource{snapshot: mysqlcollector.Snapshot{CapturedAt: now, NodeID: "db1", NumericStatus: map[string]float64{"Threads_connected": 10}}},
		hostSource{snapshot: host.Snapshot{CapturedAt: now, NodeID: "db1", Memory: host.Memory{Total: 1000, Available: 500}}},
	)
	got, err := sampler.Sample(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 {
		t.Fatalf("combined metrics = %+v", got)
	}
}

func TestNodeSamplerMarksReachableButNonPrimaryGaleraAsUnhealthy(t *testing.T) {
	now := time.Unix(10, 0)
	sampler := controller.NewNodeSampler("prod", "db1", "both",
		mysqlSource{snapshot: mysqlcollector.Snapshot{
			CapturedAt: now, NodeID: "db1", NumericStatus: map[string]float64{"Threads_connected": 10},
			Topology: topology.NodeView{ClusterStatus: "non-Primary", LocalState: "Donor/Desynced"},
		}},
		hostSource{snapshot: host.Snapshot{CapturedAt: now, NodeID: "db1", Memory: host.Memory{Total: 1000, Available: 500}}},
	)
	got, err := sampler.Sample(context.Background())
	if err == nil || !strings.Contains(err.Error(), "not Primary/Synced") {
		t.Fatalf("Sample() error=%v", err)
	}
	if len(got) == 0 {
		t.Fatal("diagnostic metrics from unhealthy Galera node were discarded")
	}
}
