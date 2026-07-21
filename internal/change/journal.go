package change

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

type Journal struct {
	SchemaVersion int         `json:"schema_version"`
	RecordedAt    time.Time   `json:"recorded_at"`
	Plan          Plan        `json:"plan"`
	Result        ApplyResult `json:"result"`
}

func SaveJournal(path string, journal Journal) error {
	if journal.SchemaVersion == 0 {
		journal.SchemaVersion = 1
	}
	body, err := json.MarshalIndent(journal, "", "  ")
	if err != nil {
		return fmt.Errorf("encode apply journal: %w", err)
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create journal directory: %w", err)
	}
	temporary, err := os.CreateTemp(dir, ".maricap-journal-*")
	if err != nil {
		return fmt.Errorf("create apply journal: %w", err)
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if err := temporary.Chmod(0o600); err != nil {
		_ = temporary.Close()
		return err
	}
	if _, err := temporary.Write(append(body, '\n')); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		_ = temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return fmt.Errorf("install apply journal: %w", err)
	}
	return syncDirectory(dir)
}

func LoadJournal(path string) (Journal, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return Journal{}, fmt.Errorf("read apply journal: %w", err)
	}
	var journal Journal
	if err := json.Unmarshal(body, &journal); err != nil {
		return Journal{}, fmt.Errorf("decode apply journal: %w", err)
	}
	if journal.SchemaVersion != 1 {
		return Journal{}, fmt.Errorf("unsupported journal schema %d", journal.SchemaVersion)
	}
	if err := journal.Plan.Verify(); err != nil {
		return Journal{}, fmt.Errorf("verify journal plan: %w", err)
	}
	return journal, nil
}
