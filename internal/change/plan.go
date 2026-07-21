package change

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/amixp/maricap/internal/model"
)

type BuildInput struct {
	CreatedAt   time.Time
	ClusterID   string
	ClusterUUID string
	Evidence    model.EvidenceWindow
	Nodes       []NodeInput
	Findings    []model.Finding
}

type NodeInput struct {
	ID                string
	ManagedConfigPath string
	ConfigFingerprint string
	ManagedBefore     map[string]string
	Current           map[string]string
}

type Change struct {
	RuleID          string `json:"rule_id"`
	Formula         string `json:"formula"`
	Reason          string `json:"reason"`
	Variable        string `json:"variable"`
	Before          string `json:"before"`
	After           string `json:"after"`
	Dynamic         bool   `json:"dynamic"`
	Persist         bool   `json:"persist"`
	AutoApply       bool   `json:"auto_apply"`
	RequiresRestart bool   `json:"requires_restart"`
}

type NodePlan struct {
	ID                string            `json:"id"`
	ManagedConfigPath string            `json:"managed_config_path"`
	ConfigFingerprint string            `json:"config_fingerprint"`
	ManagedBefore     map[string]string `json:"managed_before,omitempty"`
	Before            map[string]string `json:"before"`
	Changes           []Change          `json:"changes"`
}

type Plan struct {
	SchemaVersion int                  `json:"schema_version"`
	PlanID        string               `json:"plan_id"`
	CreatedAt     time.Time            `json:"created_at"`
	ClusterID     string               `json:"cluster_id"`
	ClusterUUID   string               `json:"cluster_uuid"`
	Evidence      model.EvidenceWindow `json:"evidence"`
	Nodes         []NodePlan           `json:"nodes"`
}

type variablePolicy struct {
	dynamic bool
	persist bool
}

var allowedVariables = map[string]variablePolicy{
	"max_connections":         {dynamic: true, persist: true},
	"innodb_buffer_pool_size": {dynamic: true, persist: true},
	"tmp_table_size":          {dynamic: true, persist: true},
	"max_heap_table_size":     {dynamic: true, persist: true},
	"thread_cache_size":       {dynamic: true, persist: true},
	"table_open_cache":        {dynamic: true, persist: true},
	"innodb_io_capacity":      {dynamic: true, persist: true},
	"innodb_io_capacity_max":  {dynamic: true, persist: true},
	"wsrep_applier_threads":   {dynamic: true, persist: true},
}

func IsAutoApplyAllowed(variable string) bool {
	_, ok := allowedVariables[variable]
	return ok
}

func BuildPlan(input BuildInput) (Plan, error) {
	if input.ClusterID == "" || input.CreatedAt.IsZero() {
		return Plan{}, fmt.Errorf("cluster and created_at are required")
	}
	if input.Evidence.To.Sub(input.Evidence.From) < 24*time.Hour || input.Evidence.Completeness < 0.80 {
		return Plan{}, fmt.Errorf("apply plan requires at least 24h and 80%% complete evidence")
	}
	findingsByNode := make(map[string][]model.Finding)
	for _, finding := range input.Findings {
		findingsByNode[finding.Scope.Node] = append(findingsByNode[finding.Scope.Node], finding)
	}
	plan := Plan{
		SchemaVersion: 1, CreatedAt: input.CreatedAt.UTC(), ClusterID: input.ClusterID,
		ClusterUUID: input.ClusterUUID, Evidence: input.Evidence,
	}
	for _, node := range input.Nodes {
		nodePlan := NodePlan{
			ID: node.ID, ManagedConfigPath: node.ManagedConfigPath,
			ConfigFingerprint: node.ConfigFingerprint, ManagedBefore: cloneStrings(node.ManagedBefore),
			Before: cloneStrings(node.Current),
		}
		for _, finding := range append(findingsByNode[node.ID], findingsByNode[""]...) {
			nodePlan.Changes = append(nodePlan.Changes, changesForFinding(finding, node.Current)...)
		}
		sort.Slice(nodePlan.Changes, func(i, j int) bool { return nodePlan.Changes[i].Variable < nodePlan.Changes[j].Variable })
		plan.Nodes = append(plan.Nodes, nodePlan)
	}
	sort.Slice(plan.Nodes, func(i, j int) bool { return plan.Nodes[i].ID < plan.Nodes[j].ID })
	plan.PlanID = plan.computeID()
	return plan, nil
}

func changesForFinding(finding model.Finding, current map[string]string) []Change {
	value := strconv.FormatInt(int64(math.Ceil(finding.Recommended.Value)), 10)
	var variables []string
	switch finding.RuleID {
	case "connections.max":
		variables = []string{"max_connections"}
	case "innodb.buffer_pool_size":
		variables = []string{"innodb_buffer_pool_size"}
	case "session.tmp_table_size":
		variables = []string{"max_heap_table_size", "tmp_table_size"}
	case "galera.applier_threads":
		variables = []string{"wsrep_applier_threads"}
	case "cache.thread_cache_size":
		variables = []string{"thread_cache_size"}
	case "cache.table_open_cache":
		variables = []string{"table_open_cache"}
	case "innodb.io_capacity":
		variables = []string{"innodb_io_capacity"}
	case "innodb.io_capacity_max":
		variables = []string{"innodb_io_capacity_max"}
	case "galera.gcache_size":
		return []Change{{
			RuleID: finding.RuleID, Formula: finding.Formula, Reason: finding.Reason,
			Variable: "gcache.size", Before: current["gcache.size"],
			After: value, Dynamic: false, Persist: false, AutoApply: false, RequiresRestart: true,
		}}
	case "innodb.redo_log_size":
		return []Change{{
			RuleID: finding.RuleID, Formula: finding.Formula, Reason: finding.Reason,
			Variable: "innodb_log_file_size", Before: current["innodb_log_file_size"],
			After: value, Dynamic: false, Persist: false, AutoApply: false, RequiresRestart: true,
		}}
	default:
		return nil
	}
	result := make([]Change, 0, len(variables))
	for _, variable := range variables {
		policy, ok := allowedVariables[variable]
		if !ok || current[variable] == value {
			continue
		}
		result = append(result, Change{
			RuleID: finding.RuleID, Formula: finding.Formula, Reason: finding.Reason,
			Variable: variable, Before: current[variable], After: value,
			Dynamic: policy.dynamic, Persist: policy.persist, AutoApply: true,
			RequiresRestart: !policy.dynamic,
		})
	}
	return result
}

func (p Plan) Verify() error {
	if p.SchemaVersion != 1 {
		return fmt.Errorf("unsupported plan schema %d", p.SchemaVersion)
	}
	if p.PlanID == "" || p.computeID() != p.PlanID {
		return fmt.Errorf("plan ID mismatch: plan is stale or tampered")
	}
	for _, node := range p.Nodes {
		for _, item := range node.Changes {
			if item.AutoApply && !IsAutoApplyAllowed(item.Variable) {
				return fmt.Errorf("variable %s is not in auto-apply allowlist", item.Variable)
			}
		}
	}
	return nil
}

func (p Plan) computeID() string {
	copy := p
	copy.PlanID = ""
	body, _ := json.Marshal(copy)
	hash := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(hash[:])
}

func RenderManagedConfig(node NodePlan) string {
	changes := append([]Change(nil), node.Changes...)
	sort.Slice(changes, func(i, j int) bool { return changes[i].Variable < changes[j].Variable })
	values := make(map[string]string)
	for variable, value := range node.ManagedBefore {
		if IsAutoApplyAllowed(variable) && numericValue.MatchString(value) {
			values[variable] = value
		}
	}
	changed := false
	for _, item := range changes {
		if !item.AutoApply || !item.Persist || !IsAutoApplyAllowed(item.Variable) {
			continue
		}
		values[item.Variable] = item.After
		changed = true
	}
	if !changed {
		return ""
	}
	variables := make([]string, 0, len(values))
	for variable := range values {
		variables = append(variables, variable)
	}
	sort.Strings(variables)
	var body strings.Builder
	body.WriteString("[mariadb]\n# Managed by MariCap. Manual edits will be overwritten.\n")
	for _, variable := range variables {
		fmt.Fprintf(&body, "%s = %s\n", variable, values[variable])
	}
	return body.String()
}

func cloneStrings(input map[string]string) map[string]string {
	result := make(map[string]string, len(input))
	for key, value := range input {
		result[key] = value
	}
	return result
}
