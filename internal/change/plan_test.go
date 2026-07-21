package change_test

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/change"
	"github.com/amixp/maricap/internal/model"
)

func TestBuildPlanIsDeterministicAndTamperEvident(t *testing.T) {
	input := change.BuildInput{
		CreatedAt: time.Date(2026, 7, 21, 1, 2, 3, 0, time.UTC),
		ClusterID: "prod", ClusterUUID: "cluster-uuid",
		Evidence: model.EvidenceWindow{
			From:         time.Unix(0, 0),
			To:           time.Unix(0, 0).Add(7 * 24 * time.Hour),
			Completeness: 0.99,
		},
		Nodes: []change.NodeInput{{
			ID: "db1", ManagedConfigPath: "/etc/my.cnf.d/z99-maricap.cnf", ConfigFingerprint: "sha256:before",
			Current: map[string]string{"max_connections": "100"},
		}},
		Findings: []model.Finding{{
			RuleID: "connections.max", Scope: model.Scope{Cluster: "prod", Node: "db1"},
			Recommended: model.Value{Value: 150, Unit: "connections"}, ChangeClass: model.ChangeDynamic,
			Formula: "ceil(N-1 / 0.70)", Reason: "N-1 capacity",
		}},
	}
	first, err := change.BuildPlan(input)
	if err != nil {
		t.Fatal(err)
	}
	second, err := change.BuildPlan(input)
	if err != nil {
		t.Fatal(err)
	}
	if first.PlanID == "" || first.PlanID != second.PlanID {
		t.Fatalf("plan ids = %q %q", first.PlanID, second.PlanID)
	}
	if err := first.Verify(); err != nil {
		t.Fatal(err)
	}
	if len(first.Nodes) != 1 || len(first.Nodes[0].Changes) != 1 || first.Nodes[0].Changes[0].Variable != "max_connections" {
		t.Fatalf("plan = %+v", first)
	}
	if first.Nodes[0].Changes[0].Formula == "" {
		t.Fatal("plan change lost recommendation formula")
	}
	first.Nodes[0].Changes[0].After = "999"
	if err := first.Verify(); err == nil {
		t.Fatal("Verify() accepted a tampered plan")
	}
}

func TestBuildPlanRejectsIncompleteEvidenceAndUnknownAutomaticVariable(t *testing.T) {
	_, err := change.BuildPlan(change.BuildInput{
		CreatedAt: time.Now(), ClusterID: "prod",
		Evidence: model.EvidenceWindow{From: time.Now().Add(-time.Hour), To: time.Now(), Completeness: 0.50},
		Nodes:    []change.NodeInput{{ID: "db1"}},
	})
	if err == nil {
		t.Fatal("BuildPlan() accepted incomplete evidence")
	}
	if change.IsAutoApplyAllowed("innodb_flush_log_at_trx_commit") {
		t.Fatal("durability variable must never be auto-applied")
	}
}

func TestRenderManagedConfigContainsOnlyAllowedPersistentChanges(t *testing.T) {
	node := change.NodePlan{ID: "db1", Changes: []change.Change{
		{Variable: "max_connections", After: "150", Persist: true, AutoApply: true},
		{Variable: "gcache.size", After: "1G", Persist: false, AutoApply: false},
	}}
	got := change.RenderManagedConfig(node)
	if got != "[mariadb]\n# Managed by MariCap. Manual edits will be overwritten.\nmax_connections = 150\n" {
		t.Fatalf("managed config = %q", got)
	}
}
