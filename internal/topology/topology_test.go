package topology_test

import (
	"testing"

	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/topology"
)

func TestMergeKeepsExplicitNodeAndAddsIncompleteDiscoveredNode(t *testing.T) {
	cluster := config.ClusterConfig{
		ID: "prod",
		Nodes: []config.NodeConfig{{
			ID: "db1", Role: "write", Weight: 100,
			SQL: config.SQLConfig{Address: "10.0.0.1:3306", User: "observer"},
			SSH: config.SSHConfig{Address: "10.0.0.1:22", User: "maricap"},
		}},
	}
	discovered := []topology.DiscoveredNode{
		{ID: "db1", SQLAddress: "advertised-db1:3306", UUID: "uuid-1"},
		{ID: "db2", SQLAddress: "10.0.0.2:3306", UUID: "uuid-2"},
	}

	got := topology.Merge(cluster, discovered)
	if len(got.Nodes) != 2 {
		t.Fatalf("nodes = %d, want 2", len(got.Nodes))
	}
	if got.Nodes[0].SQL.Address != "10.0.0.1:3306" {
		t.Fatalf("explicit SQL address was replaced: %s", got.Nodes[0].SQL.Address)
	}
	if got.Nodes[0].UUID != "uuid-1" || !got.Nodes[0].Complete {
		t.Fatalf("explicit node was not enriched: %+v", got.Nodes[0])
	}
	if got.Nodes[1].ID != "db2" || got.Nodes[1].Complete {
		t.Fatalf("discovered candidate = %+v, want incomplete db2", got.Nodes[1])
	}
}

func TestParseIncomingAddressesNormalizesIPv4AndIPv6(t *testing.T) {
	got, err := topology.ParseIncomingAddresses("10.0.0.1:3306,[2001:db8::2]:3306")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"10.0.0.1:3306", "[2001:db8::2]:3306"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("addresses = %v, want %v", got, want)
		}
	}
}

func TestClusterHealthRequiresConsistentPrimarySyncedView(t *testing.T) {
	views := []topology.NodeView{
		{ID: "db1", ClusterUUID: "cluster-a", ClusterSize: 2, ClusterStatus: "Primary", LocalState: "Synced"},
		{ID: "db2", ClusterUUID: "cluster-a", ClusterSize: 2, ClusterStatus: "Primary", LocalState: "Synced"},
	}
	if health := topology.Health(views); !health.Healthy {
		t.Fatalf("healthy views rejected: %+v", health)
	}
	views[1].LocalState = "Donor/Desynced"
	if health := topology.Health(views); health.Healthy || len(health.Reasons) == 0 {
		t.Fatalf("unhealthy views accepted: %+v", health)
	}
}

func TestCandidatesAddsIncomingMembersNotPresentInInventory(t *testing.T) {
	configured := []config.NodeConfig{{ID: "db1", SQL: config.SQLConfig{Address: "10.0.0.1:3306"}}}
	got := topology.Candidates(configured, []string{"10.0.0.1:3306", "10.0.0.2:3306"}, "cluster-a")
	if len(got) != 2 || got[0].ID != "db1" || got[1].ID != "10.0.0.2:3306" || got[1].SQLAddress != "10.0.0.2:3306" {
		t.Fatalf("candidates=%+v", got)
	}
}
