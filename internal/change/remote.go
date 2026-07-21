package change

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
)

type CommandRunner interface {
	Run(context.Context, string) ([]byte, error)
}

type SQLRuntime interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type RemoteTarget struct {
	id          string
	clusterUUID string
	database    SQLRuntime
	runner      CommandRunner
}

var (
	safeAbsolutePath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
	numericValue     = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
)

func NewRemoteTarget(id, clusterUUID string, database SQLRuntime, runner CommandRunner) (*RemoteTarget, error) {
	if id == "" || database == nil || runner == nil {
		return nil, fmt.Errorf("remote target requires id, SQL connection and SSH runner")
	}
	return &RemoteTarget{id: id, clusterUUID: clusterUUID, database: database, runner: runner}, nil
}

func (t *RemoteTarget) ID() string { return t.id }

func (t *RemoteTarget) Fingerprint(ctx context.Context, path string) (string, error) {
	if err := validatePath(path); err != nil {
		return "", err
	}
	command := "if sudo -n test -f " + path + "; then sudo -n sha256sum -- " + path +
		" | awk '{print \"sha256:\" $1}'; else printf missing; fi"
	body, err := t.runner.Run(ctx, command)
	if err != nil {
		return "", fmt.Errorf("fingerprint managed config: %w", err)
	}
	value := strings.TrimSpace(string(body))
	if value != "missing" && !strings.HasPrefix(value, "sha256:") {
		return "", fmt.Errorf("unexpected managed config fingerprint %q", value)
	}
	return value, nil
}

func (t *RemoteTarget) ReadManagedValues(ctx context.Context, path string) (map[string]string, error) {
	if err := validatePath(path); err != nil {
		return nil, err
	}
	command := "if sudo -n test -f " + path + "; then printf 'file:'; sudo -n base64 -w0 -- " + path + "; else printf absent; fi"
	body, err := t.runner.Run(ctx, command)
	if err != nil {
		return nil, fmt.Errorf("read managed config: %w", err)
	}
	encoded := strings.TrimSpace(string(body))
	if encoded == "absent" {
		return map[string]string{}, nil
	}
	if !strings.HasPrefix(encoded, "file:") {
		return nil, fmt.Errorf("unexpected managed config response")
	}
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(encoded, "file:"))
	if err != nil {
		return nil, fmt.Errorf("decode managed config: %w", err)
	}
	return ParseManagedConfig(string(decoded))
}

func ParseManagedConfig(contents string) (map[string]string, error) {
	values := make(map[string]string)
	for _, raw := range strings.Split(contents, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") || strings.HasPrefix(line, "[") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) != 2 {
			continue
		}
		variable, value := strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		if !IsAutoApplyAllowed(variable) {
			continue
		}
		if !numericValue.MatchString(value) {
			return nil, fmt.Errorf("managed variable %s has non-numeric value", variable)
		}
		values[variable] = value
	}
	return values, nil
}

func (t *RemoteTarget) Preflight(ctx context.Context, node NodePlan) error {
	if node.ID != t.id {
		return fmt.Errorf("plan target %q does not match %q", node.ID, t.id)
	}
	fingerprint, err := t.Fingerprint(ctx, node.ManagedConfigPath)
	if err != nil {
		return err
	}
	if fingerprint != node.ConfigFingerprint {
		return fmt.Errorf("managed config changed: got %s, planned %s", fingerprint, node.ConfigFingerprint)
	}
	return t.VerifyHealth(ctx)
}

func (t *RemoteTarget) Backup(ctx context.Context, path string) (string, error) {
	if err := validatePath(path); err != nil {
		return "", err
	}
	command := "if sudo -n test -f " + path + "; then " +
		"backup=$(mktemp /var/tmp/maricap-backup.XXXXXX) && " +
		"sudo -n cp -- " + path + " \"$backup\" && sudo -n chmod 0600 \"$backup\" && " +
		"printf 'file:%s' \"$backup\"; else printf absent; fi"
	body, err := t.runner.Run(ctx, command)
	if err != nil {
		return "", fmt.Errorf("backup managed config: %w", err)
	}
	token := strings.TrimSpace(string(body))
	if token == "absent" {
		return token + "|" + path, nil
	}
	if !strings.HasPrefix(token, "file:") || validatePath(strings.TrimPrefix(token, "file:")) != nil {
		return "", fmt.Errorf("invalid backup token %q", token)
	}
	return token + "|" + path, nil
}

func (t *RemoteTarget) WriteManaged(ctx context.Context, path, contents string) error {
	if err := validatePath(path); err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(contents))
	command := "tmp=$(mktemp /var/tmp/maricap-managed.XXXXXX) && " +
		"trap 'rm -f \"$tmp\"' EXIT && " +
		"printf %s " + encoded + " | base64 -d > \"$tmp\" && chmod 0644 \"$tmp\" && " +
		"sudo -n install -m 0644 \"$tmp\" " + path
	if _, err := t.runner.Run(ctx, command); err != nil {
		return fmt.Errorf("atomically install managed config: %w", err)
	}
	return nil
}

func (t *RemoteTarget) ValidateManaged(ctx context.Context, path string) error {
	if err := validatePath(path); err != nil {
		return err
	}
	command := "sudo -n my_print_defaults --defaults-extra-file=" + path + " mariadb >/dev/null"
	if _, err := t.runner.Run(ctx, command); err != nil {
		return fmt.Errorf("validate managed config: %w", err)
	}
	return nil
}

func (t *RemoteTarget) SetGlobal(ctx context.Context, variable, value string) error {
	if !IsAutoApplyAllowed(variable) {
		return fmt.Errorf("variable %s is not in auto-apply allowlist", variable)
	}
	if !numericValue.MatchString(value) {
		return fmt.Errorf("variable %s has unsafe numeric value %q", variable, value)
	}
	if _, err := t.database.ExecContext(ctx, "SET GLOBAL "+variable+" = ?", value); err != nil {
		return err
	}
	var actual string
	if err := t.database.QueryRowContext(ctx, "SELECT @@GLOBAL."+variable).Scan(&actual); err != nil {
		return fmt.Errorf("read back %s: %w", variable, err)
	}
	if actual != value {
		return fmt.Errorf("read back %s=%s, want %s", variable, actual, value)
	}
	return nil
}

func (t *RemoteTarget) VerifyHealth(ctx context.Context) error {
	const query = `SHOW GLOBAL STATUS WHERE Variable_name IN ('wsrep_cluster_status','wsrep_local_state_comment','wsrep_cluster_state_uuid')`
	rows, err := t.database.QueryContext(ctx, query)
	if err != nil {
		return fmt.Errorf("query Galera health: %w", err)
	}
	defer rows.Close()
	status := make(map[string]string)
	for rows.Next() {
		var name, value string
		if err := rows.Scan(&name, &value); err != nil {
			return err
		}
		status[name] = value
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if status["wsrep_cluster_status"] != "Primary" || status["wsrep_local_state_comment"] != "Synced" {
		return fmt.Errorf("galera is not Primary/Synced: status=%q state=%q",
			status["wsrep_cluster_status"], status["wsrep_local_state_comment"])
	}
	if t.clusterUUID != "" && status["wsrep_cluster_state_uuid"] != t.clusterUUID {
		return fmt.Errorf("cluster UUID changed: got %q, planned %q", status["wsrep_cluster_state_uuid"], t.clusterUUID)
	}
	return nil
}

func (t *RemoteTarget) Restore(ctx context.Context, backup string, before map[string]string) error {
	variables := make([]string, 0, len(before))
	for variable := range before {
		if IsAutoApplyAllowed(variable) {
			variables = append(variables, variable)
		}
	}
	sort.Strings(variables)
	var failures []error
	for _, variable := range variables {
		if before[variable] == "" {
			continue
		}
		if err := t.SetGlobal(ctx, variable, before[variable]); err != nil {
			failures = append(failures, fmt.Errorf("restore %s: %w", variable, err))
		}
	}
	if err := t.restoreBackup(ctx, backup); err != nil {
		failures = append(failures, err)
	}
	return errors.Join(failures...)
}

func (t *RemoteTarget) restoreBackup(ctx context.Context, backup string) error {
	parts := strings.SplitN(backup, "|", 2)
	if len(parts) != 2 {
		return fmt.Errorf("backup token lacks destination")
	}
	source, destination := parts[0], parts[1]
	if err := validatePath(destination); err != nil {
		return err
	}
	var command string
	if source == "absent" {
		command = "sudo -n rm -f " + destination
	} else if strings.HasPrefix(source, "file:") {
		backupPath := strings.TrimPrefix(source, "file:")
		if err := validatePath(backupPath); err != nil {
			return err
		}
		command = "sudo -n install -m 0644 " + backupPath + " " + destination +
			" && sudo -n rm -f " + backupPath
	} else {
		return fmt.Errorf("invalid backup token %q", backup)
	}
	if _, err := t.runner.Run(ctx, command); err != nil {
		return fmt.Errorf("restore managed config: %w", err)
	}
	return nil
}

func validatePath(path string) error {
	if !safeAbsolutePath.MatchString(path) || strings.Contains(path, "..") || strings.Contains(path, "//") {
		return fmt.Errorf("unsafe absolute path %q", path)
	}
	return nil
}
