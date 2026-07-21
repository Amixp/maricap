package change_test

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/amixp/maricap/internal/change"
)

type commandRunner struct {
	commands []string
	output   []byte
	outputs  [][]byte
	err      error
}

func (r *commandRunner) Run(_ context.Context, command string) ([]byte, error) {
	r.commands = append(r.commands, command)
	if len(r.outputs) > 0 {
		output := r.outputs[0]
		r.outputs = r.outputs[1:]
		return output, r.err
	}
	return r.output, r.err
}

func healthyDB(t *testing.T) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	database, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	return database, mock
}

func expectHealth(mock sqlmock.Sqlmock, uuid string) {
	mock.ExpectQuery("SHOW GLOBAL STATUS WHERE Variable_name IN").WillReturnRows(
		sqlmock.NewRows([]string{"Variable_name", "Value"}).
			AddRow("wsrep_cluster_status", "Primary").
			AddRow("wsrep_local_state_comment", "Synced").
			AddRow("wsrep_cluster_state_uuid", uuid),
	)
}

func TestRemoteTargetPreflightChecksFingerprintAndGaleraHealth(t *testing.T) {
	database, mock := healthyDB(t)
	defer database.Close()
	expectHealth(mock, "cluster-uuid")
	runner := &commandRunner{output: []byte("sha256:abc\n")}
	target, err := change.NewRemoteTarget("db1", "cluster-uuid", database, runner)
	if err != nil {
		t.Fatal(err)
	}
	err = target.Preflight(context.Background(), change.NodePlan{
		ID: "db1", ManagedConfigPath: "/etc/my.cnf.d/z99-maricap.cnf", ConfigFingerprint: "sha256:abc",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(runner.commands) != 1 || !strings.Contains(runner.commands[0], "sha256sum") {
		t.Fatalf("commands = %v", runner.commands)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteTargetPreflightRejectsChangedEffectiveValueAndMembership(t *testing.T) {
	database, mock := healthyDB(t)
	defer database.Close()
	mock.ExpectQuery("SELECT @@GLOBAL.max_connections").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("101"))
	runner := &commandRunner{output: []byte("sha256:abc\n")}
	target, err := change.NewRemoteTarget("db1", "cluster-uuid", database, runner, 3)
	if err != nil {
		t.Fatal(err)
	}
	err = target.Preflight(context.Background(), change.NodePlan{
		ID: "db1", ManagedConfigPath: "/etc/z.cnf", ConfigFingerprint: "sha256:abc",
		Before:  map[string]string{"max_connections": "100"},
		Changes: []change.Change{{Variable: "max_connections", Before: "100", After: "150", AutoApply: true, Dynamic: true, Persist: true}},
	})
	if err == nil || !strings.Contains(err.Error(), "changed") {
		t.Fatalf("Preflight() error=%v", err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteTargetRollbackPreflightChecksHealthConfigAndEffectiveValues(t *testing.T) {
	database, mock := healthyDB(t)
	defer database.Close()
	expectHealth(mock, "cluster-uuid")
	mock.ExpectQuery("SELECT @@GLOBAL.max_connections").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("150"))
	checksum := strings.Repeat("a", 64)
	runner := &commandRunner{outputs: [][]byte{[]byte("sha256:" + checksum + "\n"), []byte("sha256:abc\n")}}
	target, err := change.NewRemoteTarget("db1", "cluster-uuid", database, runner)
	if err != nil {
		t.Fatal(err)
	}
	err = target.PreflightRollback(context.Background(), change.NodePlan{
		ID: "db1", ManagedConfigPath: "/etc/z.cnf", ConfigFingerprint: "sha256:abc",
		Changes: []change.Change{{
			RuleID: "connections.max", Variable: "max_connections", Before: "100", After: "150",
			AutoApply: true, Dynamic: true, Persist: true,
		}},
	}, "file:/var/tmp/maricap-backup.123#sha256:"+checksum+"|/etc/z.cnf")
	if err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteTargetRejectsUnsafePathAndDisallowedVariable(t *testing.T) {
	database, _ := healthyDB(t)
	defer database.Close()
	target, err := change.NewRemoteTarget("db1", "", database, &commandRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := target.Fingerprint(context.Background(), "/etc/my.cnf;reboot"); err == nil {
		t.Fatal("Fingerprint() accepted shell metacharacters")
	}
	if err := target.SetGlobal(context.Background(), "innodb_flush_log_at_trx_commit", "0"); err == nil {
		t.Fatal("SetGlobal() accepted durability variable")
	}
}

func TestRemoteTargetSetGlobalReadsValueBack(t *testing.T) {
	database, mock := healthyDB(t)
	defer database.Close()
	mock.ExpectExec("SET GLOBAL max_connections = \\?").WithArgs("150").WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery("SELECT @@GLOBAL.max_connections").WillReturnRows(sqlmock.NewRows([]string{"value"}).AddRow("150"))
	target, err := change.NewRemoteTarget("db1", "", database, &commandRunner{})
	if err != nil {
		t.Fatal(err)
	}
	if err := target.SetGlobal(context.Background(), "max_connections", "150"); err != nil {
		t.Fatal(err)
	}
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatal(err)
	}
}

func TestRemoteTargetManagedFileCommandsAreAtomicAndRestorable(t *testing.T) {
	database, _ := healthyDB(t)
	defer database.Close()
	checksum := strings.Repeat("a", 64)
	runner := &commandRunner{output: []byte("file:/var/tmp/maricap-backup.123#sha256:" + checksum + "\n")}
	target, err := change.NewRemoteTarget("db1", "", database, runner)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	backup, err := target.Backup(ctx, "/etc/my.cnf.d/z99-maricap.cnf")
	if err != nil || backup != "file:/var/tmp/maricap-backup.123#sha256:"+checksum+"|/etc/my.cnf.d/z99-maricap.cnf" {
		t.Fatalf("backup=%q err=%v", backup, err)
	}
	if err := target.WriteManaged(ctx, "/etc/my.cnf.d/z99-maricap.cnf", "[mariadb]\nmax_connections=150\n"); err != nil {
		t.Fatal(err)
	}
	if err := target.ValidateManaged(ctx, "/etc/my.cnf.d/z99-maricap.cnf"); err != nil {
		t.Fatal(err)
	}
	if err := target.Restore(ctx, backup, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(runner.commands, "\n")
	for _, fragment := range []string{
		"mktemp", "base64 -d", "install -m 0644", "my_print_defaults --defaults-extra-file=\"$remote\"",
		"sync -d \"$backup\"", "sync -d \"$remote\"", "mv -f", "sync -f /etc/my.cnf.d", "/var/tmp/maricap-backup.123",
	} {
		if !strings.Contains(joined, fragment) {
			t.Fatalf("commands do not contain %q: %s", fragment, joined)
		}
	}
	if strings.Contains(joined, "rm -f /var/tmp/maricap-backup.123") {
		t.Fatalf("rollback deleted retry token: %s", joined)
	}
}

func TestParseManagedConfigKeepsOnlyNumericAllowlistedValues(t *testing.T) {
	got, err := change.ParseManagedConfig("[mariadb]\nmax_connections = 150\ninnodb_flush_log_at_trx_commit=0\nplugin=x\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["max_connections"] != "150" {
		t.Fatalf("values=%v", got)
	}
}
