package pipeline

import (
	"context"
	"sync"

	"github.com/amixp/maricap/internal/model"
)

type LocalStore interface {
	AppendSamples(context.Context, []model.MetricSample) error
	PendingSamples(context.Context, int) ([]model.MetricSample, error)
	AckSamples(context.Context, []int64) error
}

type RemoteWriter interface {
	Push(context.Context, []model.MetricSample) error
}

type Pipeline struct {
	store     LocalStore
	remote    RemoteWriter
	batchSize int
	mu        sync.RWMutex
	lastError error
}

func New(store LocalStore, remote RemoteWriter, batchSize int) *Pipeline {
	if batchSize <= 0 {
		batchSize = 1000
	}
	return &Pipeline{store: store, remote: remote, batchSize: batchSize}
}

func (p *Pipeline) Ingest(ctx context.Context, samples []model.MetricSample) error {
	if err := p.store.AppendSamples(ctx, samples); err != nil {
		return err
	}
	if _, err := p.Flush(ctx); err != nil {
		p.setRemoteError(err)
		return nil
	}
	p.setRemoteError(nil)
	return nil
}

func (p *Pipeline) Flush(ctx context.Context) (int, error) {
	const maxReplayBatches = 10
	total := 0
	for batch := 0; batch < maxReplayBatches; batch++ {
		samples, err := p.store.PendingSamples(ctx, p.batchSize)
		if err != nil || len(samples) == 0 {
			return total, err
		}
		if err := p.remote.Push(ctx, samples); err != nil {
			return total, err
		}
		ids := make([]int64, len(samples))
		for i := range samples {
			ids[i] = samples[i].ID
		}
		if err := p.store.AckSamples(ctx, ids); err != nil {
			return total, err
		}
		total += len(samples)
		if len(samples) < p.batchSize {
			return total, nil
		}
	}
	return total, nil
}

func (p *Pipeline) LastRemoteError() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.lastError
}

func (p *Pipeline) setRemoteError(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.lastError = err
}
