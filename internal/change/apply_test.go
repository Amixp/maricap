package change_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/change"
	"github.com/amixp/maricap/internal/model"
)

type fakeTarget struct {
	id          string
	fingerprint string
	failSet     bool
	staleAfter  int
	preflights  int
	events      *[]string
}

func (t *fakeTarget) ID() string { return t.id }
func (t *fakeTarget) Preflight(context.Context, change.NodePlan) error {
	*t.events = append(*t.events, "preflight:"+t.id)
	t.preflights++
	if t.fingerprint != "ok" || t.staleAfter > 0 && t.preflights > t.staleAfter {
		return errors.New("stale fingerprint")
	}
	return nil
}

func TestApplyRechecksNodeImmediatelyBeforeBackup(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", staleAfter: 1, events: &events},
		&fakeTarget{id: "db2", fingerprint: "ok", events: &events},
	}
	_, err := change.Apply(context.Background(), plan, plan.PlanID, targets)
	if err == nil {
		t.Fatal("Apply() accepted fingerprint changed after cluster preflight")
	}
	for _, event := range events {
		if event == "backup:db1" || event == "write:db1" {
			t.Fatalf("unsafe event sequence: %v", events)
		}
	}
}
func (t *fakeTarget) Backup(context.Context, string) (string, error) {
	*t.events = append(*t.events, "backup:"+t.id)
	return "backup-" + t.id, nil
}
func (t *fakeTarget) WriteManaged(context.Context, string, string) error {
	*t.events = append(*t.events, "write:"+t.id)
	return nil
}
func (t *fakeTarget) ValidateManaged(context.Context, string) error {
	*t.events = append(*t.events, "validate:"+t.id)
	return nil
}
func (t *fakeTarget) SetGlobal(_ context.Context, variable, value string) error {
	*t.events = append(*t.events, "set:"+t.id+":"+variable+"="+value)
	if t.failSet {
		return errors.New("SET failed")
	}
	return nil
}
func (t *fakeTarget) VerifyHealth(context.Context) error {
	*t.events = append(*t.events, "health:"+t.id)
	return nil
}
func (t *fakeTarget) Restore(_ context.Context, backup string, before map[string]string) error {
	*t.events = append(*t.events, "restore:"+t.id+":"+backup)
	return nil
}

func applyPlan(t *testing.T) change.Plan {
	t.Helper()
	plan, err := change.BuildPlan(change.BuildInput{
		CreatedAt: time.Now(), ClusterID: "prod", ClusterUUID: "uuid",
		Evidence: model.EvidenceWindow{From: time.Now().Add(-7 * 24 * time.Hour), To: time.Now(), Completeness: 0.99},
		Nodes: []change.NodeInput{
			{ID: "db1", ManagedConfigPath: "/etc/z.cnf", ConfigFingerprint: "ok", Current: map[string]string{"max_connections": "100"}},
			{ID: "db2", ManagedConfigPath: "/etc/z.cnf", ConfigFingerprint: "ok", Current: map[string]string{"max_connections": "100"}},
		},
		Findings: []model.Finding{
			{RuleID: "connections.max", Scope: model.Scope{Node: "db1"}, Recommended: model.Value{Value: 150}},
			{RuleID: "connections.max", Scope: model.Scope{Node: "db2"}, Recommended: model.Value{Value: 150}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestApplyPreflightsEveryNodeBeforeWriting(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
		&fakeTarget{id: "db2", fingerprint: "stale", events: &events},
	}
	_, err := change.Apply(context.Background(), plan, plan.PlanID, targets)
	if err == nil {
		t.Fatal("Apply() error = nil, want stale-plan rejection")
	}
	want := []string{"preflight:db1", "preflight:db2"}
	if len(events) != len(want) || events[0] != want[0] || events[1] != want[1] {
		t.Fatalf("events = %v, want only preflights %v", events, want)
	}
}

func TestApplyRollsBackCurrentAndPreviousNodesInReverseOrder(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
		&fakeTarget{id: "db2", fingerprint: "ok", failSet: true, events: &events},
	}
	result, err := change.Apply(context.Background(), plan, plan.PlanID, targets)
	if err == nil || !result.RollbackComplete {
		t.Fatalf("result=%+v error=%v", result, err)
	}
	last := events[len(events)-2:]
	if last[0] != "restore:db2:backup-db2" || last[1] != "restore:db1:backup-db1" {
		t.Fatalf("rollback order = %v; events=%v", last, events)
	}
}

func TestRollbackRequiresPlanConfirmationAndUsesPersistedBackups(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
		&fakeTarget{id: "db2", fingerprint: "ok", events: &events},
	}
	result := change.ApplyResult{
		PlanID:       plan.PlanID,
		AppliedNodes: []string{"db1", "db2"},
		BackupTokens: map[string]string{"db1": "backup-db1", "db2": "backup-db2"},
	}
	if _, err := change.Rollback(context.Background(), plan, result, "wrong", targets); err == nil {
		t.Fatal("Rollback() accepted wrong confirmation")
	}
	got, err := change.Rollback(context.Background(), plan, result, plan.PlanID, targets)
	if err != nil || !got.RollbackComplete {
		t.Fatalf("result=%+v error=%v", got, err)
	}
	want := []string{"restore:db2:backup-db2", "restore:db1:backup-db1"}
	if len(events) != len(want) || events[0] != want[0] || events[1] != want[1] {
		t.Fatalf("events=%v want=%v", events, want)
	}
}
