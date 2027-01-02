package worker

import (
	"context"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/obs"
)

type Pool struct {
	Factory     *engine.Factory
	Concurrency int
	Lease       time.Duration
	Heartbeat   time.Duration
	stop        chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup
}

func New(f *engine.Factory, concurrency int) *Pool {
	if concurrency < 1 {
		concurrency = 1
	}
	lease := 30 * time.Second
	if v := os.Getenv("AGENT_FACTORY_LEASE_SECONDS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			lease = time.Duration(n) * time.Second
		}
	}
	heartbeat := lease / 3
	if heartbeat < 50*time.Millisecond {
		heartbeat = 50 * time.Millisecond
	}
	if v := os.Getenv("AGENT_FACTORY_HEARTBEAT"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			heartbeat = d
		}
	}
	return &Pool{Factory: f, Concurrency: concurrency, Lease: lease, Heartbeat: heartbeat, stop: make(chan struct{})}
}

func (p *Pool) Start(ctx context.Context) {
	for i := 0; i < p.Concurrency; i++ {
		p.wg.Add(1)
		go p.loop(ctx, i)
	}
}

func (p *Pool) Stop() {
	p.stopOnce.Do(func() { close(p.stop) })
	p.wg.Wait()
}

func (p *Pool) loop(ctx context.Context, n int) {
	defer p.wg.Done()
	id := "worker-" + itoa(n)
	leaseSeconds := p.Lease.Seconds()
	if leaseSeconds <= 0 {
		leaseSeconds = 30
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-p.stop:
			return
		default:
		}
		item, err := p.Factory.ClaimWork(id, leaseSeconds)
		if err != nil {
			slog.Error("claim work failed", "worker_id", id, "err", err)
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if item == nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		jobCtx, cancelJob := context.WithCancel(ctx)
		jobCtx = obs.WithWork(jobCtx, item.ID, item.CaseID)
		if c, getErr := p.Factory.CaseTraceContext(item.CaseID); getErr == nil {
			jobCtx = c
			jobCtx = obs.WithWork(jobCtx, item.ID, item.CaseID)
		}
		jobCtx, span := p.startWork(jobCtx, item)
		p.Factory.NoteClaim(item.CaseID, item.ID)
		p.Factory.BindWorkContext(item.CaseID, jobCtx)
		stopHB := make(chan struct{})
		var hb sync.WaitGroup
		hb.Add(1)
		go func(workID, token string) {
			defer hb.Done()
			ticker := time.NewTicker(p.Heartbeat)
			defer ticker.Stop()
			for {
				select {
				case <-stopHB:
					return
				case <-jobCtx.Done():
					return
				case <-ticker.C:
					ok, err := p.Factory.RenewLease(workID, token, leaseSeconds)
					if err != nil {
						slog.Error("renew lease failed", "work_id", workID, "err", err)
					}
					if err != nil || !ok {
						cancelJob()
						return
					}
				}
			}
		}(item.ID, item.FencingToken)
		_, err = p.Factory.AdvanceCaseFenced(item.CaseID, item.ID, item.FencingToken)
		close(stopHB)
		hb.Wait()
		span.FailErr(err)
		span.End()
		p.Factory.UnbindWorkContext(item.CaseID)
		cancelJob()
		if err != nil {
			slog.Error("advance case failed", "case_id", item.CaseID, "work_id", item.ID, "err", err)
			_ = p.Factory.FailWork(item.ID, item.FencingToken)
			continue
		}
		if _, err := p.Factory.CompleteWork(item.ID, item.FencingToken, map[string]any{"case_id": item.CaseID}); err != nil {
			slog.Error("complete work failed", "work_id", item.ID, "err", err)
		}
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
