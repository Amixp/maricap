package cli_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/amixp/maricap/internal/cli"
	"github.com/amixp/maricap/internal/config"
)

func TestRootExposesStableCommands(t *testing.T) {
	root := cli.New("test")
	var got []string
	for _, command := range root.Commands() {
		got = append(got, command.Name())
	}
	sort.Strings(got)
	want := []string{"apply", "completion", "discover", "help", "init", "plan", "report", "rollback", "serve", "status"}
	if len(got) != len(want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("commands = %v, want %v", got, want)
		}
	}
}

func TestInitWritesLoadable0600Config(t *testing.T) {
	output := filepath.Join(t.TempDir(), "maricap.yml")
	root := cli.New("test")
	root.SetArgs([]string{"init", "--output", output})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})

	if err := root.Execute(); err != nil {
		t.Fatalf("Execute() error = %v", err)
	}
	info, err := os.Stat(output)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("config mode = %o, want 600", got)
	}
	if _, err := config.Load(output); err != nil {
		t.Fatalf("generated config is invalid: %v", err)
	}
}

func TestInitRefusesToOverwrite(t *testing.T) {
	output := filepath.Join(t.TempDir(), "maricap.yml")
	if err := os.WriteFile(output, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := cli.New("test")
	root.SetArgs([]string{"init", "--output", output})
	root.SetOut(&bytes.Buffer{})
	root.SetErr(&bytes.Buffer{})

	if err := root.Execute(); err == nil {
		t.Fatal("Execute() error = nil, want overwrite refusal")
	}
	body, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != "keep" {
		t.Fatalf("existing config was overwritten: %q", body)
	}
}

func TestExitCodeUsesStableCategories(t *testing.T) {
	if got := cli.ExitCode(cli.WithExitCode(cli.ExitConfiguration, os.ErrPermission)); got != cli.ExitConfiguration {
		t.Fatalf("ExitCode()=%d", got)
	}
	if got := cli.ExitCode(os.ErrNotExist); got != cli.ExitRuntime {
		t.Fatalf("default ExitCode()=%d", got)
	}
}
