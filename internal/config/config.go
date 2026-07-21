package config

import (
	"bytes"
	"fmt"
	"os"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

const redactedValue = "[REDACTED]"

type Config struct {
	SchemaVersion int             `yaml:"schema_version"`
	Storage       StorageConfig   `yaml:"storage"`
	Policy        PolicyConfig    `yaml:"policy"`
	Apply         ApplyConfig     `yaml:"apply"`
	Clusters      []ClusterConfig `yaml:"clusters"`
}

type StorageConfig struct {
	SQLitePath         string `yaml:"sqlite_path"`
	VictoriaMetricsURL string `yaml:"victoriametrics_url"`
	Username           string `yaml:"username,omitempty"`
	Password           string `yaml:"password,omitempty"`
	BearerToken        string `yaml:"bearer_token,omitempty"`
}

type PolicyConfig struct {
	SampleInterval  time.Duration `yaml:"-"`
	DigestInterval  time.Duration `yaml:"-"`
	RawRetention    time.Duration `yaml:"-"`
	DigestRetention time.Duration `yaml:"-"`
	ReportWindow    time.Duration `yaml:"-"`
	ISTWindow       time.Duration `yaml:"-"`
	Headroom        float64       `yaml:"headroom"`
}

func (p PolicyConfig) MarshalYAML() (any, error) {
	return struct {
		SampleInterval  string  `yaml:"sample_interval"`
		DigestInterval  string  `yaml:"digest_interval"`
		RawRetention    string  `yaml:"raw_retention"`
		DigestRetention string  `yaml:"digest_retention"`
		ReportWindow    string  `yaml:"report_window"`
		ISTWindow       string  `yaml:"ist_window"`
		Headroom        float64 `yaml:"headroom"`
	}{
		SampleInterval:  p.SampleInterval.String(),
		DigestInterval:  p.DigestInterval.String(),
		RawRetention:    p.RawRetention.String(),
		DigestRetention: p.DigestRetention.String(),
		ReportWindow:    p.ReportWindow.String(),
		ISTWindow:       p.ISTWindow.String(),
		Headroom:        p.Headroom,
	}, nil
}

func (p *PolicyConfig) UnmarshalYAML(node *yaml.Node) error {
	allowed := map[string]struct{}{
		"sample_interval": {}, "digest_interval": {}, "raw_retention": {},
		"digest_retention": {}, "report_window": {}, "ist_window": {}, "headroom": {},
	}
	if node.Kind == yaml.MappingNode {
		for index := 0; index+1 < len(node.Content); index += 2 {
			name := node.Content[index].Value
			if _, ok := allowed[name]; !ok {
				return fmt.Errorf("field %s not found in type config.PolicyConfig", name)
			}
		}
	}
	var raw struct {
		SampleInterval  string   `yaml:"sample_interval"`
		DigestInterval  string   `yaml:"digest_interval"`
		RawRetention    string   `yaml:"raw_retention"`
		DigestRetention string   `yaml:"digest_retention"`
		ReportWindow    string   `yaml:"report_window"`
		ISTWindow       string   `yaml:"ist_window"`
		Headroom        *float64 `yaml:"headroom"`
	}
	if err := node.Decode(&raw); err != nil {
		return err
	}
	for name, item := range map[string]struct {
		value string
		dest  *time.Duration
	}{
		"sample_interval":  {raw.SampleInterval, &p.SampleInterval},
		"digest_interval":  {raw.DigestInterval, &p.DigestInterval},
		"raw_retention":    {raw.RawRetention, &p.RawRetention},
		"digest_retention": {raw.DigestRetention, &p.DigestRetention},
		"report_window":    {raw.ReportWindow, &p.ReportWindow},
		"ist_window":       {raw.ISTWindow, &p.ISTWindow},
	} {
		if item.value == "" {
			continue
		}
		d, err := time.ParseDuration(item.value)
		if err != nil {
			return fmt.Errorf("policy.%s: %w", name, err)
		}
		*item.dest = d
	}
	if raw.Headroom != nil {
		p.Headroom = *raw.Headroom
	}
	return nil
}

type ApplyConfig struct {
	Enabled bool `yaml:"enabled"`
}

type ClusterConfig struct {
	ID    string       `yaml:"id"`
	Seeds []NodeConfig `yaml:"seeds,omitempty"`
	Nodes []NodeConfig `yaml:"nodes,omitempty"`
}

type NodeConfig struct {
	ID                string    `yaml:"id"`
	Role              string    `yaml:"role,omitempty"`
	Weight            int       `yaml:"weight,omitempty"`
	ManagedConfigPath string    `yaml:"managed_config_path,omitempty"`
	SQL               SQLConfig `yaml:"sql"`
	SSH               SSHConfig `yaml:"ssh"`
	ApplySQL          SQLConfig `yaml:"apply_sql,omitempty"`
	ApplySSH          SSHConfig `yaml:"apply_ssh,omitempty"`
}

type SQLConfig struct {
	Address  string `yaml:"address"`
	User     string `yaml:"user"`
	Password string `yaml:"password"`
	TLS      string `yaml:"tls,omitempty"`
}

type SSHConfig struct {
	Address        string `yaml:"address"`
	User           string `yaml:"user"`
	Password       string `yaml:"password,omitempty"`
	KeyPath        string `yaml:"key_path,omitempty"`
	KnownHostsPath string `yaml:"known_hosts_path,omitempty"`
}

func defaults() Config {
	return Config{
		SchemaVersion: 1,
		Policy: PolicyConfig{
			SampleInterval:  15 * time.Second,
			DigestInterval:  5 * time.Minute,
			RawRetention:    7 * 24 * time.Hour,
			DigestRetention: 90 * 24 * time.Hour,
			ReportWindow:    7 * 24 * time.Hour,
			ISTWindow:       2 * time.Hour,
			Headroom:        0.30,
		},
	}
}

func Example() Config {
	cfg := defaults()
	cfg.Storage = StorageConfig{
		SQLitePath:         "/var/lib/maricap/maricap.db",
		VictoriaMetricsURL: "http://127.0.0.1:8428",
	}
	node := NodeConfig{
		ID:                "db1",
		Role:              "both",
		Weight:            100,
		ManagedConfigPath: "/etc/my.cnf.d/z99-maricap.cnf",
		SQL: SQLConfig{
			Address:  "127.0.0.1:3306",
			User:     "maricap_observer",
			Password: "change-me",
		},
		SSH: SSHConfig{
			Address:        "127.0.0.1:22",
			User:           "maricap",
			KeyPath:        "/var/lib/maricap/.ssh/id_ed25519",
			KnownHostsPath: "/var/lib/maricap/.ssh/known_hosts",
		},
	}
	cfg.Clusters = []ClusterConfig{{ID: "production", Seeds: []NodeConfig{node}, Nodes: []NodeConfig{node}}}
	return cfg
}

func Load(path string) (Config, error) {
	info, err := os.Stat(path)
	if err != nil {
		return Config{}, fmt.Errorf("stat config: %w", err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return Config{}, fmt.Errorf("config %s must have permissions 0600", path)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read config: %w", err)
	}
	cfg := defaults()
	decoder := yaml.NewDecoder(bytes.NewReader(body))
	decoder.KnownFields(true)
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode config: %w", err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func (c Config) Validate() error {
	if c.SchemaVersion != 1 {
		return fmt.Errorf("unsupported schema_version %d", c.SchemaVersion)
	}
	if c.Storage.SQLitePath == "" {
		return fmt.Errorf("storage.sqlite_path is required")
	}
	if c.Storage.VictoriaMetricsURL == "" {
		return fmt.Errorf("storage.victoriametrics_url is required")
	}
	for name, duration := range map[string]time.Duration{
		"sample_interval": c.Policy.SampleInterval, "digest_interval": c.Policy.DigestInterval,
		"raw_retention": c.Policy.RawRetention, "digest_retention": c.Policy.DigestRetention,
		"report_window": c.Policy.ReportWindow, "ist_window": c.Policy.ISTWindow,
	} {
		if duration <= 0 {
			return fmt.Errorf("policy.%s must be positive", name)
		}
	}
	if c.Policy.Headroom <= 0 || c.Policy.Headroom >= 1 {
		return fmt.Errorf("policy.headroom must be between 0 and 1")
	}
	if len(c.Clusters) == 0 {
		return fmt.Errorf("at least one cluster is required")
	}
	clusterIDs := make(map[string]struct{}, len(c.Clusters))
	for _, cluster := range c.Clusters {
		if strings.TrimSpace(cluster.ID) == "" {
			return fmt.Errorf("cluster id is required")
		}
		if _, exists := clusterIDs[cluster.ID]; exists {
			return fmt.Errorf("duplicate cluster id %q", cluster.ID)
		}
		clusterIDs[cluster.ID] = struct{}{}
		if len(cluster.Seeds) == 0 && len(cluster.Nodes) == 0 {
			return fmt.Errorf("cluster %q requires a seed or node", cluster.ID)
		}
		for _, seed := range cluster.Seeds {
			if seed.ID == "" || seed.SQL.Address == "" || seed.SQL.User == "" {
				return fmt.Errorf("cluster %q seed requires id, SQL address and user", cluster.ID)
			}
		}
		nodeIDs := make(map[string]struct{}, len(cluster.Nodes))
		for _, node := range cluster.Nodes {
			if node.ID == "" {
				return fmt.Errorf("cluster %q has node without id", cluster.ID)
			}
			if _, exists := nodeIDs[node.ID]; exists {
				return fmt.Errorf("cluster %q has duplicate node %q", cluster.ID, node.ID)
			}
			nodeIDs[node.ID] = struct{}{}
			if node.Weight <= 0 {
				return fmt.Errorf("cluster %q node %q weight must be positive", cluster.ID, node.ID)
			}
			switch node.Role {
			case "read", "write", "both":
			default:
				return fmt.Errorf("cluster %q node %q has invalid role %q", cluster.ID, node.ID, node.Role)
			}
			if node.SQL.Address == "" || node.SQL.User == "" {
				return fmt.Errorf("cluster %q node %q requires SQL address and user", cluster.ID, node.ID)
			}
			if node.SSH.Address == "" || node.SSH.User == "" {
				return fmt.Errorf("cluster %q node %q requires SSH address and user", cluster.ID, node.ID)
			}
			if node.SSH.KnownHostsPath == "" {
				return fmt.Errorf("cluster %q node %q requires ssh.known_hosts_path", cluster.ID, node.ID)
			}
			if node.SSH.Password == "" && node.SSH.KeyPath == "" {
				return fmt.Errorf("cluster %q node %q requires SSH authentication", cluster.ID, node.ID)
			}
			if c.Apply.Enabled {
				if node.ManagedConfigPath == "" {
					return fmt.Errorf("cluster %q node %q requires managed_config_path when apply is enabled", cluster.ID, node.ID)
				}
				if node.ApplySQL.User == "" || node.ApplySQL.User == node.SQL.User {
					return fmt.Errorf("cluster %q node %q requires separate apply_sql user", cluster.ID, node.ID)
				}
				if node.ApplySSH.User == "" || node.ApplySSH.User == node.SSH.User {
					return fmt.Errorf("cluster %q node %q requires separate apply_ssh user", cluster.ID, node.ID)
				}
				if node.ApplySQL.Password == "" {
					return fmt.Errorf("cluster %q node %q requires apply_sql credentials", cluster.ID, node.ID)
				}
				if node.ApplySSH.Password == "" && node.ApplySSH.KeyPath == "" {
					return fmt.Errorf("cluster %q node %q requires apply_ssh credentials", cluster.ID, node.ID)
				}
			}
		}
	}
	return nil
}

func (c Config) Redacted() Config {
	out := c
	out.Storage.Password = redact(out.Storage.Password)
	out.Storage.BearerToken = redact(out.Storage.BearerToken)
	out.Clusters = append([]ClusterConfig(nil), c.Clusters...)
	for i := range out.Clusters {
		out.Clusters[i].Seeds = redactNodes(c.Clusters[i].Seeds)
		out.Clusters[i].Nodes = redactNodes(c.Clusters[i].Nodes)
	}
	return out
}

func redactNodes(nodes []NodeConfig) []NodeConfig {
	out := append([]NodeConfig(nil), nodes...)
	for i := range out {
		out[i].SQL.Password = redact(out[i].SQL.Password)
		out[i].SSH.Password = redact(out[i].SSH.Password)
		out[i].ApplySQL.Password = redact(out[i].ApplySQL.Password)
		out[i].ApplySSH.Password = redact(out[i].ApplySSH.Password)
	}
	return out
}

func redact(value string) string {
	if value == "" {
		return ""
	}
	return redactedValue
}

func (c Config) String() string {
	b, err := yaml.Marshal(c.Redacted())
	if err != nil {
		return "<invalid config>"
	}
	return string(b)
}
