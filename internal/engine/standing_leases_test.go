package engine_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/target"
	"github.com/idristarwala/agent-factory/internal/worker"
	"net/http"
	"net/http/httptest"
)

func wave4Backends(t *testing.T) []string {
	t.Helper()
	out := []string{filepath.Join(t.TempDir(), "wave4.db")}
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		out = append(out, dsn)
	}
	return out
}

func openWave4(t *testing.T, dsn string, provider providers.Provider, clk clock.Clock) *engine.Factory {
	t.Helper()
	if provider == nil {
		provider = offline()
	}
	if clk == nil {
		clk = clock.Real{}
	}
	f, err := engine.Open(dsn, provider, clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func settleWave4Parcel(t *testing.T, f *engine.Factory, domainID, item string) model.Case {
	t.Helper()
	c, err := f.Admit(domainID, item, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	return c
}

func TestStandingPermissionExecuteDoesNotDeadlockAndEnforcesLimit(t *testing.T) {
	for _, dsn := range wave4Backends(t) {
		f := openWave4(t, dsn, offline(), clock.NewFrozen())
		d := define(t, f)
		// Outcome caps, which autonomous domains have on, are not tested here.
		d.GovernanceMode = model.GovernanceHybrid
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		attach(f, d.ID)
		fake := target.NewFake()
		fake.State = map[string]any{"weight": 2}
		f.RegisterTarget("fake", fake)
		c := settleWave4Parcel(t, f, d.ID, "parcel-stand-"+d.ID)
		perm, err := f.GrantStanding(owner().ID, d.ID, "parcel", "act", 1, 10, 10, "2027-01-01T00:00:00Z", 1)
		if err != nil {
			t.Fatal(err)
		}
		action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete", "amount": 5}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Authorize(preview.ID, owner().ID, 1, perm.ID, ""); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			_, err := f.Execute(action.ID, nil)
			done <- err
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("%s execute under standing permission: %v", dsn, err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("%s standing permission execute deadlocked", dsn)
		}

		c2 := settleWave4Parcel(t, f, d.ID, "parcel-over-"+d.ID)
		_, preview2, err := f.Preview(c2.ID, "fake", map[string]any{"mark": "complete", "amount": 50}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.Authorize(preview2.ID, owner().ID, 1, perm.ID, ""); err == nil {
			t.Fatalf("%s amount above standing permission limit was authorized", dsn)
		}
	}
}

func TestStandingPermissionConcurrentLimit(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	fake := target.NewFake()
	fake.State = map[string]any{"weight": 2}
	f.RegisterTarget("fake", fake)
	perm, err := f.GrantStanding(owner().ID, d.ID, "parcel", "act", 1, 10, 10, "2027-01-01T00:00:00Z", 1)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var refused atomic.Int32
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			c, err := f.Admit(d.ID, fmt.Sprintf("parcel-conc-%d", n), nil, "")
			if err != nil {
				refused.Add(1)
				return
			}
			if _, err := f.Observe(c.ID, nil); err != nil {
				refused.Add(1)
				return
			}
			prop, err := f.Propose(c.ID, "")
			if err != nil {
				refused.Add(1)
				return
			}
			if _, err := f.Check(prop.ID, nil); err != nil {
				refused.Add(1)
				return
			}
			if _, err := f.Decide(prop.ID, owner().ID, "accept", "ok", ""); err != nil {
				refused.Add(1)
				return
			}
			action, preview, err := f.Preview(c.ID, "fake", map[string]any{"mark": "complete", "amount": 11}, map[string]any{"weight": 2}, model.RestoredExactly, nil, "")
			if err != nil {
				refused.Add(1)
				return
			}
			if _, err := f.Authorize(preview.ID, owner().ID, 1, perm.ID, ""); err != nil {
				refused.Add(1)
				return
			}
			if _, err := f.Execute(action.ID, nil); err != nil {
				refused.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if refused.Load() != 6 {
		t.Fatalf("expected all over-limit standing actions refused, refused=%d", refused.Load())
	}
}

type flakyProvider struct {
	mu     sync.Mutex
	fails  int
	calls  int
	answer string
	usage  providers.Usage
}

func (p *flakyProvider) Name() string { return "openai-compatible" }

func (p *flakyProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.calls++
	if p.calls <= p.fails {
		return providers.Response{Failed: true, FailureReason: "model service unavailable", Usage: p.usage}, nil
	}
	parsed := map[string]any{"answer": p.answer, "reasons": []any{"recovered"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: p.usage}, nil
}

func TestModelOutageRetriesAndReopenRequeues(t *testing.T) {
	live := &flakyProvider{fails: 2, answer: "complete", usage: providers.Usage{PromptTokens: 8, CompletionTokens: 4, TotalTokens: 12}}
	f := openWave4(t, filepath.Join(t.TempDir(), "retry.db"), live, clock.Real{})
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-retry", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	pool := worker.New(f, 2)
	pool.Start(context.Background())
	defer pool.Stop()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := f.Store.Get("case", c.ID)
		if got != nil && got["proposal_id"] != nil && fmt.Sprint(got["proposal_id"]) != "" && fmt.Sprint(got["condition"]) == string(model.CaseWaitingForPerson) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, _ := f.Store.Get("case", c.ID)
	if got == nil || fmt.Sprint(got["proposal_id"]) == "" {
		t.Fatalf("case was stranded after model outage: %#v calls=%d", got, live.calls)
	}
	if live.calls < 3 {
		t.Fatalf("expected retries after outage, calls=%d", live.calls)
	}
	pool.Stop()

	if _, err := f.Check(fmt.Sprint(got["proposal_id"]), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(fmt.Sprint(got["proposal_id"]), owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	settled, err := f.Store.Get("case", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(settled["condition"]) != string(model.CaseCompleted) {
		t.Fatalf("accepted case condition=%v", settled["condition"])
	}
	reopened, err := f.Reopen(c.ID, "need another look")
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Condition != model.CaseInProgress {
		t.Fatalf("reopen condition=%s", reopened.Condition)
	}
	open, err := f.Store.HasOpenWork(c.ID)
	if err != nil || !open {
		t.Fatalf("reopened case was not re-enqueued: open=%v err=%v", open, err)
	}
}

func TestLateCheckDoesNotUndoCompletedDecision(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-late-check", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	p, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(p.ID, owner().ID, "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p.ID, nil); err != nil {
		t.Fatal(err)
	}
	got, err := f.Store.Get("case", c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got["condition"]) != string(model.CaseCompleted) {
		t.Fatalf("late check reopened a completed case: %#v", got)
	}
	if _, err := f.Reopen(c.ID, "need another look"); err != nil {
		t.Fatal(err)
	}
}

func TestModelOutageEscalatesAfterAttemptLimit(t *testing.T) {
	for mode, want := range map[string]model.CaseCondition{
		model.GovernanceHybrid:     model.CaseWaitingForPerson,
		model.GovernanceAutonomous: model.CaseFailed,
	} {
		t.Run(mode, func(t *testing.T) { modelOutage(t, mode, want) })
	}
}

func modelOutage(t *testing.T, mode string, want model.CaseCondition) {
	live := &flakyProvider{fails: 100, answer: "complete"}
	f := openWave4(t, filepath.Join(t.TempDir(), "escalate.db"), live, clock.Real{})
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide", "act"}, "clerk": {"decide", "act"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete", "incomplete", "cannot_answer"},
		AllowedActions: []string{"mark_complete"}, CaseDefinition: "parcel", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, MaxAttempts: 2, GovernanceMode: mode, RandomReviewRate: engine.Float64Ptr(-1),
		Sources: []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-escalate", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err == nil {
		t.Fatal("expected first failure")
	}
	if _, err := f.Propose(c.ID, ""); err == nil {
		t.Fatal("expected second failure")
	}
	got, _ := f.Store.Get("case", c.ID)
	if fmt.Sprint(got["condition"]) != string(want) {
		t.Fatalf("expected %s, got %#v", want, got)
	}
}

type slowProvider struct {
	delay  time.Duration
	answer string
}

func (p *slowProvider) Name() string { return "openai-compatible" }

func (p *slowProvider) Complete(_ context.Context, _ providers.Request) (providers.Response, error) {
	time.Sleep(p.delay)
	parsed := map[string]any{"answer": p.answer, "reasons": []any{"slow"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: fmt.Sprint(parsed), Parsed: parsed, Usage: providers.Usage{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5}}, nil
}

func TestLeaseHeartbeatKeepsHealthyWorkerAndReclaimsDeadWorker(t *testing.T) {
	f := openWave4(t, filepath.Join(t.TempDir(), "lease.db"), offline(), clock.Real{})
	d := define(t, f)
	c, err := f.Admit(d.ID, "parcel-lease", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	item, err := f.ClaimWork("worker-a", 1)
	if err != nil || item == nil {
		t.Fatalf("claim %#v %v", item, err)
	}
	ok, err := f.RenewLease(item.ID, item.FencingToken, 2)
	if err != nil || !ok {
		t.Fatalf("heartbeat failed: %v %v", ok, err)
	}
	time.Sleep(1200 * time.Millisecond)
	stolen, err := f.ClaimWork("worker-b", 1)
	if err != nil {
		t.Fatal(err)
	}
	if stolen != nil && stolen.ID == item.ID {
		t.Fatal("healthy worker lost its lease after heartbeat")
	}
	time.Sleep(2200 * time.Millisecond)
	reclaimed, err := f.ClaimWork("worker-c", 1)
	if err != nil {
		t.Fatal(err)
	}
	if reclaimed == nil || reclaimed.CaseID != c.ID {
		t.Fatalf("expired lease was not reclaimed: %#v", reclaimed)
	}
}

func TestSlowModelCallIsNotPaidTwice(t *testing.T) {
	live := &slowProvider{delay: 1500 * time.Millisecond, answer: "complete"}
	f := openWave4(t, filepath.Join(t.TempDir(), "slow.db"), live, clock.Real{})
	t.Setenv("AGENT_FACTORY_LEASE_SECONDS", "1")
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "200ms")
	d := define(t, f)
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-slow", nil, "")
	pool := worker.New(f, 2)
	pool.Start(context.Background())
	defer pool.Stop()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		got, _ := f.Store.Get("case", c.ID)
		if got != nil && got["proposal_id"] != nil && fmt.Sprint(got["proposal_id"]) != "" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	props, _ := f.Store.Find("proposal", "case_id", c.ID)
	if len(props) != 1 {
		t.Fatalf("slow model call produced %d proposals", len(props))
	}
}

func TestMultiWorkerRaceWithLiveAPI(t *testing.T) {
	f := openWave4(t, filepath.Join(t.TempDir(), "race.db"), offline(), clock.Real{})
	d := define(t, f)
	attach(f, d.ID)
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	defer srv.Close()
	pool := worker.New(f, 4)
	pool.Start(context.Background())
	defer pool.Stop()
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			_, _ = f.Admit(d.ID, fmt.Sprintf("parcel-race-%d", n), nil, "")
		}(i)
	}
	wg.Wait()
	deadline := time.Now().Add(6 * time.Second)
	for time.Now().Before(deadline) {
		counts := f.CaseCounts(d.ID)
		if counts["waiting"]+counts["completed"]+counts["in_progress"] >= 8 && counts["in_progress"] == 0 {
			break
		}
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/cases?limit=5", nil)
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := srv.Client().Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		time.Sleep(40 * time.Millisecond)
	}
	counts := f.CaseCounts(d.ID)
	if counts["admitted"] != 8 {
		t.Fatalf("counts %#v", counts)
	}
}

func TestBudgetTracksActualTokensAndHonorsLimitUpdates(t *testing.T) {
	live := &flakyProvider{fails: 0, answer: "complete", usage: providers.Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}}
	f := openWave4(t, filepath.Join(t.TempDir(), "budget.db"), live, clock.NewFrozen())
	d, _, err := f.Define(engine.DefineInput{
		Goal: "parcel", Authorities: map[string][]string{"owner": {"decide"}, "clerk": {"decide"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"complete"}, CaseDefinition: "parcel",
		SpendingLimit: 1, HMax: 0.05, ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
		UnitCosts: map[string]float64{"propose": 0.001, "token": 0.01},
		Sources:   []map[string]any{{"name": "weight"}, {"name": "destination"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, _ := f.Admit(d.ID, "parcel-budget", nil, "")
	_, _ = f.Observe(c.ID, nil)
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	snap, err := f.BudgetSnapshot(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	if snap["committed"] < 1.4 {
		t.Fatalf("budget used stub cost instead of tokens: %#v", snap)
	}
	usage := f.TokenUsage()
	if usage["total_tokens"] != 150 || usage["calls"] < 1 {
		t.Fatalf("token usage %#v", usage)
	}
	c2, _ := f.Admit(d.ID, "parcel-budget-2", nil, "")
	_, _ = f.Observe(c2.ID, nil)
	if _, err := f.Propose(c2.ID, ""); err == nil {
		t.Fatal("expected budget refusal at the original limit")
	}
	d.SpendingLimit = 10
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if err := f.Store.UpdateBudgetLimit(d.ID, 10); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c2.ID, ""); err != nil {
		t.Fatalf("updated budget limit did not take effect: %v", err)
	}
}

func TestHotPathDecideDoesNotNeedFullHistoryScan(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	attach(f, d.ID)
	for i := 0; i < 40; i++ {
		_ = f.Store.Put("check", fmt.Sprintf("chk-hist-%d", i), map[string]any{"id": fmt.Sprintf("chk-hist-%d", i), "proposal_id": "other", "check_name": "format"})
	}
	c, _ := f.Admit(d.ID, "parcel-hot", nil, "")
	_, _ = f.Observe(c.ID, nil)
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	if _, err := f.Decide(prop.ID, owner().ID, "accept", "", ""); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("decide was too slow: %s", time.Since(start))
	}
	found, err := f.Store.Find("check", "proposal_id", prop.ID)
	if err != nil || len(found) == 0 {
		t.Fatalf("scoped check lookup failed: %v %#v", err, found)
	}
}
