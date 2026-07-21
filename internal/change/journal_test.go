package change_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/change"
)

func TestJournalRoundTripIs0600(t *testing.T) {
	path := filepath.Join(t.TempDir(), "apply.json")
	want := change.Journal{
		SchemaVersion: 1,
		RecordedAt:    time.Date(2026, 7, 21, 0, 0, 0, 0, time.UTC),
		Plan:          applyPlan(t),
		Result: change.ApplyResult{
			PlanID:       "plan-id",
			AppliedNodes: []string{"db1"},
			BackupTokens: map[string]string{"db1": "file:/tmp/backup|/etc/z.cnf"},
		},
	}
	if err := change.SaveJournal(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := change.LoadJournal(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.Result.BackupTokens["db1"] != want.Result.BackupTokens["db1"] || got.Plan.PlanID != want.Plan.PlanID {
		t.Fatalf("journal=%+v want=%+v", got, want)
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("journal mode=%v err=%v", info, err)
	}
}
