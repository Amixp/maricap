package controller

import (
	"context"
	"sync"
	"time"

	"github.com/amixp/maricap/internal/model"
)

type Sampler interface {
	ClusterID() string
	NodeID() string
	Sample(context.Context) ([]model.MetricSample, error)
}

type Sink interface {
	Ingest(context.Context, []model.MetricSample) error
}

type CycleResult struct {
	StartedAt    time.Time         `json:"started_at"`
	CompletedAt  time.Time         `json:"completed_at"`
	Samples      int               `json:"samples"`
	NodeErrors   map[string]string `json:"node_errors,omitempty"`
	StorageError string            `json:"storage_error,omitempty"`
}

type Status struct {
	Healthy          bool        `json:"healthy"`
	RemoteWriteError string      `json:"remote_write_error,omitempty"`
	LastCycle        CycleResult `json:"last_cycle"`
}

type Controller struct {
	samplers []Sampler
	sink     Sink
	now      func() time.Time
	mu       sync.RWMutex
	status   Status
}

func New(samplers []Sampler, sink Sink, now func() time.Time) *Controller {
	return &Controller{samplers: samplers, sink: sink, now: now}
}

func (c *Controller) CollectOnce(ctx context.Context) CycleResult {
	result := CycleResult{StartedAt: c.now().UTC(), NodeErrors: make(map[string]string)}
	type nodeResult struct {
		index   int
		cluster string
		node    string
		samples []model.MetricSample
		err     error
	}
	results := make(chan nodeResult, len(c.samplers))
	var group sync.WaitGroup
	for index, sampler := range c.samplers {
		group.Add(1)
		go func(index int, sampler Sampler) {
			defer group.Done()
			samples, err := sampler.Sample(ctx)
			results <- nodeResult{index: index, cluster: sampler.ClusterID(), node: sampler.NodeID(), samples: samples, err: err}
		}(index, sampler)
	}
	group.Wait()
	close(results)
	ordered := make([][]model.MetricSample, len(c.samplers))
	health := make([]model.MetricSample, len(c.samplers))
	for item := range results {
		if item.err != nil {
			result.NodeErrors[item.node] = item.err.Error()
		}
		ordered[item.index] = item.samples
		up := 1.0
		if item.err != nil {
			up = 0
		}
		health[item.index] = model.MetricSample{
			Cluster: item.cluster, Node: item.node, Name: "maricap_controller_node_up", Value: up,
		}
	}
	var samples []model.MetricSample
	for _, group := range ordered {
		samples = append(samples, group...)
	}
	result.Samples = len(samples)
	result.CompletedAt = c.now().UTC()
	for index := range health {
		health[index].Timestamp = result.CompletedAt
	}
	samples = append(samples, health...)
	if len(samples) > 0 {
		if err := c.sink.Ingest(ctx, samples); err != nil {
			result.StorageError = err.Error()
		}
	}
	c.mu.Lock()
	c.status = Status{
		Healthy:   len(result.NodeErrors) == 0 && result.StorageError == "" && len(c.samplers) > 0,
		LastCycle: result,
	}
	c.mu.Unlock()
	return result
}

func (c *Controller) Status() Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.status
}

func (c *Controller) Run(ctx context.Context, interval time.Duration) error {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	c.CollectOnce(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			c.CollectOnce(ctx)
		}
	}
}
