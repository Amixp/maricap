package model_test

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/riveraja/maricap/internal/model"
)

func TestFindingJSONUsesStableContract(t *testing.T) {
	f := model.Finding{
		RuleID:      "connections.max",
		Severity:    model.SeverityWarning,
		Confidence:  model.ConfidenceHigh,
		Scope:       model.Scope{Cluster: "prod", Node: "db1"},
		Observed:    model.Value{Value: 80, Unit: "connections"},
		Recommended: model.Value{Value: 125, Unit: "connections"},
		Formula:     "ceil(80/0.70)+5",
		Reason:      "N-1 peak exceeds configured capacity",
		ChangeClass: model.ChangeDynamic,
		Evidence: model.EvidenceWindow{
			From:         time.Date(2026, 7, 14, 0, 0, 0, 0, time.UTC),
			To:           time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC),
			Completeness: 0.99,
		},
	}

	b, err := json.Marshal(f)
	if err != nil {
		t.Fatal(err)
	}
	got := string(b)
	for _, field := range []string{
		`"rule_id":"connections.max"`,
		`"severity":"warning"`,
		`"confidence":"high"`,
		`"change_class":"dynamic"`,
		`"completeness":0.99`,
	} {
		if !strings.Contains(got, field) {
			t.Fatalf("JSON %s does not contain %s", got, field)
		}
	}
}
