package engine

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	investigationRequestKind = "investigation_request"
	investigationLease       = 30 * time.Second
	// A run that keeps taking its process down is given up after this many tries.
	maxInvestigationAttempts = 5
)

// investigationQueue tracks the investigations this process runs. Tenant views
// of a factory share it.
type investigationQueue struct {
	root *Factory
	stop context.Context
	end  context.CancelFunc

	mu       sync.Mutex
	pooled   bool
	closed   bool
	draining int
	kicks    int
	running  sync.WaitGroup
}

func newInvestigationQueue(f *Factory) *investigationQueue {
	stop, end := context.WithCancel(f.baseContext())
	return &investigationQueue{root: f, stop: stop, end: end}
}

func envLimit(name string, fallback int) int {
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name))); err == nil && n > 0 {
		return n
	}
	return fallback
}

// investigationLimits returns how many investigations may run at once on every
// node together, how many for one tenant, and how many one tenant may have
// waiting.
func investigationLimits() (global, perTenant, waiting int) {
	return envLimit("AGENT_FACTORY_MAX_INVESTIGATIONS", 8),
		envLimit("AGENT_FACTORY_MAX_INVESTIGATIONS_PER_TENANT", 4),
		envLimit("AGENT_FACTORY_MAX_QUEUED_INVESTIGATIONS", 100)
}

// UseWorkerPool says that a worker pool claims investigations, so this process
// starts no workers of its own for them.
func (f *Factory) UseWorkerPool() {
	f.investQueue.mu.Lock()
	f.investQueue.pooled = true
	f.investQueue.mu.Unlock()
}

// StopInvestigations stops taking investigations, interrupts the running ones and
// waits until each has saved its place. They go back to the queue and continue
// when a worker next takes them.
func (f *Factory) StopInvestigations() {
	q := f.investQueue
	if q == nil {
		return
	}
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.end()
	q.running.Wait()
}

// track counts one running investigation or drainer, unless the queue is closed.
func (q *investigationQueue) track() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return false
	}
	q.running.Add(1)
	return true
}

func investigationWorkID(runID string) string { return "work_" + runID }

func investigationKey(domainID, key string) string {
	return "investigation:" + domainID + ":" + key
}

func investigationRequestHash(req InvestigationRequest) (string, error) {
	req.IdempotencyKey, req.Wait = "", false
	raw, err := json.Marshal(req)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

// repeatInvestigation returns the run an idempotency key already started.
func (f *Factory) repeatInvestigation(ctx context.Context, stored map[string]any, hash string, wait bool) (model.InvestigationRun, error) {
	if asString(stored["request_hash"]) != hash {
		return model.InvestigationRun{}, errs.NewConflict("this idempotency key was used for a different investigation")
	}
	run, err := f.getInvestigation(asString(stored["investigation_id"]))
	if err != nil || !wait || investigationEnded(run) {
		return run, err
	}
	return f.waitForInvestigation(ctx, run.ID)
}

// admitInvestigation saves a new run, its request, its idempotency key and its
// place in the queue together. When the key was used before it returns what is
// stored under it and saves nothing.
func (f *Factory) admitInvestigation(run model.InvestigationRun, req InvestigationRequest, hash string, enqueue bool, trace string) (map[string]any, error) {
	if f.SaveHook != nil {
		if err := f.SaveHook("investigation_run", run.ID); err != nil {
			return nil, err
		}
	}
	var stored map[string]any
	err := f.Store.Tx(func(tx *sql.Tx) error {
		stored = nil
		if req.IdempotencyKey != "" {
			var err error
			stored, err = f.Store.RememberTx(tx, investigationKey(run.DomainID, req.IdempotencyKey), map[string]any{"investigation_id": run.ID, "request_hash": hash})
			if err != nil || stored != nil {
				return err
			}
		}
		if err := f.Store.PutTx(tx, "investigation_run", run.ID, run); err != nil {
			return err
		}
		if !enqueue {
			// It waits for its intake, and starts from the full request after that.
			return f.Store.PutTx(tx, investigationRequestKind, run.ID, req)
		}
		return f.enqueueInvestigation(tx, run, req, trace)
	})
	return stored, err
}

// enqueueInvestigation takes the traceparent of the step that asks for the run.
func (f *Factory) enqueueInvestigation(tx *sql.Tx, run model.InvestigationRun, req InvestigationRequest, trace string) error {
	id := investigationWorkID(run.ID)
	if exists, err := f.Store.WorkExists(tx, id); err != nil || exists {
		return err
	}
	_, _, limit := investigationLimits()
	if waiting, err := f.Store.CountWaitingInvestigations(tx); err != nil {
		return err
	} else if waiting >= limit {
		return errs.NewRateLimited(fmt.Sprintf("%d investigations are already waiting; try again when some have finished", waiting))
	}
	if err := f.Store.PutTx(tx, investigationRequestKind, run.ID, req); err != nil {
		return err
	}
	return f.Store.EnqueueWork(tx, model.WorkItem{
		ID: id, CaseID: run.ID, Kind: model.WorkInvestigation, Status: "ready", CreatedAt: f.Clock.NowISO(), TenantID: f.Store.CurrentTenant(), Trace: trace,
	})
}

// resumeInvestigation queues a saved run, unless it is queued already.
func (f *Factory) resumeInvestigation(run model.InvestigationRun, req InvestigationRequest) error {
	if err := f.Store.Tx(func(tx *sql.Tx) error {
		return f.enqueueInvestigation(tx, run, req, obs.Traceparent(f.baseContext()))
	}); err != nil {
		return err
	}
	f.kickInvestigations()
	return nil
}

// kickInvestigations makes sure this process works through the queue when no
// worker pool does. At most the global limit of drainers run.
func (f *Factory) kickInvestigations() {
	q := f.investQueue
	limit, _, _ := investigationLimits()
	q.mu.Lock()
	defer q.mu.Unlock()
	q.kicks++
	if q.pooled || q.closed || q.draining >= limit {
		return
	}
	q.draining++
	q.running.Add(1)
	go q.drain()
}

// ResumeInvestigations continues waiting investigations in a process that has no
// worker pool.
func (f *Factory) ResumeInvestigations() { f.kickInvestigations() }

func (q *investigationQueue) drain() {
	defer q.running.Done()
	for {
		q.mu.Lock()
		seen := q.kicks
		q.mu.Unlock()
		item, err := q.root.ClaimInvestigation("investigations", investigationLease.Seconds(), "")
		if err != nil {
			slog.Error("claim investigation failed", "err", err)
		}
		if item != nil {
			_, _ = q.root.RunClaimedInvestigation(q.stop, item, investigationLease, investigationLease/3)
		}
		q.mu.Lock()
		if q.closed || (item == nil && q.kicks == seen) {
			q.draining--
			q.mu.Unlock()
			return
		}
		q.mu.Unlock()
	}
}

// ClaimInvestigation leases the oldest waiting investigation, or the one with the
// given work id, when the limits leave room for it.
func (f *Factory) ClaimInvestigation(workerID string, leaseSeconds float64, workID string) (*model.WorkItem, error) {
	return f.claimWork(workerID, leaseSeconds, store.WorkFilter{OnlyInvestigations: true, ID: workID})
}

// ClaimAnyWork leases the oldest waiting case or investigation.
func (f *Factory) ClaimAnyWork(workerID string, leaseSeconds float64) (*model.WorkItem, error) {
	return f.claimWork(workerID, leaseSeconds, store.WorkFilter{Investigations: true})
}

func (f *Factory) claimWork(workerID string, leaseSeconds float64, filter store.WorkFilter) (*model.WorkItem, error) {
	filter.MaxInvestigations, filter.MaxPerTenant, _ = investigationLimits()
	until := clock.Format(f.Clock.Now().Add(time.Duration(leaseSeconds * float64(time.Second))).UTC())
	return f.Store.ClaimWorkWhere(workerID, ids.New("fence"), f.Clock.NowISO(), until, filter)
}

// waitForInvestigation runs a queued investigation in the calling goroutine, or
// waits for the worker that took it first. When ctx ends the run stays in the
// queue and continues without the caller.
func (f *Factory) waitForInvestigation(ctx context.Context, id string) (model.InvestigationRun, error) {
	for {
		item, err := f.ClaimInvestigation("caller", investigationLease.Seconds(), investigationWorkID(id))
		if err != nil {
			return model.InvestigationRun{}, err
		}
		if item != nil {
			run, err := f.RunClaimedInvestigation(ctx, item, investigationLease, investigationLease/3)
			if ctx.Err() != nil {
				f.kickInvestigations()
			}
			return run, err
		}
		run, err := f.getInvestigation(id)
		if err != nil {
			return run, err
		}
		if investigationEnded(run) {
			if run.Status == model.InvestigationFailed {
				return run, errors.New(run.Error)
			}
			return run, nil
		}
		select {
		case <-ctx.Done():
			f.kickInvestigations()
			return run, ctx.Err()
		case <-f.investQueue.stop.Done():
			return run, nil
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func investigationEnded(run model.InvestigationRun) bool {
	return run.Status != model.InvestigationQueued && run.Status != model.InvestigationRunning
}

// RunClaimedInvestigation runs one leased investigation and settles its work item.
// When ctx ends or the factory closes, the run is saved as queued and its item
// goes back to the queue.
func (f *Factory) RunClaimedInvestigation(ctx context.Context, item *model.WorkItem, lease, heartbeat time.Duration) (model.InvestigationRun, error) {
	q := f.investQueue
	if obs.Traceparent(ctx) == "" {
		// A worker continues the trace of whoever asked for the run.
		ctx = obs.ExtractTraceparent(ctx, item.Trace)
	}
	scoped := f.WithTenant(store.WithTenant(obs.Detach(ctx), item.TenantID))
	if !q.track() {
		return model.InvestigationRun{}, scoped.RequeueWork(item.ID, item.FencingToken)
	}
	defer q.running.Done()
	jobCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(q.stop, cancel)()

	run, err := scoped.getInvestigation(item.CaseID)
	if err != nil {
		_, _ = scoped.CompleteWork(item.ID, item.FencingToken, map[string]any{"error": err.Error()})
		return run, err
	}
	switch {
	case investigationEnded(run):
		// It was cancelled while it waited.
	case item.Attempts > maxInvestigationAttempts:
		run, err = scoped.failInvestigation(run, fmt.Errorf("the investigation was interrupted %d times and is not tried again", maxInvestigationAttempts))
	default:
		stopRenewing := scoped.renewInvestigation(jobCtx, cancel, item, lease, heartbeat)
		run, err = scoped.runGuarded(jobCtx, run)
		stopRenewing()
		if jobCtx.Err() != nil && run.Status != model.InvestigationCompleted {
			return scoped.parkInvestigation(item, run)
		}
		if errors.Is(err, context.Canceled) {
			// Someone cancelled this run. The saved copy says so.
			run, err = scoped.getInvestigation(item.CaseID)
		}
	}
	if _, doneErr := scoped.CompleteWork(item.ID, item.FencingToken, map[string]any{"investigation_id": item.CaseID, "status": run.Status}); doneErr != nil {
		slog.Error("complete investigation work failed", "work_id", item.ID, "err", doneErr)
	}
	// The snapshot keeps the records, so the queued copy is no longer needed.
	_ = scoped.Store.DeleteRecord(investigationRequestKind, item.CaseID)
	return run, err
}

// runGuarded turns a panic into a failed run, so it takes down neither the worker
// nor the lease.
func (f *Factory) runGuarded(ctx context.Context, run model.InvestigationRun) (out model.InvestigationRun, err error) {
	defer func() {
		if rec := recover(); rec != nil {
			slog.Error("investigation panic", "investigation_id", run.ID, "panic", rec, "stack", string(debug.Stack()))
			out, err = f.failInvestigation(run, errors.New("the investigation stopped on an internal error"))
		}
	}()
	return f.runInvestigation(ctx, run.ID, f.investigationRequest(run))
}

// parkInvestigation puts an interrupted run back in the queue. A worker that lost
// its lease changes nothing, because another one has the run now.
func (f *Factory) parkInvestigation(item *model.WorkItem, run model.InvestigationRun) (model.InvestigationRun, error) {
	held, err := f.Store.HoldsWork(item.ID, item.FencingToken)
	if err != nil || !held {
		return run, err
	}
	parked := false
	current, err := f.changeRun(item.CaseID, func(current *model.InvestigationRun) bool {
		if parked = !runCancelled(*current) && current.Status != model.InvestigationCompleted; !parked {
			return false
		}
		current.Status, current.State = model.InvestigationQueued, model.InvestigationQueued
		current.Error, current.StopReason, current.FinishedAt = "", "", ""
		current.UpdatedAt = f.Clock.NowISO()
		return true
	})
	if err != nil {
		return run, err
	}
	if !parked {
		_, err := f.CompleteWork(item.ID, item.FencingToken, map[string]any{"investigation_id": item.CaseID, "status": current.Status})
		return current, err
	}
	f.event("investigation_interrupted", map[string]any{"id": current.ID, "domain_id": current.DomainID})
	return current, f.RequeueWork(item.ID, item.FencingToken)
}

// renewInvestigation keeps the lease until the returned func is called. Losing
// the lease cancels the run.
func (f *Factory) renewInvestigation(ctx context.Context, cancel context.CancelFunc, item *model.WorkItem, lease, heartbeat time.Duration) func() {
	if heartbeat <= 0 {
		heartbeat = lease / 3
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		ticker := time.NewTicker(heartbeat)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				ok, err := f.RenewLease(item.ID, item.FencingToken, lease.Seconds())
				if err != nil {
					slog.Error("renew investigation lease failed", "work_id", item.ID, "err", err)
				}
				if err != nil || !ok {
					cancel()
					return
				}
			}
		}
	}()
	return func() {
		close(done)
		wg.Wait()
	}
}

// investigationRequest loads the request a run was queued with. Runs from before
// the queue have none, so it is rebuilt from the run and its snapshot.
func (f *Factory) investigationRequest(run model.InvestigationRun) InvestigationRequest {
	if saved, err := store.GetTyped[InvestigationRequest](f.Store, investigationRequestKind, run.ID); err == nil && saved.DomainID != "" {
		saved.Question = run.Question
		return saved
	}
	req := requestFromRun(run)
	req.Records = append([]map[string]any{}, run.IntakeRecords...)
	if run.SnapshotID != "" {
		if raw, err := f.Store.Get("dataset_snapshot", run.SnapshotID); err == nil && raw != nil {
			snap, _ := decode[model.DatasetSnapshot](raw)
			req.Records = snap.Records
		}
	}
	return req
}
