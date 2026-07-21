package topology

import (
	"fmt"
	"net"
	"sort"
	"strings"

	"github.com/amixp/maricap/internal/config"
)

type DiscoveredNode struct {
	ID         string `json:"id" yaml:"id"`
	SQLAddress string `json:"sql_address" yaml:"sql_address"`
	UUID       string `json:"uuid" yaml:"uuid"`
}

// Candidates maps Galera's wsrep_incoming_addresses to configured node IDs and
// leaves unknown members as incomplete address-based candidates for the
// operator to enrich with SSH credentials and roles.
func Candidates(configured []config.NodeConfig, incoming []string, clusterUUID string) []DiscoveredNode {
	idsByAddress := make(map[string]string, len(configured))
	for _, node := range configured {
		if node.SQL.Address != "" {
			idsByAddress[node.SQL.Address] = node.ID
		}
	}
	seen := make(map[string]struct{}, len(incoming))
	result := make([]DiscoveredNode, 0, len(incoming))
	for _, address := range incoming {
		if _, duplicate := seen[address]; duplicate {
			continue
		}
		seen[address] = struct{}{}
		id := idsByAddress[address]
		if id == "" {
			id = address
		}
		result = append(result, DiscoveredNode{ID: id, SQLAddress: address, UUID: clusterUUID})
	}
	return result
}

type Node struct {
	config.NodeConfig
	UUID       string `json:"uuid" yaml:"uuid"`
	Discovered bool   `json:"discovered" yaml:"discovered"`
	Complete   bool   `json:"complete" yaml:"complete"`
}

type Cluster struct {
	ID    string `json:"id" yaml:"id"`
	Nodes []Node `json:"nodes" yaml:"nodes"`
}

func Merge(cluster config.ClusterConfig, discovered []DiscoveredNode) Cluster {
	discoveredByID := make(map[string]DiscoveredNode, len(discovered))
	for _, candidate := range discovered {
		discoveredByID[candidate.ID] = candidate
	}
	result := Cluster{ID: cluster.ID}
	seen := make(map[string]struct{}, len(cluster.Nodes))
	for _, explicit := range cluster.Nodes {
		node := Node{NodeConfig: explicit, Complete: complete(explicit)}
		if found, ok := discoveredByID[explicit.ID]; ok {
			node.UUID = found.UUID
			node.Discovered = true
		}
		result.Nodes = append(result.Nodes, node)
		seen[explicit.ID] = struct{}{}
	}
	var candidates []DiscoveredNode
	for _, candidate := range discovered {
		if _, ok := seen[candidate.ID]; !ok {
			candidates = append(candidates, candidate)
		}
	}
	sort.Slice(candidates, func(i, j int) bool { return candidates[i].ID < candidates[j].ID })
	for _, candidate := range candidates {
		result.Nodes = append(result.Nodes, Node{
			NodeConfig: config.NodeConfig{
				ID:  candidate.ID,
				SQL: config.SQLConfig{Address: candidate.SQLAddress},
			},
			UUID:       candidate.UUID,
			Discovered: true,
			Complete:   false,
		})
	}
	return result
}

func complete(node config.NodeConfig) bool {
	return node.ID != "" && node.SQL.Address != "" && node.SQL.User != "" &&
		node.SSH.Address != "" && node.SSH.User != "" && node.Weight > 0 && node.Role != ""
}

func ParseIncomingAddresses(value string) ([]string, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}
	parts := strings.Split(value, ",")
	addresses := make([]string, 0, len(parts))
	for _, raw := range parts {
		address := strings.TrimSpace(raw)
		if _, _, err := net.SplitHostPort(address); err != nil {
			return nil, fmt.Errorf("invalid wsrep incoming address %q: %w", address, err)
		}
		addresses = append(addresses, address)
	}
	return addresses, nil
}

type NodeView struct {
	ID            string `json:"id"`
	ClusterUUID   string `json:"cluster_uuid"`
	ClusterSize   int    `json:"cluster_size"`
	ClusterStatus string `json:"cluster_status"`
	LocalState    string `json:"local_state"`
}

type HealthResult struct {
	Healthy bool     `json:"healthy"`
	Reasons []string `json:"reasons,omitempty"`
}

func Health(views []NodeView) HealthResult {
	result := HealthResult{Healthy: true}
	if len(views) == 0 {
		return HealthResult{Healthy: false, Reasons: []string{"no node views"}}
	}
	uuid := views[0].ClusterUUID
	for _, view := range views {
		if view.ClusterUUID == "" || view.ClusterUUID != uuid {
			result.Reasons = append(result.Reasons, fmt.Sprintf("node %s reports inconsistent cluster UUID", view.ID))
		}
		if view.ClusterStatus != "Primary" {
			result.Reasons = append(result.Reasons, fmt.Sprintf("node %s is not in Primary component", view.ID))
		}
		if view.LocalState != "Synced" {
			result.Reasons = append(result.Reasons, fmt.Sprintf("node %s is %s, not Synced", view.ID, view.LocalState))
		}
		if view.ClusterSize != len(views) {
			result.Reasons = append(result.Reasons, fmt.Sprintf("node %s reports cluster size %d, observed %d", view.ID, view.ClusterSize, len(views)))
		}
	}
	result.Healthy = len(result.Reasons) == 0
	return result
}
