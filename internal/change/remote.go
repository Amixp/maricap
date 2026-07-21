package change

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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
	id           string
	clusterUUID  string
	database     SQLRuntime
	runner       CommandRunner
	expectedSize int
}

var (
	safeAbsolutePath = regexp.MustCompile(`^/[A-Za-z0-9._/-]+$`)
	numericValue     = regexp.MustCompile(`^[0-9]+(?:\.[0-9]+)?$`)
	sha256Value      = regexp.MustCompile(`^[a-f0-9]{64}$`)
)

func NewRemoteTarget(id, clusterUUID string, database SQLRuntime, runner CommandRunner, expectedSize ...int) (*RemoteTarget, error) {
	if id == "" || database == nil || runner == nil {
		return nil, fmt.Errorf("remote target requires id, SQL connection and SSH runner")
	}
	size := 0
	if len(expectedSize) > 0 {
		size = expectedSize[0]
	}
	return &RemoteTarget{id: id, clusterUUID: clusterUUID, database: database, runner: runner, expectedSize: size}, nil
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
	for _, item := range node.Changes {
		if !item.AutoApply || !IsAutoApplyAllowed(item.Variable) {
			continue
		}
		var actual string
		if err := t.database.QueryRowContext(ctx, "SELECT @@GLOBAL."+item.Variable).Scan(&actual); err != nil {
			return fmt.Errorf("read current %s: %w", item.Variable, err)
		}
		if actual != item.Before {
			return fmt.Errorf("effective variable %s changed: got %s, planned %s", item.Variable, actual, item.Before)
		}
	}
	return t.VerifyHealth(ctx)
}

func (t *RemoteTarget) PreflightRollback(ctx context.Context, node NodePlan, backup string) error {
	if node.ID != t.id {
		return fmt.Errorf("plan target %q does not match %q", node.ID, t.id)
	}
	if err := t.VerifyHealth(ctx); err != nil {
		return err
	}
	backupPath, checksum, destination, err := parseBackupToken(backup)
	if err != nil {
		return err
	}
	if destination != node.ManagedConfigPath {
		return fmt.Errorf("backup destination %s does not match plan path %s", destination, node.ManagedConfigPath)
	}
	if backupPath != "" {
		body, err := t.runner.Run(ctx, "sudo -n sha256sum -- "+backupPath+" | awk '{print \"sha256:\" $1}'")
		if err != nil {
			return fmt.Errorf("verify backup: %w", err)
		}
		if strings.TrimSpace(string(body)) != "sha256:"+checksum {
			return fmt.Errorf("backup checksum mismatch")
		}
	}
	fingerprint, err := t.Fingerprint(ctx, node.ManagedConfigPath)
	if err != nil {
		return err
	}
	managed := RenderManagedConfig(node)
	expectedPostApply := fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(managed)))
	if fingerprint != expectedPostApply && fingerprint != node.ConfigFingerprint {
		return fmt.Errorf("managed config is neither planned post-apply nor original: got %s", fingerprint)
	}
	for _, item := range node.Changes {
		if !item.AutoApply || !item.Dynamic {
			continue
		}
		var actual string
		if err := t.database.QueryRowContext(ctx, "SELECT @@GLOBAL."+item.Variable).Scan(&actual); err != nil {
			return fmt.Errorf("read current %s: %w", item.Variable, err)
		}
		if actual != item.After && actual != item.Before {
			return fmt.Errorf("effective variable %s is neither planned post-apply nor original: got %s", item.Variable, actual)
		}
	}
	return nil
}

func (t *RemoteTarget) Backup(ctx context.Context, path string) (string, error) {
	if err := validatePath(path); err != nil {
		return "", err
	}
	command := "if sudo -n test -f " + path + "; then " +
		"backup=$(mktemp /var/tmp/maricap-backup.XXXXXX) && " +
		"sudo -n cp -- " + path + " \"$backup\" && sudo -n chmod 0600 \"$backup\" && " +
		"sudo -n sync -d \"$backup\" && sudo -n sync -f /var/tmp && " +
		"checksum=$(sudo -n sha256sum -- \"$backup\" | awk '{print $1}') && " +
		"printf 'file:%s#sha256:%s' \"$backup\" \"$checksum\"; else printf absent; fi"
	body, err := t.runner.Run(ctx, command)
	if err != nil {
		return "", fmt.Errorf("backup managed config: %w", err)
	}
	token := strings.TrimSpace(string(body))
	if token == "absent" {
		return token + "|" + path, nil
	}
	backupPath, checksum, _, parseErr := parseBackupToken(token + "|" + path)
	if parseErr != nil || backupPath == "" || checksum == "" {
		return "", fmt.Errorf("invalid backup token %q", token)
	}
	return token + "|" + path, nil
}

func (t *RemoteTarget) WriteManaged(ctx context.Context, path, contents string) error {
	if err := validatePath(path); err != nil {
		return err
	}
	encoded := base64.StdEncoding.EncodeToString([]byte(contents))
	directory := filepath.Dir(path)
	command := "tmp=$(mktemp /var/tmp/maricap-managed.XXXXXX) && remote=" + path + ".maricap.$$ && " +
		"trap 'rm -f \"$tmp\"; sudo -n rm -f \"$remote\"' EXIT && " +
		"printf %s " + encoded + " | base64 -d > \"$tmp\" && chmod 0644 \"$tmp\" && " +
		"sudo -n install -m 0644 \"$tmp\" \"$remote\" && " +
		"sudo -n my_print_defaults --defaults-extra-file=\"$remote\" mariadb >/dev/null && " +
		"sudo -n sync -d \"$remote\" && sudo -n mv -f -- \"$remote\" " + path +
		" && sudo -n sync -f " + directory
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
	const query = `SHOW GLOBAL STATUS WHERE Variable_name IN ('wsrep_cluster_status','wsrep_local_state_comment','wsrep_cluster_state_uuid','wsrep_cluster_size')`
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
	if t.expectedSize > 0 {
		size, err := strconv.Atoi(status["wsrep_cluster_size"])
		if err != nil || size != t.expectedSize {
			return fmt.Errorf("cluster membership changed: got size %q, planned %d", status["wsrep_cluster_size"], t.expectedSize)
		}
	}
	return nil
}

func (t *RemoteTarget) Restore(ctx context.Context, backup string, before map[string]string) error {
	if err := t.restoreBackup(ctx, backup); err != nil {
		return err
	}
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
	return errors.Join(failures...)
}

func (t *RemoteTarget) restoreBackup(ctx context.Context, backup string) error {
	backupPath, checksum, destination, err := parseBackupToken(backup)
	if err != nil {
		return err
	}
	var command string
	if backupPath == "" {
		command = "sudo -n rm -f " + destination + " && sudo -n sync -f " + filepath.Dir(destination)
	} else {
		command = "actual=$(sudo -n sha256sum -- " + backupPath + " | awk '{print $1}') && " +
			"test \"$actual\" = " + checksum + " && remote=" + destination + ".maricap.$$ && " +
			"trap 'sudo -n rm -f \"$remote\"' EXIT && " +
			"sudo -n install -m 0644 " + backupPath + " \"$remote\" && " +
			"sudo -n my_print_defaults --defaults-extra-file=\"$remote\" mariadb >/dev/null && " +
			"sudo -n sync -d \"$remote\" && sudo -n mv -f -- \"$remote\" " + destination +
			" && sudo -n sync -f " + filepath.Dir(destination)
	}
	if _, err := t.runner.Run(ctx, command); err != nil {
		return fmt.Errorf("restore managed config: %w", err)
	}
	return nil
}

func parseBackupToken(token string) (backupPath, checksum, destination string, err error) {
	parts := strings.SplitN(token, "|", 2)
	if len(parts) != 2 {
		return "", "", "", fmt.Errorf("backup token lacks destination")
	}
	destination = parts[1]
	if err := validatePath(destination); err != nil {
		return "", "", "", err
	}
	if parts[0] == "absent" {
		return "", "", destination, nil
	}
	if !strings.HasPrefix(parts[0], "file:") {
		return "", "", "", fmt.Errorf("invalid backup token %q", token)
	}
	fileParts := strings.SplitN(strings.TrimPrefix(parts[0], "file:"), "#sha256:", 2)
	if len(fileParts) != 2 || validatePath(fileParts[0]) != nil || !sha256Value.MatchString(fileParts[1]) {
		return "", "", "", fmt.Errorf("invalid backup token %q", token)
	}
	return fileParts[0], fileParts[1], destination, nil
}

func validatePath(path string) error {
	if !safeAbsolutePath.MatchString(path) || strings.Contains(path, "..") || strings.Contains(path, "//") {
		return fmt.Errorf("unsafe absolute path %q", path)
	}
	return nil
}
