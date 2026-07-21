package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/amixp/maricap/internal/collector/host"
	mysqlcollector "github.com/amixp/maricap/internal/collector/mysql"
	"github.com/amixp/maricap/internal/config"
	"github.com/amixp/maricap/internal/controller"
	"github.com/amixp/maricap/internal/model"
	"github.com/amixp/maricap/internal/pipeline"
	storepkg "github.com/amixp/maricap/internal/storage/sqlite"
	"github.com/amixp/maricap/internal/storage/vm"
	driver "github.com/go-sql-driver/mysql"
)

type Runtime struct {
	Config     config.Config
	Store      *storepkg.Store
	Controller *controller.Controller
	Pipeline   *pipeline.Pipeline
	VM         rangeClient
	now        func() time.Time
	digests    []digestBinding
	closers    []func() error
}

type rangeClient interface {
	QueryRange(context.Context, string, string, time.Time, time.Time, time.Duration) ([]model.MetricSample, error)
}

type digestSource interface {
	CollectDigests(context.Context, int) ([]mysqlcollector.Digest, error)
}

type digestBinding struct {
	cluster string
	node    string
	source  digestSource
}

func Open(cfg config.Config) (*Runtime, error) {
	store, err := storepkg.Open(cfg.Storage.SQLitePath)
	if err != nil {
		return nil, err
	}
	runtime := &Runtime{Config: cfg, Store: store, now: time.Now, closers: []func() error{store.Close}}
	cleanup := func(err error) (*Runtime, error) {
		_ = runtime.Close()
		return nil, err
	}
	vmClient, err := vm.New(vm.Options{
		BaseURL: cfg.Storage.VictoriaMetricsURL, Username: cfg.Storage.Username,
		Password: cfg.Storage.Password, BearerToken: cfg.Storage.BearerToken,
		HTTPClient: &http.Client{Timeout: 15 * time.Second},
	})
	if err != nil {
		return cleanup(err)
	}
	runtime.VM = vmClient
	runtime.Pipeline = pipeline.New(store, vmClient, 1000)
	var samplers []controller.Sampler
	for _, cluster := range cfg.Clusters {
		for _, node := range cluster.Nodes {
			database, err := OpenDatabase(node.SQL)
			if err != nil {
				return cleanup(fmt.Errorf("node %s SQL setup: %w", node.ID, err))
			}
			runtime.closers = append(runtime.closers, database.Close)
			sshRunner, err := host.NewSSHRunner(host.SSHOptions{
				Address: node.SSH.Address, User: node.SSH.User, Password: node.SSH.Password,
				PrivateKeyPath: node.SSH.KeyPath, KnownHostsPath: node.SSH.KnownHostsPath,
				Timeout: 10 * time.Second,
			})
			if err != nil {
				return cleanup(fmt.Errorf("node %s SSH setup: %w", node.ID, err))
			}
			runtime.closers = append(runtime.closers, sshRunner.Close)
			mysqlSource := mysqlcollector.New(database, node.ID, time.Now)
			runtime.digests = append(runtime.digests, digestBinding{cluster: cluster.ID, node: node.ID, source: mysqlSource})
			hostSource := host.NewCollector(sshRunner, node.ID, time.Now)
			samplers = append(samplers, controller.NewNodeSampler(cluster.ID, node.ID, node.Role, mysqlSource, hostSource))
		}
	}
	runtime.Controller = controller.New(samplers, runtime.Pipeline, time.Now)
	return runtime, nil
}

func OpenDatabase(options config.SQLConfig) (*sql.DB, error) {
	driverConfig := driver.Config{
		Net: "tcp", Addr: options.Address, User: options.User, Passwd: options.Password,
		Timeout: 10 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second,
		TLSConfig: options.TLS,
	}
	dsn := driverConfig.FormatDSN()
	database, err := sql.Open("mysql", dsn)
	if err != nil {
		return nil, err
	}
	database.SetMaxOpenConns(2)
	database.SetMaxIdleConns(1)
	database.SetConnMaxLifetime(5 * time.Minute)
	return database, nil
}

func (r *Runtime) Run(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		r.runMaintenance(runCtx)
	}()
	err := r.Controller.Run(runCtx, r.Config.Policy.SampleInterval)
	cancel()
	<-done
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (r *Runtime) collectDigests(ctx context.Context) error {
	var result error
	hour := r.now().UTC().Truncate(time.Hour)
	for _, binding := range r.digests {
		items, err := binding.source.CollectDigests(ctx, 100)
		if err != nil {
			result = errors.Join(result, fmt.Errorf("node %s digests: %w", binding.node, err))
			continue
		}
		for _, item := range items {
			if err := r.Store.UpsertDigest(ctx, model.DigestAggregate{
				Hour: hour, Cluster: binding.cluster, Node: binding.node,
				Digest: item.Digest, DigestText: item.DigestText, Count: item.Count,
				TimerWait: item.TimerWait, LockTime: item.LockTime, RowsExamined: item.RowsExamined,
				DiskTempTables: item.DiskTempTables, NoIndexUsed: item.NoIndexUsed,
			}); err != nil {
				result = errors.Join(result, fmt.Errorf("store node %s digest: %w", binding.node, err))
			}
		}
	}
	return result
}

func (r *Runtime) runMaintenance(ctx context.Context) {
	digestInterval := r.Config.Policy.DigestInterval
	if digestInterval <= 0 {
		digestInterval = 5 * time.Minute
	}
	digestTicker := time.NewTicker(digestInterval)
	retentionTicker := time.NewTicker(time.Hour)
	defer digestTicker.Stop()
	defer retentionTicker.Stop()
	_ = r.collectDigests(ctx)
	r.prune(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case <-digestTicker.C:
			_ = r.collectDigests(ctx)
		case <-retentionTicker.C:
			r.prune(ctx)
		}
	}
}

func (r *Runtime) prune(ctx context.Context) {
	now := r.now().UTC()
	if r.Config.Policy.RawRetention > 0 {
		_, _ = r.Store.PruneSamples(ctx, now.Add(-r.Config.Policy.RawRetention))
	}
	if r.Config.Policy.DigestRetention > 0 {
		_, _ = r.Store.PruneDigests(ctx, now.Add(-r.Config.Policy.DigestRetention))
	}
}

func (r *Runtime) Status() controller.Status {
	status := r.Controller.Status()
	if err := r.Pipeline.LastRemoteError(); err != nil {
		status.Healthy = false
		status.RemoteWriteError = err.Error()
	}
	return status
}

func (r *Runtime) QueryRange(ctx context.Context, cluster, name string, from, to time.Time, step time.Duration) ([]model.MetricSample, string, error) {
	remote, remoteErr := r.VM.QueryRange(ctx, cluster, name, from, to, step)
	local, localErr := r.Store.QuerySamples(ctx, cluster, name, from, to)
	if remoteErr != nil {
		if localErr != nil {
			return nil, "", fmt.Errorf("VictoriaMetrics: %v; SQLite fallback: %w", remoteErr, localErr)
		}
		return local, "sqlite", nil
	}
	if localErr != nil || len(local) == 0 {
		return remote, "victoriametrics", nil
	}
	if len(remote) == 0 {
		return local, "sqlite", nil
	}
	merged := mergeSamples(local, remote)
	if len(merged) == len(remote) {
		return remote, "victoriametrics", nil
	}
	return merged, "mixed", nil
}

func mergeSamples(local, remote []model.MetricSample) []model.MetricSample {
	merged := make(map[string]model.MetricSample, len(local)+len(remote))
	for _, sample := range local {
		merged[sampleIdentity(sample)] = sample
	}
	// Prefer VictoriaMetrics for duplicate points because it is the long-term
	// source and may contain a later replay of the same timestamp.
	for _, sample := range remote {
		merged[sampleIdentity(sample)] = sample
	}
	result := make([]model.MetricSample, 0, len(merged))
	for _, sample := range merged {
		result = append(result, sample)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Timestamp.Equal(result[j].Timestamp) {
			if result[i].Node == result[j].Node {
				return sampleIdentity(result[i]) < sampleIdentity(result[j])
			}
			return result[i].Node < result[j].Node
		}
		return result[i].Timestamp.Before(result[j].Timestamp)
	})
	return result
}

func sampleIdentity(sample model.MetricSample) string {
	labels := []byte("{}")
	if len(sample.Labels) > 0 {
		labels, _ = json.Marshal(sample.Labels)
	}
	return fmt.Sprintf("%d\x00%s\x00%s", sample.Timestamp.UTC().UnixMilli(), sample.Node, labels)
}

func (r *Runtime) Close() error {
	var result error
	for index := len(r.closers) - 1; index >= 0; index-- {
		if err := r.closers[index](); err != nil {
			result = errors.Join(result, err)
		}
	}
	r.closers = nil
	return result
}
