package change

import (
	"testing"
	"time"

	"github.com/amixp/maricap/internal/model"
)

func TestVerifyRejectsRehashedSemanticallyUnsafePlan(t *testing.T) {
	plan, err := BuildPlan(BuildInput{
		CreatedAt: time.Now(), ClusterID: "prod",
		Evidence: model.EvidenceWindow{From: time.Now().Add(-7 * 24 * time.Hour), To: time.Now(), Completeness: 0.99},
		Nodes:    []NodeInput{{ID: "db1", ManagedConfigPath: "/etc/z.cnf", Current: map[string]string{"max_connections": "100"}}},
		Findings: []model.Finding{{
			RuleID: "connections.max", Scope: model.Scope{Node: "db1"}, Recommended: model.Value{Value: 150}, ChangeClass: model.ChangeDynamic,
			Evidence: model.EvidenceWindow{From: time.Now().Add(-7 * 24 * time.Hour), To: time.Now(), Completeness: 0.99},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan.Nodes[0].Changes[0].After = "150\nplugin_load_add=evil"
	plan.PlanID = plan.computeID()
	if err := plan.Verify(); err == nil {
		t.Fatal("Verify() accepted non-numeric managed value with a valid hash")
	}
}

func TestVerifyRejectsRehashedRuleVariableSubstitution(t *testing.T) {
	plan, err := BuildPlan(BuildInput{
		CreatedAt: time.Now(), ClusterID: "prod",
		Evidence: model.EvidenceWindow{From: time.Now().Add(-7 * 24 * time.Hour), To: time.Now(), Completeness: 0.99},
		Nodes:    []NodeInput{{ID: "db1", ManagedConfigPath: "/etc/z.cnf", Current: map[string]string{"max_connections": "100"}}},
		Findings: []model.Finding{{
			RuleID: "connections.max", Scope: model.Scope{Node: "db1"}, Recommended: model.Value{Value: 150}, ChangeClass: model.ChangeDynamic,
			Evidence: model.EvidenceWindow{From: time.Now().Add(-7 * 24 * time.Hour), To: time.Now(), Completeness: 0.99},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	plan.Nodes[0].Before["table_open_cache"] = "100"
	plan.Nodes[0].Changes[0].Variable = "table_open_cache"
	plan.Nodes[0].Changes[0].Before = "100"
	plan.PlanID = plan.computeID()
	if err := plan.Verify(); err == nil {
		t.Fatal("Verify() accepted a variable unrelated to the recommendation rule")
	}
}
