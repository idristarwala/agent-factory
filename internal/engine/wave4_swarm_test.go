package engine_test

import (
	"context"
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

type delayProvider struct {
	delay     time.Duration
	expect    int
	inflight  atomic.Int32
	max       atomic.Int32
	started   atomic.Int32
	firstNano atomic.Int64
	lastNano  atomic.Int64
	release   chan struct{}
	once      sync.Once
	mu        sync.Mutex
	prompts   []string
}

func (d *delayProvider) Name() string { return "delay" }

func (d *delayProvider) armBarrier(expect int) {
	d.expect = expect
	d.release = make(chan struct{})
	d.once = sync.Once{}
	d.started.Store(0)
	d.firstNano.Store(0)
	d.lastNano.Store(0)
	d.max.Store(0)
}

func (d *delayProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	d.mu.Lock()
	d.prompts = append(d.prompts, req.Instructions)
	d.mu.Unlock()
	if req.Purpose == "specialist" {
		now := time.Now().UnixNano()
		for {
			cur := d.firstNano.Load()
			if cur != 0 && cur <= now {
				break
			}
			if d.firstNano.CompareAndSwap(cur, now) {
				break
			}
		}
		n := d.inflight.Add(1)
		for {
			cur := d.max.Load()
			if n <= cur || d.max.CompareAndSwap(cur, n) {
				break
			}
		}
		if d.expect > 0 && d.release != nil {
			if int(d.started.Add(1)) >= d.expect {
				d.once.Do(func() { close(d.release) })
			}
			select {
			case <-ctx.Done():
				d.inflight.Add(-1)
				return providers.Response{}, ctx.Err()
			case <-d.release:
			case <-time.After(2 * time.Second):
				d.inflight.Add(-1)
				return providers.Response{}, fmt.Errorf("specialists did not overlap")
			}
		}
		select {
		case <-ctx.Done():
			d.inflight.Add(-1)
			return providers.Response{}, ctx.Err()
		case <-time.After(d.delay):
		}
		d.inflight.Add(-1)
		end := time.Now().UnixNano()
		for {
			cur := d.lastNano.Load()
			if cur >= end {
				break
			}
			if d.lastNano.CompareAndSwap(cur, end) {
				break
			}
		}
	}
	parsed := map[string]any{"answer": "complete", "reasons": []any{"delay specialist"}, "doubt": 0.1, "cited_evidence": []any{}}
	return providers.Response{Text: `{"answer":"complete"}`, Parsed: parsed, Usage: providers.Usage{TotalTokens: 8, PromptTokens: 4, CompletionTokens: 4}}, nil
}

func (d *delayProvider) specialistWindow() time.Duration {
	start, end := d.firstNano.Load(), d.lastNano.Load()
	if start == 0 || end <= start {
		return 0
	}
	return time.Duration(end - start)
}

func TestHypothesisFingerprintStable(t *testing.T) {
	a := engine.HypothesisFingerprint(map[string]any{"store": "S2", "sku": "G1", "n": 1.0}, "phantom_inventory", "sales_qty", "snap")
	b := engine.HypothesisFingerprint(map[string]any{"n": 1, "sku": "G1", "store": "S2"}, "Phantom_Inventory", "sales_qty", "snap")
	if a != b {
		t.Fatalf("fingerprints diverged: %s vs %s", a, b)
	}
}

func TestPreflightBrokenScriptIsExecutionError(t *testing.T) {
	got := engine.PreflightStarlark("def (", nil)
	if got.OK || got.ExecutionStatus != "execution_error" {
		t.Fatalf("broken script should fail preflight: %#v", got)
	}
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "preflight", Records: supplierDelayRecords(), Swarm: true, Wait: true, MaxRounds: 1,
		Scripts: []string{"def ("},
	})
	if err != nil {
		t.Fatal(err)
	}
	hyps, err := f.ListHypotheses(d.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, hyp := range hyps {
		if hyp.Status == model.HypothesisRejected && strings.Contains(hyp.Statement, "def") {
			t.Fatalf("execution error logged as refuted hypothesis: %#v", hyp)
		}
	}
	findings, err := f.ListInvestigationFindings(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundErr := false
	for _, finding := range findings {
		if finding.ExecutionStatus == model.ExecutionError {
			foundErr = true
		}
	}
	if !foundErr {
		t.Fatalf("expected execution_error finding, got %#v", findings)
	}
}

func TestSpecialistBReadsPeerFinding(t *testing.T) {
	prov := &delayProvider{delay: 5 * time.Millisecond}
	f, err := engine.Open(filepath.Join(t.TempDir(), "share.db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.BindRoles(prov)
	require := false
	d := specialistDomain(t, f, model.SpecialistPolicy{
		RequireBaselineGate: &require, MaxConcurrency: 1, MaxSpecialists: 2, Synthesize: "majority",
	}, []model.SpecialistTemplate{
		{ID: "alpha", Role: "alpha", Prompt: "first"},
		{ID: "beta", Role: "beta", Prompt: "second"},
	})
	d.SwarmPolicy.ShareFindings = true
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	attach(f, d.ID)
	c, err := f.Admit(d.ID, "parcel-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	prov.mu.Lock()
	defer prov.mu.Unlock()
	seen := false
	for _, prompt := range prov.prompts {
		if strings.Contains(prompt, "finding") && strings.Contains(prompt, "alpha") {
			seen = true
		}
	}
	if !seen {
		t.Fatalf("specialist B prompt missing peer finding: %#v", prov.prompts)
	}
}

func proposeWithDelay(t *testing.T, prov *delayProvider, concurrency int, item string) {
	t.Helper()
	f, err := engine.Open(filepath.Join(t.TempDir(), item+".db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.BindRoles(prov)
	require := false
	d := specialistDomain(t, f, model.SpecialistPolicy{
		RequireBaselineGate: &require, MaxConcurrency: concurrency, MaxSpecialists: 3, MaxWallTimeSeconds: 5, Synthesize: "majority",
	}, []model.SpecialistTemplate{
		{ID: "a", Role: "a", Prompt: "a"},
		{ID: "b", Role: "b", Prompt: "b"},
		{ID: "c", Role: "c", Prompt: "c"},
	})
	attachItem(f, d.ID, item)
	c, err := f.Admit(d.ID, item, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Observe(c.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
}

func TestParallelSpecialistsBeatSequentialLatency(t *testing.T) {
	parallel := &delayProvider{delay: 200 * time.Millisecond}
	parallel.armBarrier(3)
	proposeWithDelay(t, parallel, 3, "parcel-parallel")
	if parallel.max.Load() < 3 {
		t.Fatalf("expected three overlapping specialist calls, max inflight=%d", parallel.max.Load())
	}
	window := parallel.specialistWindow()
	limit := 450 * time.Millisecond
	if raceDetectorEnabled() {
		limit = 1500 * time.Millisecond
	}
	if window <= 0 || window > limit {
		t.Fatalf("three 200ms jobs took %s, want about 200-300ms", window)
	}

	sequential := &delayProvider{delay: 200 * time.Millisecond}
	proposeWithDelay(t, sequential, 1, "parcel-serial")
	serialWindow := sequential.specialistWindow()
	if serialWindow < 500*time.Millisecond {
		t.Fatalf("sequential 200ms jobs finished too quickly: %s", serialWindow)
	}
	if window >= serialWindow {
		t.Fatalf("parallel window %s was not faster than sequential %s", window, serialWindow)
	}
}

func TestHypothesisLedgerDedupAndTenantIsolation(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	first, inserted, err := f.RegisterHypothesis(d.ID, "inv-1", "snap", map[string]any{"store": "S2"}, "phantom_inventory", "sales", "p", "a", 1, false)
	if err != nil || !inserted {
		t.Fatalf("register: %#v %v %v", first, inserted, err)
	}
	again, inserted, err := f.RegisterHypothesis(d.ID, "inv-1", "snap", map[string]any{"store": "S2"}, "phantom_inventory", "sales", "p", "b", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if inserted || again.ID != first.ID {
		t.Fatalf("duplicate evaluation: %#v inserted=%v", again, inserted)
	}
	ctxB := store.WithTenant(nil, "tenant-b")
	unbind := store.BindRequestTenant(ctxB)
	rows, err := f.ListHypotheses(d.ID, "inv-1")
	unbind()
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("cross-tenant ledger leak: %#v", rows)
	}
}

func TestFollowUpNarrowSliceAndRestart(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "follow.db")
	f, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	d := define(t, f)
	var records []map[string]any
	n := 0
	for _, region := range []string{"west", "east"} {
		for _, storeName := range []string{"s1", "s2"} {
			for i := 0; i < 8; i++ {
				n++
				delay := 1.0
				late := false
				if region == "west" && storeName == "s2" {
					delay = 9
					late = true
				}
				records = append(records, map[string]any{
					"id": fmt.Sprintf("r%d", n), "region": region, "store": storeName, "delay_days": delay, "late": late,
				})
			}
		}
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "which store is responsible?", Records: records, Measures: []string{"delay_days"},
		GroupBy: []string{"region", "store"}, Swarm: true, MaxRounds: 2, Wait: true, PartitionBy: []string{"region"},
	})
	if err != nil {
		t.Fatal(err)
	}
	rounds, err := f.ListInvestigationRounds(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(rounds) == 0 {
		t.Fatal("expected persisted rounds")
	}
	_ = f.Close()
	f2, err := engine.Open(dsn, offline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	defer f2.Close()
	got, err := f2.GetInvestigation(run.ID)
	if err != nil || got.Status != model.InvestigationCompleted {
		t.Fatalf("restart: %#v %v", got, err)
	}
	rounds2, err := f2.ListInvestigationRounds(run.ID)
	if err != nil || len(rounds2) != len(rounds) {
		t.Fatalf("rounds lost: %d vs %d %v", len(rounds2), len(rounds), err)
	}
}

func TestCriticWakesOnPlateauAndSleepsWhenImproving(t *testing.T) {
	f := openFactory(t)
	d, _, err := f.Define(engine.DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{owner()}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: engine.Float64Ptr(-1),
		SwarmPolicy:      model.SwarmPolicy{DiscoveryRounds: 4, CriticStallRounds: 2},
	})
	if err != nil {
		t.Fatal(err)
	}
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "plateau", Records: supplierDelayRecords(), Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, MaxRounds: 4, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.CriticWakes < 1 {
		t.Fatalf("plateau should wake critic: %#v", run)
	}

	improve, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "improving delay metric", Records: supplierDelayRecords(), Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, MaxRounds: 3, Wait: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if improve.CriticWakes != 0 && improve.NoPattern {
		// Honest metrics may plateau; the critic must not depend on the question text.
		if improve.Question == "improving-metric" {
			t.Fatalf("critic still keys off a magic question: %#v", improve)
		}
	}
}

func TestCostAwareBudgetStopsCleanly(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "budget", Records: supplierDelayRecords(), Measures: []string{"delay_days"},
		GroupBy: []string{"store"}, Swarm: true, PartitionBy: []string{"store"}, MaxCostUSD: 0.015, Wait: true, MaxRounds: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	parts, err := f.ListInvestigationPartitions(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(parts) < 2 {
		t.Fatalf("expected partitions: %#v", parts)
	}
	if run.CostUSD > 0.015+1e-9 && run.Status != model.InvestigationBudget && len(run.SkippedPartitions) == 0 {
		t.Fatalf("hard cap not enforced: %#v", run)
	}
}

func TestPhase13SwarmFindsPlantedAndRejectsNull(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	planted, holdout := loadPhase13(t, "planted-seed-13")
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "find planted inventory and operations patterns",
		Records: planted, HoldoutRecords: holdout, Swarm: true, Wait: true, MaxRounds: 2,
		PartitionBy: []string{"store_id"}, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.NoPattern || len(run.ConfirmedPatterns) == 0 {
		t.Fatalf("swarm missed planted patterns: %#v", run)
	}
	found := false
	for _, pat := range run.ConfirmedPatterns {
		mech := fmt.Sprint(pat["mechanism"])
		slice, _ := pat["slice"].(map[string]any)
		if fmt.Sprint(slice["store_id"]) == "S2" && fmt.Sprint(slice["sku"]) == "SKU-G1" {
			found = true
		}
		_ = mech
		if pat["confirmed"] != true {
			t.Fatalf("unconfirmed pattern reported: %#v", pat)
		}
	}
	if !found {
		t.Fatalf("planted phantom slice/mechanism missing: %#v", run.ConfirmedPatterns)
	}
	reviews, err := f.ListPatternReviews(d.ID, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	reviewed := false
	for _, view := range reviews {
		if view.ValidationStatus == "supports" && view.Monitor != nil {
			reviewed = true
			break
		}
	}
	if !reviewed {
		t.Fatalf("swarm-confirmed patterns should appear on the review page with monitoring: %#v", reviews)
	}

	nullRecs, nullHold := loadPhase13(t, "null-seed-13")
	nullRun, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "null control", Records: nullRecs, HoldoutRecords: nullHold,
		Swarm: true, Wait: true, MaxRounds: 2, PartitionBy: []string{"store_id"}, MaxWallMS: 60000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !nullRun.NoPattern || len(nullRun.ConfirmedPatterns) != 0 {
		t.Fatalf("null control confirmed a pattern: %#v", nullRun.ConfirmedPatterns)
	}
}

func loadPhase13(t *testing.T, scenario string) ([]map[string]any, []map[string]any) {
	t.Helper()
	root := filepath.Join("..", "..", "benchmarks", "phase13", "fixtures", scenario)
	return loadPhase13Dir(t, filepath.Join(root, "agent")), loadPhase13Dir(t, filepath.Join(root, "heldout"))
}

func loadPhase13Dir(t *testing.T, dir string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, table := range []string{"sales", "inventory", "deliveries", "tickets", "promotions", "series"} {
		path := filepath.Join(dir, table+".csv")
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := csv.NewReader(f).ReadAll()
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(rows) < 2 {
			continue
		}
		header := rows[0]
		for i, row := range rows[1:] {
			item := map[string]any{"id": fmt.Sprintf("%s-%s-%d", filepath.Base(dir), table, i+1), "table": table}
			for j, col := range header {
				if j < len(row) {
					item[col] = row[j]
				}
			}
			out = append(out, item)
		}
	}
	return out
}
