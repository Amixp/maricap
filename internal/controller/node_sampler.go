package controller

import (
	"context"
	"fmt"
	"strings"

	"github.com/amixp/maricap/internal/collector/host"
	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	"github.com/amixp/maricap/internal/metrics"
	"github.com/amixp/maricap/internal/model"
)

type MySQLSource interface {
	Collect(context.Context) (mysqlcollector.Snapshot, error)
}

type HostSource interface {
	Collect(context.Context) (host.Snapshot, error)
}

type NodeSampler struct {
	cluster string
	nodeID  string
	role    string
	mysql   MySQLSource
	host    HostSource
}

func NewNodeSampler(cluster, nodeID, role string, mysql MySQLSource, host HostSource) *NodeSampler {
	return &NodeSampler{cluster: cluster, nodeID: nodeID, role: role, mysql: mysql, host: host}
}

func (s *NodeSampler) NodeID() string    { return s.nodeID }
func (s *NodeSampler) ClusterID() string { return s.cluster }

func (s *NodeSampler) Sample(ctx context.Context) ([]model.MetricSample, error) {
	type mysqlResult struct {
		snapshot mysqlcollector.Snapshot
		err      error
	}
	type hostResult struct {
		snapshot host.Snapshot
		err      error
	}
	mysqlDone := make(chan mysqlResult, 1)
	hostDone := make(chan hostResult, 1)
	go func() {
		snapshot, err := s.mysql.Collect(ctx)
		mysqlDone <- mysqlResult{snapshot: snapshot, err: err}
	}()
	go func() {
		snapshot, err := s.host.Collect(ctx)
		hostDone <- hostResult{snapshot: snapshot, err: err}
	}()
	mysqlOutput := <-mysqlDone
	hostOutput := <-hostDone
	var samples []model.MetricSample
	var failures []string
	if mysqlOutput.err != nil {
		failures = append(failures, "mysql: "+mysqlOutput.err.Error())
	} else {
		samples = append(samples, metrics.FromMySQL(s.cluster, s.role, mysqlOutput.snapshot)...)
		view := mysqlOutput.snapshot.Topology
		if (view.ClusterStatus != "" || view.LocalState != "") &&
			(view.ClusterStatus != "Primary" || view.LocalState != "Synced") {
			failures = append(failures, fmt.Sprintf("mysql: Galera node is not Primary/Synced (status=%s state=%s)", view.ClusterStatus, view.LocalState))
		}
	}
	if hostOutput.err != nil {
		failures = append(failures, "host: "+hostOutput.err.Error())
	} else {
		samples = append(samples, metrics.FromHost(s.cluster, s.role, hostOutput.snapshot)...)
	}
	if len(failures) > 0 {
		return samples, fmt.Errorf("%s", strings.Join(failures, "; "))
	}
	return samples, nil
}
