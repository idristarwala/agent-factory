package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
)

func (f *Factory) UpsertTrigger(actorID string, tr model.InboundTrigger) (model.InboundTrigger, error) {
	if actorID != "" && actorID != "local" {
		if _, err := f.requirePolicyActor(actorID, "UpsertTrigger"); err != nil {
			return model.InboundTrigger{}, err
		}
	}
	if _, err := f.getDomain(tr.DomainID); err != nil {
		return model.InboundTrigger{}, err
	}
	kind := strings.ToLower(strings.TrimSpace(tr.Kind))
	if kind != "schedule" && kind != "webhook" {
		return model.InboundTrigger{}, f.refuse("Trigger", "kind must be schedule or webhook")
	}
	tr.Kind = kind
	if tr.ID == "" {
		tr.ID = ids.New("trg")
	}
	now := f.Clock.NowISO()
	if existing, err := f.Store.GetTrigger(tr.ID); err != nil {
		return model.InboundTrigger{}, err
	} else if existing != nil {
		tr.CreatedAt = existing.CreatedAt
		if tr.Secret == "" {
			tr.Secret = existing.Secret
		}
		if tr.LastRunAt == "" {
			tr.LastRunAt = existing.LastRunAt
		}
	} else {
		tr.CreatedAt = now
	}
	tr.UpdatedAt = now
	tr.HasSecret = tr.Secret != ""
	if tr.Kind == "webhook" && tr.Secret == "" {
		secret, err := auth.NewSecret()
		if err != nil {
			return model.InboundTrigger{}, err
		}
		tr.Secret = secret
		tr.HasSecret = true
	}
	if tr.Kind == "schedule" {
		next, err := nextScheduleTime(tr.Cron, tr.IntervalSeconds, f.Clock.Now())
		if err != nil {
			return model.InboundTrigger{}, f.refuse("Trigger", err.Error())
		}
		if tr.NextRunAt == "" {
			tr.NextRunAt = clock.Format(next)
		}
	}
	if tr.ReplayWindowSec <= 0 {
		tr.ReplayWindowSec = 300
	}
	if err := f.Store.PutTrigger(tr); err != nil {
		return model.InboundTrigger{}, err
	}
	return redactTrigger(tr), nil
}

func (f *Factory) ListTriggers(domainID string) ([]model.InboundTrigger, error) {
	rows, err := f.Store.ListTriggers(domainID)
	if err != nil {
		return nil, err
	}
	out := make([]model.InboundTrigger, 0, len(rows))
	for _, tr := range rows {
		out = append(out, redactTrigger(tr))
	}
	return out, nil
}

func (f *Factory) ListTriggerRuns(domainID, triggerID string) ([]model.TriggerRun, error) {
	return f.Store.ListTriggerRuns(domainID, triggerID, 50)
}

func (f *Factory) persistDomainTriggers(d model.Domain) error {
	for _, spec := range d.Triggers {
		enabled := true
		if spec.Enabled != nil {
			enabled = *spec.Enabled
		}
		_, err := f.UpsertTrigger("local", model.InboundTrigger{
			ID: spec.ID, DomainID: d.ID, Kind: spec.Kind, Enabled: enabled, Cron: spec.Cron,
			IntervalSeconds: spec.IntervalSeconds, Secret: spec.Secret, ItemID: spec.ItemID,
			Input: spec.Input, ReplayWindowSec: spec.ReplayWindowSec, RawHMACCompat: spec.RawHMACCompat,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func (f *Factory) FireDueSchedules() ([]model.TriggerRun, error) {
	due, err := f.Store.ListDueScheduleTriggers(f.Clock.NowISO())
	if err != nil {
		return nil, err
	}
	out := []model.TriggerRun{}
	for _, tr := range due {
		run, err := f.fireTrigger(tr, "", nil, "")
		if err != nil {
			slog.Error("schedule fire failed", "trigger_id", tr.ID, "err", err)
		} else {
			out = append(out, run)
		}
		next, nerr := nextScheduleTime(tr.Cron, tr.IntervalSeconds, f.Clock.Now())
		if nerr == nil {
			tr.LastRunAt = f.Clock.NowISO()
			tr.NextRunAt = clock.Format(next)
			tr.UpdatedAt = tr.LastRunAt
			_ = f.Store.PutTrigger(tr)
		}
	}
	return out, nil
}

func (f *Factory) IngestWebhook(domainID, triggerID, signature, timestamp, idempotencyKey string, body []byte) (model.TriggerRun, error) {
	return f.IngestWebhookContext(f.baseContext(), domainID, triggerID, signature, timestamp, idempotencyKey, body)
}

func (f *Factory) IngestWebhookContext(ctx context.Context, domainID, triggerID, signature, timestamp, idempotencyKey string, body []byte) (model.TriggerRun, error) {
	if tenant, ok, findErr := f.Store.FindTriggerTenant(domainID, triggerID); findErr != nil {
		return model.TriggerRun{}, findErr
	} else if ok {
		if ctx == nil {
			ctx = context.Background()
		}
		ctx = store.WithTenant(ctx, tenant)
		f = f.WithTenant(ctx)
	}
	tr, err := f.Store.GetTrigger(triggerID)
	if err != nil {
		return model.TriggerRun{}, err
	}
	if tr == nil || tr.DomainID != domainID || tr.Kind != "webhook" {
		return model.TriggerRun{}, f.refuse("Webhook", "unknown webhook trigger")
	}
	if !tr.Enabled {
		return model.TriggerRun{}, f.refuse("Webhook", "webhook trigger is disabled")
	}
	window := time.Duration(tr.ReplayWindowSec) * time.Second
	if window <= 0 {
		window = 5 * time.Minute
	}
	if err := auth.VerifyWebhookOpts(tr.Secret, signature, timestamp, body, window, f.Clock.Now(), tr.RawHMACCompat); err != nil {
		return model.TriggerRun{}, f.refuse("Webhook", err.Error())
	}
	var payload map[string]any
	if len(body) > 0 {
		_ = json.Unmarshal(body, &payload)
	}
	if idempotencyKey == "" && payload != nil {
		if v, ok := payload["idempotency_key"]; ok {
			idempotencyKey = fmt.Sprint(v)
		}
	}
	if idempotencyKey == "" && (tr.RawHMACCompat || strings.TrimSpace(timestamp) == "") {
		idempotencyKey = auth.RawIdempotencyKey(signature, body)
	}
	if idempotencyKey == "" {
		sum := sha256.Sum256(append([]byte(timestamp+"."), body...))
		idempotencyKey = hex.EncodeToString(sum[:])
	}
	return f.fireTriggerContext(ctx, *tr, idempotencyKey, payload, string(body))
}

func (f *Factory) fireTrigger(tr model.InboundTrigger, idempotencyKey string, payload map[string]any, raw string) (model.TriggerRun, error) {
	return f.fireTriggerContext(f.baseContext(), tr, idempotencyKey, payload, raw)
}

// fireTriggerContext starts a case for a trigger. A webhook case joins the trace
// of its request. A scheduled case gets its own trace, linked to the run.
func (f *Factory) fireTriggerContext(ctx context.Context, tr model.InboundTrigger, idempotencyKey string, payload map[string]any, raw string) (run model.TriggerRun, err error) {
	ctx, span := obs.Start(obs.WithDomain(ctx, tr.DomainID), "trigger.fire", obs.WithAttrs("agent_factory.trigger.id", tr.ID, "agent_factory.trigger.kind", tr.Kind))
	defer func() {
		span.Set("agent_factory.trigger.status", run.Status)
		span.Set("case_id", run.CaseID)
		endStep(span, err)
	}()
	return f.runTrigger(ctx, tr, idempotencyKey, payload, raw)
}

func (f *Factory) runTrigger(ctx context.Context, tr model.InboundTrigger, idempotencyKey string, payload map[string]any, raw string) (model.TriggerRun, error) {
	if idempotencyKey == "" {
		idempotencyKey = scheduleWindowKey(tr.ID, f.Clock.Now(), tr.IntervalSeconds, tr.Cron)
	}
	run := model.TriggerRun{
		ID: ids.New("trun"), TriggerID: tr.ID, DomainID: tr.DomainID, IdempotencyKey: idempotencyKey,
		Status: "started", CreatedAt: f.Clock.NowISO(),
	}
	stored, inserted, err := f.Store.PutTriggerRun(run)
	if err != nil {
		return model.TriggerRun{}, err
	}
	if !inserted {
		return stored, nil
	}
	itemID := tr.ItemID
	if itemID == "" {
		itemID = tr.ID + "-" + idempotencyKey
	}
	input := cloneMap(tr.Input)
	if payload != nil {
		if input == nil {
			input = map[string]any{}
		}
		input["webhook"] = payload
	}
	auto := true
	admit := f.WithTenant(f.withStoreTenant(ctx)).AdmitCase
	if tr.Kind != "webhook" {
		admit = func(in AdmitOptions) (model.Case, error) { return f.admitLinked(ctx, "scheduled_trigger", in) }
	}
	c, err := admit(AdmitOptions{
		DomainID: tr.DomainID, ItemID: itemID, AutoAdvance: &auto, Input: input,
		Metadata:   StampTrace(ctx, map[string]any{"trigger_id": tr.ID, "idempotency_key": idempotencyKey}),
		Unattended: true,
	})
	if err != nil {
		stored.Status = "failed"
		stored.Detail = err.Error()
		_ = f.Store.UpdateTriggerRun(stored)
		return stored, err
	}
	stored.CaseID = c.ID
	stored.Status = "accepted"
	stored.Detail = raw
	if err := f.Store.UpdateTriggerRun(stored); err != nil {
		return stored, err
	}
	f.event("trigger_fire", map[string]any{"trigger_id": tr.ID, "case_id": c.ID, "idempotency_key": idempotencyKey})
	return stored, nil
}

func redactTrigger(tr model.InboundTrigger) model.InboundTrigger {
	tr.HasSecret = tr.Secret != "" || tr.HasSecret
	tr.Secret = ""
	return tr
}

const (
	schedulerLeaseName = "scheduler"
	schedulerLeaseTTL  = 30 * time.Second
)

func schedulerHolderID() string {
	host, _ := os.Hostname()
	if host == "" {
		host = "node"
	}
	return fmt.Sprintf("%s-%d-%d", host, os.Getpid(), time.Now().UnixNano())
}

func (f *Factory) runSchedulerTick(lastMine *time.Time) {
	if _, err := f.FireDueSchedules(); err != nil {
		slog.Error("scheduler fire failed", "err", err)
	}
	if err := f.RunAllMemoryCurators(); err != nil {
		slog.Error("memory curator failed", "err", err)
	}
	if time.Since(*lastMine) >= 15*time.Minute {
		if _, err := f.MineAllDomains("24h"); err != nil {
			slog.Error("scheduled mine gaps failed", "err", err)
		}
		*lastMine = time.Now()
	}
	if err := f.TickReviewOps(); err != nil {
		slog.Error("review ops tick failed", "err", err)
	}
	if _, err := f.PullAllOutcomes(); err != nil {
		slog.Error("scheduled outcome pull failed", "err", err)
	}
	if _, err := f.CloseAllOutcomeLoops(); err != nil {
		slog.Error("outcome autonomy loop failed", "err", err)
	}
	if _, err := f.MonitorConfirmedPatterns(); err != nil {
		slog.Error("pattern monitor failed", "err", err)
	}
	if now := time.Now(); now.Sub(f.streamsMaintained) >= compactInterval {
		f.streamsMaintained = now
		if err := f.maintainStreams(); err != nil {
			slog.Error("stream maintenance failed", "err", err)
		}
	}
}

// StartScheduler runs due schedule triggers until stop is closed.
// Only the node that holds the DB scheduler lease executes background jobs.
func (f *Factory) StartScheduler(stop <-chan struct{}) *sync.WaitGroup {
	var wg sync.WaitGroup
	wg.Add(1)
	ticker := time.NewTicker(15 * time.Second)
	heartbeat := time.NewTicker(10 * time.Second)
	holder := schedulerHolderID()
	fence := ids.New("lease")
	go func() {
		defer wg.Done()
		defer ticker.Stop()
		defer heartbeat.Stop()
		defer func() { _ = f.Store.ReleaseLease(schedulerLeaseName, holder, fence) }()
		// Learning makes slow model calls, so it runs beside the lease heartbeat.
		learnCtx, stopLearning := context.WithCancel(f.baseContext())
		var learning atomic.Bool
		// Only this goroutine adds to jobs, so Add never races with Wait, and
		// callers of the returned group still wait for learning to stop.
		var jobs sync.WaitGroup
		defer func() {
			stopLearning()
			jobs.Wait()
		}()
		lastMine := time.Time{}
		tryLead := func(runJobs bool) {
			_, held, err := f.Store.AcquireLease(schedulerLeaseName, holder, fence, schedulerLeaseTTL, f.Clock.Now())
			if err != nil {
				slog.Error("scheduler lease failed", "err", err)
				return
			}
			if !held {
				return
			}
			if runJobs {
				if learning.CompareAndSwap(false, true) {
					jobs.Add(1)
					go func() {
						defer jobs.Done()
						defer learning.Store(false)
						f.learnInBackground(learnCtx)
					}()
				}
				if lastMine.IsZero() {
					lastMine = time.Now()
					f.runSchedulerTick(&lastMine)
					if _, err := f.MineAllDomains("24h"); err != nil {
						slog.Error("scheduled mine gaps failed", "err", err)
					}
					return
				}
				f.runSchedulerTick(&lastMine)
			}
		}
		tryLead(true)
		for {
			select {
			case <-stop:
				return
			case <-heartbeat.C:
				tryLead(false)
			case <-ticker.C:
				tryLead(true)
			}
		}
	}()
	return &wg
}
