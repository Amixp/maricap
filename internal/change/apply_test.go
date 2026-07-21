package change_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/change"
	"github.com/amixp/maricap/internal/model"
)

type fakeTarget struct {
	id            string
	fingerprint   string
	failSet       bool
	rollbackStale bool
	staleAfter    int
	preflights    int
	events        *[]string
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
func (t *fakeTarget) PreflightRollback(context.Context, change.NodePlan, string) error {
	if t.rollbackStale {
		return errors.New("rollback target changed")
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
			{RuleID: "connections.max", Scope: model.Scope{Node: "db1"}, Recommended: model.Value{Value: 150}, ChangeClass: model.ChangeDynamic, Evidence: completeRuleEvidence()},
			{RuleID: "connections.max", Scope: model.Scope{Node: "db2"}, Recommended: model.Value{Value: 150}, ChangeClass: model.ChangeDynamic, Evidence: completeRuleEvidence()},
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

func TestApplyRejectsExpiredPlanBeforePreflight(t *testing.T) {
	plan, err := change.BuildPlan(change.BuildInput{
		CreatedAt: time.Now().Add(-25 * time.Hour), ClusterID: "prod", ClusterUUID: "uuid",
		Evidence: model.EvidenceWindow{From: time.Now().Add(-8 * 24 * time.Hour), To: time.Now().Add(-25 * time.Hour), Completeness: 0.99},
		Nodes: []change.NodeInput{{
			ID: "db1", ManagedConfigPath: "/etc/z.cnf", ConfigFingerprint: "ok",
			Current: map[string]string{"max_connections": "100"},
		}},
		Findings: []model.Finding{{
			RuleID: "connections.max", Scope: model.Scope{Node: "db1"}, Recommended: model.Value{Value: 150}, ChangeClass: model.ChangeDynamic, Evidence: completeRuleEvidence(),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	_, err = change.Apply(context.Background(), plan, plan.PlanID, []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
	})
	if err == nil || len(events) != 0 {
		t.Fatalf("expired plan was used: err=%v events=%v", err, events)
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
	if len(result.AppliedNodes) != 2 || result.BackupTokens["db2"] == "" {
		t.Fatalf("failed current node is absent from rollback journal: %+v", result)
	}
	last := events[len(events)-2:]
	if last[0] != "restore:db2:backup-db2" || last[1] != "restore:db1:backup-db1" {
		t.Fatalf("rollback order = %v; events=%v", last, events)
	}
}

func TestApplyRecorderPersistsIntentAndBackupBeforeWrite(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
		&fakeTarget{id: "db2", fingerprint: "ok", events: &events},
	}
	_, err := change.ApplyWithRecorder(context.Background(), plan, plan.PlanID, targets, func(result change.ApplyResult) error {
		events = append(events, fmt.Sprintf("record:%d", len(result.BackupTokens)))
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	backup, record, write := -1, -1, -1
	for index, event := range events {
		switch event {
		case "backup:db1":
			backup = index
		case "record:1":
			record = index
		case "write:db1":
			write = index
		}
	}
	if backup < 0 || record <= backup || write <= record {
		t.Fatalf("journal is not durable before write: %v", events)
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

func TestRollbackPreflightsEveryTargetBeforeRestore(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
		&fakeTarget{id: "db2", fingerprint: "ok", rollbackStale: true, events: &events},
	}
	previous := change.ApplyResult{
		PlanID: plan.PlanID, AppliedNodes: []string{"db1", "db2"},
		BackupTokens: map[string]string{"db1": "backup-db1", "db2": "backup-db2"},
	}
	if _, err := change.Rollback(context.Background(), plan, previous, plan.PlanID, targets); err == nil {
		t.Fatal("Rollback() accepted a changed target")
	}
	for _, event := range events {
		if strings.HasPrefix(event, "restore:") {
			t.Fatalf("rollback mutated before global preflight completed: %v", events)
		}
	}
}

func TestRollbackRecorderPersistsPerNodeProgress(t *testing.T) {
	plan := applyPlan(t)
	var events []string
	targets := []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
		&fakeTarget{id: "db2", fingerprint: "ok", events: &events},
	}
	previous := change.ApplyResult{
		PlanID: plan.PlanID, AppliedNodes: []string{"db1", "db2"},
		BackupTokens: map[string]string{"db1": "backup-db1", "db2": "backup-db2"},
	}
	var recorded [][]string
	var completionStates []bool
	result, err := change.RollbackWithRecorder(context.Background(), plan, previous, plan.PlanID, targets, func(state change.ApplyResult) error {
		recorded = append(recorded, append([]string(nil), state.RolledBackNodes...))
		completionStates = append(completionStates, state.RollbackComplete)
		return nil
	})
	if err != nil || !result.RollbackComplete || len(recorded) < 3 || len(recorded[0]) != 1 || len(recorded[1]) != 2 || completionStates[0] || completionStates[1] || !completionStates[len(completionStates)-1] {
		t.Fatalf("result=%+v recorded=%v complete=%v err=%v", result, recorded, completionStates, err)
	}
}

func TestApplyDoesNotBackupOrMarkManualOnlyNode(t *testing.T) {
	// Rebuild an immutable plan with only a manual gcache recommendation.
	manual, err := change.BuildPlan(change.BuildInput{
		CreatedAt: time.Now(), ClusterID: "prod", ClusterUUID: "uuid",
		Evidence: model.EvidenceWindow{From: time.Now().Add(-7 * 24 * time.Hour), To: time.Now(), Completeness: 0.99},
		Nodes:    []change.NodeInput{{ID: "db1", ManagedConfigPath: "/etc/z.cnf", ConfigFingerprint: "ok"}},
		Findings: []model.Finding{{RuleID: "galera.gcache_size", Recommended: model.Value{Value: 1024}, ChangeClass: model.ChangeRestartNeeded}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var events []string
	result, err := change.Apply(context.Background(), manual, manual.PlanID, []change.Target{
		&fakeTarget{id: "db1", fingerprint: "ok", events: &events},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, event := range events {
		if event == "backup:db1" || event == "write:db1" {
			t.Fatalf("manual plan changed target: %v", events)
		}
	}
	if len(result.AppliedNodes) != 0 || len(result.BackupTokens) != 0 {
		t.Fatalf("result=%+v", result)
	}
}
