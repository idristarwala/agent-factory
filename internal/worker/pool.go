package worker

import (
	"context"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
)

type Pool struct {
	Factory     *engine.Factory
	Concurrency int
	stop        chan struct{}
	wg          sync.WaitGroup
}

func New(f *engine.Factory, concurrency int) *Pool {
	if concurrency < 1 {
		concurrency = 1
	}
	return &Pool{Factory: f, Concurrency: concurrency, stop: make(chan struct{})}
}

func (p *Pool) Start(ctx context.Context) {
	for i := 0; i < p.Concurrency; i++ {
		p.wg.Add(1)
		go p.loop(ctx, i)
	}
}

func (p *Pool) Stop() {
	close(p.stop)
	p.wg.Wait()
}

func (p *Pool) loop(ctx context.Context, n int) {
	defer p.wg.Done()
	id := "worker-" + itoa(n)
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.stop:
			return
		default:
		}
		item, err := p.Factory.ClaimWork(id, 30)
		if err != nil || item == nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		_, err = p.Factory.AdvanceCase(item.CaseID)
		if err != nil {
			_ = p.Factory.FailWork(item.ID, item.FencingToken)
			continue
		}
		_, _ = p.Factory.CompleteWork(item.ID, item.FencingToken, map[string]any{"case_id": item.CaseID})
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
