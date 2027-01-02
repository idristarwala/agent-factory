package worker

import (
	"context"
	"log/slog"
	"os"
	"runtime/debug"
	"strconv"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

type Pool struct {
	Factory     *engine.Factory
	Concurrency int
	Lease       time.Duration
	Heartbeat   time.Duration
	stop        chan struct{}
	stopOnce    sync.Once
	wg          sync.WaitGroup
	advance     func(f *engine.Factory, caseID, workID, token string) (model.Case, error)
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
	return &Pool{
		Factory: f, Concurrency: concurrency, Lease: lease, Heartbeat: heartbeat, stop: make(chan struct{}),
		advance: func(fac *engine.Factory, caseID, workID, token string) (model.Case, error) {
			return fac.AdvanceCaseFenced(caseID, workID, token)
		},
	}
}

func (p *Pool) Start(ctx context.Context) {
	p.Factory.UseWorkerPool()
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
		claim := p.Factory.ClaimAnyWork
		if n == 0 && p.Concurrency > 1 {
			// Investigations can take long, so one worker always serves cases.
			claim = p.Factory.ClaimWork
		}
		item, err := claim(id, leaseSeconds)
		if err != nil {
			slog.Error("claim work failed", "worker_id", id, "err", err)
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if item == nil {
			time.Sleep(20 * time.Millisecond)
			continue
		}
		if item.Kind == model.WorkInvestigation {
			if _, err := p.Factory.RunClaimedInvestigation(ctx, item, p.Lease, p.Heartbeat); err != nil {
				slog.Error("investigation failed", "investigation_id", item.CaseID, "work_id", item.ID, "err", err)
			}
			continue
		}
		p.runClaimed(ctx, item, leaseSeconds)
	}
}

func (p *Pool) runClaimed(ctx context.Context, item *model.WorkItem, leaseSeconds float64) {
	var err error
	jobFactory := p.Factory
	if p.Factory != nil {
		jobFactory = p.Factory.WithTenant(store.WithTenant(ctx, item.TenantID))
	}
	jobCtx, cancelJob := context.WithCancel(ctx)
	defer cancelJob()
	jobCtx = obs.WithWork(jobCtx, item.ID, item.CaseID)
	if jobFactory != nil {
		if c, getErr := jobFactory.CaseTraceContext(jobCtx, item.CaseID); getErr == nil {
			jobCtx = c
			jobCtx = obs.WithWork(jobCtx, item.ID, item.CaseID)
		}
		var span *obs.Span
		jobCtx, span = startWork(jobCtx, jobFactory, item)
		defer func() {
			span.FailErr(err)
			span.End()
		}()
		jobFactory.NoteClaim(item.CaseID, item.ID)
		jobFactory.BindWorkContext(item.CaseID, jobCtx)
		defer jobFactory.UnbindWorkContext(item.CaseID)
	}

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
				ok, err := jobFactory.RenewLease(workID, token, leaseSeconds)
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

	func() {
		defer func() {
			if rec := recover(); rec != nil {
				slog.Error("worker panic", "case_id", item.CaseID, "work_id", item.ID, "panic", rec, "stack", string(debug.Stack()))
				err = errPanic
			}
		}()
		_, err = p.advance(jobFactory, item.CaseID, item.ID, item.FencingToken)
	}()
	close(stopHB)
	hb.Wait()
	// Only the job context means the worker cancelled the call. A provider
	// client timeout is DeadlineExceeded too, and that is a normal failure.
	if jobCtx.Err() != nil && err != nil {
		if ctx.Err() != nil && jobFactory != nil {
			if requeueErr := jobFactory.RequeueWork(item.ID, item.FencingToken); requeueErr != nil {
				slog.Error("requeue cancelled work failed", "work_id", item.ID, "err", requeueErr)
			}
		}
		return
	}
	if err != nil {
		slog.Error("advance case failed", "case_id", item.CaseID, "work_id", item.ID, "err", err)
		_ = jobFactory.FailWork(item.ID, item.FencingToken)
		return
	}
	if _, err := jobFactory.CompleteWork(item.ID, item.FencingToken, map[string]any{"case_id": item.CaseID}); err != nil {
		slog.Error("complete work failed", "work_id", item.ID, "err", err)
	}
}

var errPanic = errString("worker panic")

type errString string

func (e errString) Error() string { return string(e) }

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
