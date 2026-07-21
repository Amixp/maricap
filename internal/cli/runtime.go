package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/amixp/maricap/internal/app"
	"github.com/amixp/maricap/internal/change"
	"github.com/amixp/maricap/internal/collector/host"
	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/report"
	"github.com/amixp/maricap/internal/topology"
	"github.com/spf13/cobra"
)

func newDiscoverCommand(configPath *string) *cobra.Command {
	var clusterID string
	cmd := &cobra.Command{
		Use:   "discover",
		Short: commandDescription("discover"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, cluster, err := loadCluster(*configPath, clusterID)
			if err != nil {
				return err
			}
			nodes := cluster.Nodes
			if len(nodes) == 0 {
				nodes = cluster.Seeds
			}
			views := make([]topology.NodeView, 0, len(nodes))
			discoveredByAddress := make(map[string]topology.DiscoveredNode, len(nodes))
			configured := append(append([]config.NodeConfig(nil), cluster.Nodes...), cluster.Seeds...)
			for _, node := range nodes {
				database, err := app.OpenDatabase(node.SQL)
				if err != nil {
					return WithExitCode(ExitConnectivity, fmt.Errorf("node %s SQL setup: %w", node.ID, err))
				}
				snapshot, collectErr := mysqlcollector.New(database, node.ID, time.Now).Collect(cmd.Context())
				_ = database.Close()
				if collectErr != nil {
					return WithExitCode(ExitConnectivity, fmt.Errorf("node %s discovery: %w", node.ID, collectErr))
				}
				views = append(views, snapshot.Topology)
				for _, candidate := range topology.Candidates(configured, snapshot.IncomingAddresses, snapshot.Topology.ClusterUUID) {
					discoveredByAddress[candidate.SQLAddress] = candidate
				}
				if _, exists := discoveredByAddress[node.SQL.Address]; !exists {
					discoveredByAddress[node.SQL.Address] = topology.DiscoveredNode{
						ID: node.ID, SQLAddress: node.SQL.Address, UUID: snapshot.Topology.ClusterUUID,
					}
				}
			}
			discovered := make([]topology.DiscoveredNode, 0, len(discoveredByAddress))
			for _, candidate := range discoveredByAddress {
				discovered = append(discovered, candidate)
			}
			return writeJSON(cmd, struct {
				Cluster  topology.Cluster      `json:"cluster"`
				Health   topology.HealthResult `json:"health"`
				Topology []topology.NodeView   `json:"topology"`
			}{topology.Merge(cluster, discovered), topology.Health(views), views})
		},
	}
	cmd.Flags().StringVar(&clusterID, "cluster", "", "ID кластера (по умолчанию первый)")
	return cmd
}

func newServeCommand(configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: commandDescription("serve"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(*configPath)
			if err != nil {
				return err
			}
			runtime, err := app.Open(cfg)
			if err != nil {
				return WithExitCode(ExitRuntime, err)
			}
			defer runtime.Close()
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			return runtime.Run(ctx)
		},
	}
}

func newStatusCommand(configPath *string) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: commandDescription("status"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(*configPath)
			if err != nil {
				return err
			}
			runtime, err := app.Open(cfg)
			if err != nil {
				return WithExitCode(ExitRuntime, err)
			}
			defer runtime.Close()
			runtime.Controller.CollectOnce(cmd.Context())
			status := runtime.Status()
			if err := writeJSON(cmd, status); err != nil {
				return err
			}
			if !status.Healthy {
				return WithExitCode(ExitConnectivity, errors.New("один или несколько источников недоступны"))
			}
			return nil
		},
	}
}

func newReportCommand(configPath *string) *cobra.Command {
	var clusterID, format string
	var window time.Duration
	cmd := &cobra.Command{
		Use:   "report",
		Short: commandDescription("report"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, cluster, err := loadCluster(*configPath, clusterID)
			if err != nil {
				return err
			}
			if window <= 0 {
				window = cfg.Policy.ReportWindow
			}
			runtime, err := app.Open(cfg)
			if err != nil {
				return WithExitCode(ExitRuntime, err)
			}
			defer runtime.Close()
			to := time.Now().UTC()
			value, err := (report.Builder{Source: runtime, Digests: runtime.Store}).Build(cmd.Context(), cfg, cluster, to.Add(-window), to)
			if err != nil {
				return WithExitCode(ExitEvidence, err)
			}
			switch format {
			case "text":
				return report.RenderText(cmd.OutOrStdout(), value)
			case "json":
				return report.RenderJSON(cmd.OutOrStdout(), value)
			default:
				return WithExitCode(ExitConfiguration, fmt.Errorf("unsupported format %q", format))
			}
		},
	}
	cmd.Flags().StringVar(&clusterID, "cluster", "", "ID кластера")
	cmd.Flags().StringVar(&format, "format", "text", "формат: text или json")
	cmd.Flags().DurationVar(&window, "window", 0, "окно анализа (по умолчанию policy.report_window)")
	return cmd
}

func newPlanCommand(configPath *string) *cobra.Command {
	var clusterID, output string
	var window time.Duration
	cmd := &cobra.Command{
		Use:   "plan",
		Short: commandDescription("plan"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, cluster, err := loadCluster(*configPath, clusterID)
			if err != nil {
				return err
			}
			if window <= 0 {
				window = cfg.Policy.ReportWindow
			}
			runtime, err := app.Open(cfg)
			if err != nil {
				return WithExitCode(ExitRuntime, err)
			}
			defer runtime.Close()
			to := time.Now().UTC()
			reportValue, err := (report.Builder{Source: runtime, Digests: runtime.Store}).Build(cmd.Context(), cfg, cluster, to.Add(-window), to)
			if err != nil {
				return WithExitCode(ExitEvidence, err)
			}
			nodes, clusterUUID, err := inspectPlanNodes(cmd.Context(), cluster)
			if err != nil {
				return WithExitCode(ExitConnectivity, err)
			}
			plan, err := change.BuildPlan(change.BuildInput{
				CreatedAt: to, ClusterID: cluster.ID, ClusterUUID: clusterUUID,
				Evidence: reportValue.Evidence, Nodes: nodes, Findings: reportValue.Findings,
			})
			if err != nil {
				return WithExitCode(ExitEvidence, err)
			}
			if err := change.SavePlan(output, plan); err != nil {
				return WithExitCode(ExitStalePlan, err)
			}
			if err := writeJSON(cmd, plan); err != nil {
				return err
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&clusterID, "cluster", "", "ID кластера")
	cmd.Flags().StringVarP(&output, "output", "o", "maricap-plan.json", "путь к неизменяемому плану")
	cmd.Flags().DurationVar(&window, "window", 0, "окно анализа")
	return cmd
}

func newApplyCommand(configPath *string) *cobra.Command {
	var planPath, confirmation, journalPath string
	cmd := &cobra.Command{
		Use:   "apply",
		Short: commandDescription("apply"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(*configPath)
			if err != nil {
				return err
			}
			if !cfg.Apply.Enabled {
				return WithExitCode(ExitApply, errors.New("apply.enabled=false"))
			}
			plan, err := change.LoadPlan(planPath)
			if err != nil {
				return WithExitCode(ExitStalePlan, err)
			}
			cluster, err := selectCluster(cfg, plan.ClusterID)
			if err != nil {
				return WithExitCode(ExitConfiguration, err)
			}
			targets, closeTargets, err := openApplyTargets(cluster, plan.ClusterUUID)
			if err != nil {
				return WithExitCode(ExitConnectivity, err)
			}
			defer closeTargets()
			if journalPath == "" {
				journalPath = planPath + ".journal.json"
			}
			result, applyErr := change.ApplyWithRecorder(cmd.Context(), plan, confirmation, targets, func(state change.ApplyResult) error {
				return change.SaveJournal(journalPath, change.Journal{
					SchemaVersion: 1, RecordedAt: time.Now().UTC(), Plan: plan, Result: state,
				})
			})
			if err := writeJSON(cmd, result); err != nil {
				return err
			}
			if applyErr != nil {
				return WithExitCode(ExitApply, applyErr)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&planPath, "plan", "maricap-plan.json", "путь к плану")
	cmd.Flags().StringVar(&confirmation, "confirm", "", "точный plan_id")
	cmd.Flags().StringVar(&journalPath, "journal", "", "путь к журналу применения")
	return cmd
}

func newRollbackCommand(configPath *string) *cobra.Command {
	var journalPath, confirmation string
	cmd := &cobra.Command{
		Use:   "rollback",
		Short: commandDescription("rollback"),
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := loadConfig(*configPath)
			if err != nil {
				return err
			}
			if !cfg.Apply.Enabled {
				return WithExitCode(ExitApply, errors.New("apply.enabled=false"))
			}
			journal, err := change.LoadJournal(journalPath)
			if err != nil {
				return WithExitCode(ExitStalePlan, err)
			}
			cluster, err := selectCluster(cfg, journal.Plan.ClusterID)
			if err != nil {
				return WithExitCode(ExitConfiguration, err)
			}
			targets, closeTargets, err := openApplyTargets(cluster, journal.Plan.ClusterUUID)
			if err != nil {
				return WithExitCode(ExitConnectivity, err)
			}
			defer closeTargets()
			result, rollbackErr := change.RollbackWithRecorder(cmd.Context(), journal.Plan, journal.Result, confirmation, targets, func(state change.ApplyResult) error {
				journal.RecordedAt, journal.Result = time.Now().UTC(), state
				return change.SaveJournal(journalPath, journal)
			})
			journal.RecordedAt, journal.Result = time.Now().UTC(), result
			if err := change.SaveJournal(journalPath, journal); err != nil {
				return WithExitCode(ExitApply, err)
			}
			if err := writeJSON(cmd, result); err != nil {
				return err
			}
			if rollbackErr != nil {
				return WithExitCode(ExitApply, rollbackErr)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&journalPath, "journal", "maricap-plan.json.journal.json", "журнал успешного применения")
	cmd.Flags().StringVar(&confirmation, "confirm", "", "точный plan_id")
	return cmd
}

func loadConfig(path string) (config.Config, error) {
	cfg, err := config.Load(path)
	if err != nil {
		return config.Config{}, WithExitCode(ExitConfiguration, err)
	}
	return cfg, nil
}

func loadCluster(path, id string) (config.Config, config.ClusterConfig, error) {
	cfg, err := loadConfig(path)
	if err != nil {
		return config.Config{}, config.ClusterConfig{}, err
	}
	cluster, err := selectCluster(cfg, id)
	if err != nil {
		return config.Config{}, config.ClusterConfig{}, WithExitCode(ExitConfiguration, err)
	}
	return cfg, cluster, nil
}

func selectCluster(cfg config.Config, id string) (config.ClusterConfig, error) {
	if id == "" && len(cfg.Clusters) > 0 {
		return cfg.Clusters[0], nil
	}
	for _, cluster := range cfg.Clusters {
		if cluster.ID == id {
			return cluster, nil
		}
	}
	return config.ClusterConfig{}, fmt.Errorf("cluster %q not found", id)
}

func inspectPlanNodes(ctx context.Context, cluster config.ClusterConfig) ([]change.NodeInput, string, error) {
	inputs := make([]change.NodeInput, 0, len(cluster.Nodes))
	views := make([]topology.NodeView, 0, len(cluster.Nodes))
	clusterUUID := ""
	for _, node := range cluster.Nodes {
		database, err := app.OpenDatabase(node.SQL)
		if err != nil {
			return nil, "", err
		}
		runner, err := openSSH(node.SSH)
		if err != nil {
			_ = database.Close()
			return nil, "", err
		}
		snapshot, err := mysqlcollector.New(database, node.ID, time.Now).Collect(ctx)
		if err != nil {
			_ = runner.Close()
			_ = database.Close()
			return nil, "", fmt.Errorf("node %s: %w", node.ID, err)
		}
		target, err := change.NewRemoteTarget(node.ID, snapshot.Topology.ClusterUUID, database, runner)
		if err != nil {
			_ = runner.Close()
			_ = database.Close()
			return nil, "", err
		}
		fingerprint, err := target.Fingerprint(ctx, node.ManagedConfigPath)
		managedBefore, managedErr := target.ReadManagedValues(ctx, node.ManagedConfigPath)
		verifiedFingerprint, verifyErr := target.Fingerprint(ctx, node.ManagedConfigPath)
		_ = runner.Close()
		_ = database.Close()
		if err != nil {
			return nil, "", fmt.Errorf("node %s: %w", node.ID, err)
		}
		if managedErr != nil {
			return nil, "", fmt.Errorf("node %s: %w", node.ID, managedErr)
		}
		if verifyErr != nil {
			return nil, "", fmt.Errorf("node %s: %w", node.ID, verifyErr)
		}
		if fingerprint != verifiedFingerprint {
			return nil, "", fmt.Errorf("node %s managed config changed while plan was built", node.ID)
		}
		if clusterUUID == "" {
			clusterUUID = snapshot.Topology.ClusterUUID
		}
		views = append(views, snapshot.Topology)
		inputs = append(inputs, change.NodeInput{
			ID: node.ID, ManagedConfigPath: node.ManagedConfigPath,
			ConfigFingerprint: fingerprint, ManagedBefore: managedBefore, Current: snapshot.Variables,
		})
	}
	if health := topology.Health(views); !health.Healthy {
		return nil, "", fmt.Errorf("cluster is not healthy: %v", health.Reasons)
	}
	return inputs, clusterUUID, nil
}

func openApplyTargets(cluster config.ClusterConfig, clusterUUID string) ([]change.Target, func(), error) {
	var targets []change.Target
	var closers []func() error
	closeAll := func() {
		for index := len(closers) - 1; index >= 0; index-- {
			_ = closers[index]()
		}
	}
	for _, node := range cluster.Nodes {
		sqlOptions := node.ApplySQL
		if sqlOptions.Address == "" {
			sqlOptions.Address = node.SQL.Address
		}
		if sqlOptions.TLS == "" {
			sqlOptions.TLS = node.SQL.TLS
		}
		sshOptions := node.ApplySSH
		if sshOptions.Address == "" {
			sshOptions.Address = node.SSH.Address
		}
		if sshOptions.KnownHostsPath == "" {
			sshOptions.KnownHostsPath = node.SSH.KnownHostsPath
		}
		database, err := app.OpenDatabase(sqlOptions)
		if err != nil {
			closeAll()
			return nil, func() {}, fmt.Errorf("node %s apply SQL: %w", node.ID, err)
		}
		closers = append(closers, database.Close)
		runner, err := openSSH(sshOptions)
		if err != nil {
			closeAll()
			return nil, func() {}, fmt.Errorf("node %s apply SSH: %w", node.ID, err)
		}
		closers = append(closers, runner.Close)
		target, err := change.NewRemoteTarget(node.ID, clusterUUID, database, runner, len(cluster.Nodes))
		if err != nil {
			closeAll()
			return nil, func() {}, err
		}
		targets = append(targets, target)
	}
	return targets, closeAll, nil
}

func openSSH(options config.SSHConfig) (*host.SSHRunner, error) {
	return host.NewSSHRunner(host.SSHOptions{
		Address: options.Address, User: options.User, Password: options.Password,
		PrivateKeyPath: options.KeyPath, KnownHostsPath: options.KnownHostsPath,
		Timeout: 10 * time.Second,
	})
}

func writeJSON(cmd *cobra.Command, value any) error {
	encoder := json.NewEncoder(cmd.OutOrStdout())
	encoder.SetIndent("", "  ")
	encoder.SetEscapeHTML(false)
	return encoder.Encode(value)
}
