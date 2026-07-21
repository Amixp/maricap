package ops_test

import (
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/amixp/maricap/internal/config"
)

func projectRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

func TestShippedExampleConfigurationIsLoadable(t *testing.T) {
	source, err := os.Open(filepath.Join(projectRoot(t), "configs/maricap.example.yml"))
	if err != nil {
		t.Fatal(err)
	}
	defer source.Close()
	path := filepath.Join(t.TempDir(), "maricap.yml")
	target, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(target, source); err != nil {
		_ = target.Close()
		t.Fatal(err)
	}
	if err := target.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := config.Load(path); err != nil {
		t.Fatalf("example config: %v", err)
	}
}

func requireAsset(t *testing.T, path string, fragments ...string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(projectRoot(t), path))
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	for _, fragment := range fragments {
		if !strings.Contains(string(body), fragment) {
			t.Errorf("%s does not contain %q", path, fragment)
		}
	}
}

func TestOperationalAssetsContainSafetyAndVerificationContracts(t *testing.T) {
	requireAsset(t, "deploy/maricap.service",
		"User=maricap", "ExecStart=/usr/local/bin/maricap serve", "NoNewPrivileges=true", "ProtectSystem=strict")
	requireAsset(t, "Containerfile", "CGO_ENABLED=0", "USER nonroot")
	requireAsset(t, "compose.yml", "victoriametrics/victoria-metrics:v1.144.0", "-retentionPeriod=12")
	requireAsset(t, ".github/workflows/ci.yml", "go test -race ./...", "go vet ./...", "staticcheck", "govulncheck", "GOARCH")
	for _, path := range []string{"docs/operations.md", "docs/security.md", "docs/troubleshooting.md", "configs/maricap.example.yml"} {
		requireAsset(t, path)
	}
}
