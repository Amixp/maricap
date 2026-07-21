package config_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/amixp/maricap/internal/config"
)

const validConfig = `
schema_version: 1
storage:
  sqlite_path: /var/lib/maricap/maricap.db
  victoriametrics_url: http://127.0.0.1:8428
  password: vm-secret
policy:
  headroom: 0.30
clusters:
  - id: production
    seeds:
      - id: db1
        sql:
          address: 10.0.0.1:3306
          user: observer
          password: sql-secret
        ssh:
          address: 10.0.0.1:22
          user: maricap
          password: ssh-secret
          known_hosts_path: /var/lib/maricap/.ssh/known_hosts
    nodes:
      - id: db1
        role: both
        weight: 100
        managed_config_path: /etc/my.cnf.d/z99-maricap.cnf
        sql:
          address: 10.0.0.1:3306
          user: observer
          password: sql-secret
        ssh:
          address: 10.0.0.1:22
          user: maricap
          password: ssh-secret
          known_hosts_path: /var/lib/maricap/.ssh/known_hosts
`

func writeConfig(t *testing.T, mode os.FileMode, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "maricap.yml")
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadAppliesOperationalDefaults(t *testing.T) {
	path := writeConfig(t, 0o600, validConfig)

	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}

	if cfg.Policy.SampleInterval != 15*time.Second {
		t.Fatalf("sample interval = %s, want 15s", cfg.Policy.SampleInterval)
	}
	if cfg.Policy.DigestInterval != 5*time.Minute {
		t.Fatalf("digest interval = %s, want 5m", cfg.Policy.DigestInterval)
	}
	if cfg.Policy.RawRetention != 7*24*time.Hour {
		t.Fatalf("raw retention = %s, want 7d", cfg.Policy.RawRetention)
	}
	if cfg.Policy.ReportWindow != 7*24*time.Hour {
		t.Fatalf("report window = %s, want 7d", cfg.Policy.ReportWindow)
	}
	if cfg.Policy.ISTWindow != 2*time.Hour {
		t.Fatalf("IST window = %s, want 2h", cfg.Policy.ISTWindow)
	}
	if cfg.Apply.Enabled {
		t.Fatal("apply must be disabled by default")
	}
}

func TestLoadRejectsConfigReadableByGroup(t *testing.T) {
	path := writeConfig(t, 0o640, validConfig)

	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "0600") {
		t.Fatalf("Load() error = %v, want permissions error", err)
	}
}

func TestLoadRejectsInvalidNodeWeight(t *testing.T) {
	path := writeConfig(t, 0o600, strings.Replace(validConfig, "weight: 100", "weight: 0", 1))

	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "weight") {
		t.Fatalf("Load() error = %v, want weight validation error", err)
	}
}

func TestRedactedRemovesEveryCredential(t *testing.T) {
	path := writeConfig(t, 0o600, validConfig)
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}

	redacted := cfg.Redacted()
	dump := redacted.String() + cfg.String()
	for _, secret := range []string{"vm-secret", "sql-secret", "ssh-secret"} {
		if strings.Contains(dump, secret) {
			t.Fatalf("redacted config contains %q: %s", secret, dump)
		}
	}
	if strings.Count(dump, "[REDACTED]") < 3 {
		t.Fatalf("redacted config does not mark secrets: %s", dump)
	}
}

func TestLoadRejectsUnknownYAMLFields(t *testing.T) {
	body := strings.Replace(validConfig, "schema_version: 1", "schema_version: 1\nunknown_option: true", 1)
	_, err := config.Load(writeConfig(t, 0o600, body))
	if err == nil || !strings.Contains(err.Error(), "unknown_option") {
		t.Fatalf("Load() error=%v, want unknown field", err)
	}
	body = strings.Replace(validConfig, "  headroom: 0.30", "  headroom: 0.30\n  unknown_policy_option: true", 1)
	_, err = config.Load(writeConfig(t, 0o600, body))
	if err == nil || !strings.Contains(err.Error(), "unknown_policy_option") {
		t.Fatalf("Load() nested error=%v, want unknown policy field", err)
	}
}

func TestApplyRequiresSeparateCredentialsAndManagedPath(t *testing.T) {
	body := strings.Replace(validConfig, "schema_version: 1", "schema_version: 1\napply:\n  enabled: true", 1)
	path := writeConfig(t, 0o600, body)
	_, err := config.Load(path)
	if err == nil || !strings.Contains(err.Error(), "apply_sql") {
		t.Fatalf("Load() error=%v, want apply credential error", err)
	}

	body = strings.Replace(body, "        managed_config_path: /etc/my.cnf.d/z99-maricap.cnf\n", `        managed_config_path: /etc/my.cnf.d/z99-maricap.cnf
        apply_sql:
          user: maricap_apply
          password: apply-sql-secret
        apply_ssh:
          user: maricap_apply
          password: apply-ssh-secret
`, 1)
	path = writeConfig(t, 0o600, body)
	if _, err := config.Load(path); err != nil {
		t.Fatalf("Load() with separate apply credentials: %v", err)
	}
}

func TestLoadRejectsNonPositiveIntervals(t *testing.T) {
	body := strings.Replace(validConfig, "  headroom: 0.30", "  sample_interval: 0s\n  headroom: 0.30", 1)
	_, err := config.Load(writeConfig(t, 0o600, body))
	if err == nil || !strings.Contains(err.Error(), "sample_interval") {
		t.Fatalf("Load() error=%v, want interval validation", err)
	}
}

func TestLoadRejectsNodeWithoutSSHAuthentication(t *testing.T) {
	body := strings.Replace(validConfig, "          password: ssh-secret\n          known_hosts_path:", "          known_hosts_path:", 2)
	_, err := config.Load(writeConfig(t, 0o600, body))
	if err == nil || !strings.Contains(err.Error(), "SSH authentication") {
		t.Fatalf("Load() error=%v, want SSH auth validation", err)
	}
}
