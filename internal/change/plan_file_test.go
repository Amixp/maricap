package change_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/amixp/maricap/internal/change"
)

func TestPlanFileRoundTripRejectsTampering(t *testing.T) {
	path := filepath.Join(t.TempDir(), "plan.json")
	want := applyPlan(t)
	if err := change.SavePlan(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := change.LoadPlan(path)
	if err != nil || got.PlanID != want.PlanID {
		t.Fatalf("plan=%+v err=%v", got, err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for index := range body {
		if body[index] == '1' {
			body[index] = '9'
			break
		}
	}
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := change.LoadPlan(path); err == nil {
		t.Fatal("LoadPlan() accepted tampered plan")
	}
}
