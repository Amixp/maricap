package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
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
	VM         *vm.Client
	closers    []func() error
}

func Open(cfg config.Config) (*Runtime, error) {
	store, err := storepkg.Open(cfg.Storage.SQLitePath)
	if err != nil {
		return nil, err
	}
	runtime := &Runtime{Config: cfg, Store: store, closers: []func() error{store.Close}}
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
			database, err := openDatabase(node.SQL)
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
			hostSource := host.NewCollector(sshRunner, node.ID, time.Now)
			samplers = append(samplers, controller.NewNodeSampler(cluster.ID, node.ID, node.Role, mysqlSource, hostSource))
		}
	}
	runtime.Controller = controller.New(samplers, runtime.Pipeline, time.Now)
	return runtime, nil
}

func openDatabase(options config.SQLConfig) (*sql.DB, error) {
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
	err := r.Controller.Run(ctx, r.Config.Policy.SampleInterval)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (r *Runtime) Status() controller.Status { return r.Controller.Status() }

func (r *Runtime) QueryRange(ctx context.Context, cluster, name string, from, to time.Time, step time.Duration) ([]model.MetricSample, string, error) {
	samples, err := r.VM.QueryRange(ctx, cluster, name, from, to, step)
	if err == nil {
		return samples, "victoriametrics", nil
	}
	fallback, fallbackErr := r.Store.QuerySamples(ctx, cluster, name, from, to)
	if fallbackErr != nil {
		return nil, "", fmt.Errorf("VictoriaMetrics: %v; SQLite fallback: %w", err, fallbackErr)
	}
	return fallback, "sqlite", nil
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
