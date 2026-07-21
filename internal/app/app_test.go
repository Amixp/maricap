package app_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/amixp/maricap/internal/app"
	"github.com/amixp/maricap/internal/config"
)

func TestOpenBuildsRuntimeWithoutContactingDatabaseNodes(t *testing.T) {
	dir := t.TempDir()
	knownHosts := filepath.Join(dir, "known_hosts")
	if err := os.WriteFile(knownHosts, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Example()
	cfg.Storage.SQLitePath = filepath.Join(dir, "maricap.db")
	cfg.Storage.VictoriaMetricsURL = "http://127.0.0.1:8428"
	node := &cfg.Clusters[0].Nodes[0]
	node.SSH.KeyPath = ""
	node.SSH.Password = "secret"
	node.SSH.KnownHostsPath = knownHosts

	runtime, err := app.Open(cfg)
	if err != nil {
		t.Fatalf("Open() contacted a remote dependency or failed local setup: %v", err)
	}
	if err := runtime.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cfg.Storage.SQLitePath); err != nil {
		t.Fatalf("SQLite database was not created: %v", err)
	}
}
