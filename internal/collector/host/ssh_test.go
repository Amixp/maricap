package host_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/riveraja/maricap/internal/collector/host"
)

func TestNewSSHRunnerRequiresKnownHosts(t *testing.T) {
	_, err := host.NewSSHRunner(host.SSHOptions{Address: "db1:22", User: "maricap", Password: "secret"})
	if err == nil || !strings.Contains(err.Error(), "known_hosts") {
		t.Fatalf("NewSSHRunner() error = %v", err)
	}
}

func TestNewSSHRunnerRequiresAuthentication(t *testing.T) {
	knownHosts := filepath.Join(t.TempDir(), "known_hosts")
	if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := host.NewSSHRunner(host.SSHOptions{Address: "db1:22", User: "maricap", KnownHostsPath: knownHosts})
	if err == nil || !strings.Contains(err.Error(), "authentication") {
		t.Fatalf("NewSSHRunner() error = %v", err)
	}
}
