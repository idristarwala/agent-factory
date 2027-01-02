package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func swarmSealFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "swarm-seal.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func swarmSealDomain(t *testing.T, f *Factory) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "discover", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "clerk"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		RandomReviewRate: Float64Ptr(-1),
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func mapsToDiscovery(records []map[string]any) []discovery.Record {
	out := make([]discovery.Record, 0, len(records))
	for _, rec := range records {
		out = append(out, discovery.Record{ID: fmt.Sprint(rec["id"]), Fields: rec})
	}
	return out
}

func holdoutLeakCases(t *testing.T, f *Factory, domainID string) {
	t.Helper()
	advance := false
	for i := 0; i < 16; i++ {
		_, err := f.AdmitCase(AdmitOptions{
			DomainID: domainID, ItemID: fmt.Sprintf("disc-%d", i), AutoAdvance: &advance,
			Input: map[string]any{
				"store": "north", "supplier": "acme", "holdout_only": "no",
				"delay_days": 1.0, "late": false,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 12; i++ {
		_, err := f.AdmitCase(AdmitOptions{
			DomainID: domainID, ItemID: fmt.Sprintf("hold-%d", i), AutoAdvance: &advance,
			Input: map[string]any{
				"store": "south", "supplier": "holdco", "holdout_only": "yes",
				"delay_days": 20.0, "late": true,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSwarmSearchIgnoresHoldoutWhenRecordsNil(t *testing.T) {
	f := swarmSealFactory(t)
	d := swarmSealDomain(t, f)
	holdoutLeakCases(t, f, d.ID)

	var discoveryRows []map[string]any
	for i := 0; i < 16; i++ {
		discoveryRows = append(discoveryRows, map[string]any{
			"id": fmt.Sprintf("disc-%d", i), "store": "north", "supplier": "acme",
			"delay_days": 1.0, "late": false, "holdout_only": "no",
		})
	}
	var holdoutRows []map[string]any
	for i := 0; i < 12; i++ {
		holdoutRows = append(holdoutRows, map[string]any{
			"id": fmt.Sprintf("hold-%d", i), "store": "south", "supplier": "holdco",
			"delay_days": 20.0, "late": true, "holdout_only": "yes",
		})
	}
	run := model.InvestigationRun{
		ID: "inv-holdout-nil", DomainID: d.ID, Question: "find delay patterns",
		Status: model.InvestigationRunning, State: model.InvestigationRunning,
		Measures: []string{"delay_days"}, GroupBy: []string{"store", "supplier", "holdout_only"},
		Swarm: true, MaxRounds: 2, CreatedAt: f.Clock.NowISO(), UpdatedAt: f.Clock.NowISO(),
	}
	if err := f.save("investigation_run", run.ID, run); err != nil {
		t.Fatal(err)
	}
	got, err := f.runSwarmInvestigation(context.Background(), run, InvestigationRequest{
		DomainID: d.ID, Question: run.Question, Records: nil, Measures: run.Measures,
		GroupBy: run.GroupBy, Swarm: true, MaxRounds: 2,
	}, mapsToDiscovery(append(append([]map[string]any{}, discoveryRows...), holdoutRows...)), model.DatasetSnapshot{}, mapsToDiscovery(discoveryRows), mapsToDiscovery(holdoutRows))
	if err != nil {
		t.Fatal(err)
	}
	findings, err := f.ListInvestigationFindings(got.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, finding := range findings {
		if fmt.Sprint(finding.Slice["holdout_only"]) == "yes" || fmt.Sprint(finding.Slice["supplier"]) == "holdco" {
			t.Fatalf("req.Records==nil leaked holdout pattern: %#v", finding)
		}
	}
	for _, pat := range got.ConfirmedPatterns {
		slice, _ := pat["slice"].(map[string]any)
		if fmt.Sprint(slice["holdout_only"]) == "yes" || fmt.Sprint(slice["supplier"]) == "holdco" {
			t.Fatalf("req.Records==nil confirmed holdout pattern: %#v", pat)
		}
	}
}

func TestSwarmCrashResumeSkipsCompletedPartitionsInRound(t *testing.T) {
	f := swarmSealFactory(t)
	d := swarmSealDomain(t, f)
	records := []map[string]any{}
	for i := 0; i < 8; i++ {
		records = append(records,
			map[string]any{"id": fmt.Sprintf("w%d", i), "region": "west", "store": "s1", "delay_days": 1.0},
			map[string]any{"id": fmt.Sprintf("e%d", i), "region": "east", "store": "s2", "delay_days": 9.0},
		)
	}
	run := model.InvestigationRun{
		ID: "inv-resume", DomainID: d.ID, Question: "resume",
		Status: model.InvestigationRunning, State: model.InvestigationRunning,
		Measures: []string{"delay_days"}, GroupBy: []string{"region", "store"},
		Swarm: true, MaxRounds: 2, PartitionBy: []string{"region"}, CurrentRound: 2,
		CreatedAt: f.Clock.NowISO(), UpdatedAt: f.Clock.NowISO(),
	}
	if err := f.save("investigation_run", run.ID, run); err != nil {
		t.Fatal(err)
	}
	if err := f.Store.PutRound(model.InvestigationRound{
		ID: "rnd-1", InvestigationID: run.ID, Round: 1, CreatedAt: f.Clock.NowISO(),
	}); err != nil {
		t.Fatal(err)
	}
	parts := f.ensurePartitions(run, InvestigationRequest{PartitionBy: []string{"region"}, PartitionKind: "dimension"}, records)
	if len(parts) < 2 {
		t.Fatalf("partitions: %#v", parts)
	}
	kept := parts[0]
	kept.Findings = []map[string]any{{"sentinel": "keep-me"}}
	kept.Status = "completed"
	kept.Round = 2
	if err := f.Store.PutPartition(kept); err != nil {
		t.Fatal(err)
	}
	other := parts[1]
	other.Status = "completed"
	other.Round = 1
	other.Findings = []map[string]any{{"round": 1}}
	if err := f.Store.PutPartition(other); err != nil {
		t.Fatal(err)
	}

	resumed, err := f.runSwarmInvestigation(context.Background(), run, InvestigationRequest{
		DomainID: d.ID, Question: "resume", Records: records, Measures: []string{"delay_days"},
		GroupBy: []string{"region", "store"}, Swarm: true, MaxRounds: 2, PartitionBy: []string{"region"},
	}, mapsToDiscovery(records), model.DatasetSnapshot{}, mapsToDiscovery(records), nil)
	if err != nil {
		t.Fatal(err)
	}
	after, err := f.Store.ListPartitions(resumed.ID)
	if err != nil {
		t.Fatal(err)
	}
	foundKept, reranOther := false, false
	for _, part := range after {
		if part.PartitionKey == kept.PartitionKey {
			foundKept = true
			if len(part.Findings) == 0 || fmt.Sprint(part.Findings[0]["sentinel"]) != "keep-me" {
				t.Fatalf("resume re-ran a partition already completed in this round: %#v", part)
			}
		}
		if part.PartitionKey == other.PartitionKey && part.Status == "completed" && part.Round == 2 {
			reranOther = true
		}
	}
	if !foundKept {
		t.Fatal("completed partition disappeared")
	}
	if !reranOther {
		t.Fatalf("resume did not finish the unfinished partition in round 2: %#v", after)
	}
}

func TestConfirmSwarmPatternsUsesLedgerFamily(t *testing.T) {
	f := swarmSealFactory(t)
	d := swarmSealDomain(t, f)
	discoveryRows, holdoutRows := gateRecords(30, 6), gateRecords(30, 6)
	hit := gateHit("S2")
	hit.QueryKind, hit.Effect, hit.Support, hit.PValue, hit.Measure = "tool", 6, 30, 1e-6, "value"
	run := model.InvestigationRun{ID: "inv-family", DomainID: d.ID}
	if _, _, err := f.RegisterHypothesis(d.ID, run.ID, "snap", hit.Slice, hit.Mechanism, "value", "lead", "a", 1, false); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 9; i++ {
		slice := map[string]any{"store_id": fmt.Sprintf("X%d", i)}
		if _, _, err := f.RegisterHypothesis(d.ID, run.ID, "snap", slice, "slice_difference", "value", "noise", "a", 1, false); err != nil {
			t.Fatal(err)
		}
	}
	got := f.confirmSwarmPatterns(context.Background(), d, run, "snap", []detectedPattern{hit}, discoveryRows, holdoutRows, model.DatasetSnapshot{}, InvestigationRequest{Measures: []string{"value"}})
	family, err := f.Store.CountTriedHypotheses(d.ID, run.ID)
	if err != nil {
		t.Fatal(err)
	}
	if family < 10 {
		t.Fatalf("family = %d", family)
	}
	padded := make([]float64, family)
	padded[0] = hit.PValue
	for i := 1; i < family; i++ {
		padded[i] = 1
	}
	want := learning.AdjustPValues(padded, "benjamini_yekutieli")[0]
	alone := learning.AdjustPValues([]float64{hit.PValue}, "benjamini_yekutieli")[0]
	var adjusted float64
	if len(got) > 0 {
		adjusted, _ = got[0]["adjusted_p"].(float64)
	} else {
		row, err := f.Store.GetHypothesisByFingerprint(d.ID, "snap", HypothesisFingerprint(hit.Slice, hit.Mechanism, "value", "snap"))
		if err != nil || row == nil {
			t.Fatalf("missing ledger row: %v", err)
		}
		adjusted = row.AdjustedP
	}
	if adjusted+1e-12 < want-1e-9 {
		t.Fatalf("adjusted p %g < family-adjusted %g (singleton %g, family %d, confirmed=%#v)", adjusted, want, alone, family, got)
	}
	if adjusted <= alone+1e-15 {
		t.Fatalf("adjusted p %g ignored family %d; singleton is %g", adjusted, family, alone)
	}
}

func confirmedKeys(patterns []map[string]any) map[string]bool {
	out := map[string]bool{}
	for _, pat := range patterns {
		out[fmt.Sprintf("%v|%v|%v|%v", pat["mechanism"], pat["slice"], pat["event_over"], pat["confirmed"])] = true
	}
	return out
}

func sameConfirmed(a, b []map[string]any) bool {
	left, right := confirmedKeys(a), confirmedKeys(b)
	if len(left) != len(right) {
		return false
	}
	for key := range left {
		if !right[key] {
			return false
		}
	}
	return true
}

func resumeAfterLastRound(t *testing.T, f *Factory, run model.InvestigationRun, req InvestigationRequest, records, discoveryRows, holdoutRows []map[string]any) model.InvestigationRun {
	t.Helper()
	run.Status, run.State = model.InvestigationRunning, model.InvestigationRunning
	run.ConfirmedPatterns = nil
	run.Patterns = nil
	run.NoPattern = false
	run.FinishedAt = ""
	run.StopReason = ""
	if err := f.save("investigation_run", run.ID, run); err != nil {
		t.Fatal(err)
	}
	got, err := f.runSwarmInvestigation(context.Background(), run, req, mapsToDiscovery(records), model.DatasetSnapshot{ID: run.SnapshotID}, mapsToDiscovery(discoveryRows), mapsToDiscovery(holdoutRows))
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestSwarmRestartKeepsEventOverConfirmation(t *testing.T) {
	f := swarmSealFactory(t)
	d, _, err := f.Define(DefineInput{
		Goal: "find patterns", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
		Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
		PatternVocab: model.PatternVocab{
			SliceKeys: []string{"store_id"}, Mechanisms: []string{"ticket_burst"},
			Detectors: []model.PatternDetector{{Mechanism: "ticket_burst", GroupBy: []string{"store_id"}, Metric: "ticket_count", Rule: "threshold_cross", Threshold: 8, MinRun: 3}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	discoveryRows, holdoutRows := ticketRows(1, 9)
	for i := range discoveryRows {
		discoveryRows[i]["id"] = fmt.Sprintf("d-%d", i)
	}
	for i := range holdoutRows {
		holdoutRows[i]["id"] = fmt.Sprintf("h-%d", i)
	}
	records := append(append([]map[string]any{}, discoveryRows...), holdoutRows...)
	req := InvestigationRequest{
		DomainID: d.ID, Question: "ticket burst", Records: records, HoldoutRecords: holdoutRows,
		Measures: []string{"ticket_count"}, GroupBy: []string{"store_id"},
		Swarm: true, Wait: true, MaxRounds: 3,
	}
	run, err := f.StartInvestigation(req)
	if err != nil {
		t.Fatal(err)
	}
	if run.NoPattern || len(run.ConfirmedPatterns) == 0 {
		t.Fatalf("event that is over should confirm without a restart: %#v", run)
	}
	foundEvent := false
	for _, pat := range run.ConfirmedPatterns {
		if pat["event_over"] == true {
			foundEvent = true
		}
	}
	if !foundEvent {
		t.Fatalf("expected event_over confirmation: %#v", run.ConfirmedPatterns)
	}
	resumed := resumeAfterLastRound(t, f, run, req, records, discoveryRows, holdoutRows)
	if !sameConfirmed(resumed.ConfirmedPatterns, run.ConfirmedPatterns) {
		t.Fatalf("restart changed confirmed patterns:\n before %#v\n after %#v", run.ConfirmedPatterns, resumed.ConfirmedPatterns)
	}
}

type sqlSwarmProvider struct{}

func (sqlSwarmProvider) Name() string { return "sql-swarm" }

func (sqlSwarmProvider) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	plan := map[string]any{
		"kind": "sql", "measure": "value",
		"sql": "SELECT sql_group, AVG(CAST(value AS REAL)) AS effect, COUNT(*) AS n FROM records GROUP BY sql_group",
	}
	raw, _ := json.Marshal(plan)
	return providers.Response{Text: string(raw), Parsed: plan}, nil
}

func TestSwarmRestartKeepsSQLConfirmation(t *testing.T) {
	prov := sqlSwarmProvider{}
	f, err := Open(filepath.Join(t.TempDir(), "sql-restart.db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.BindRoles(prov)
	d := swarmSealDomain(t, f)
	var discoveryRows, holdoutRows []map[string]any
	for i := 0; i < 24; i++ {
		discoveryRows = append(discoveryRows,
			map[string]any{"id": fmt.Sprintf("a-%d", i), "group": "a", "value": 1.0},
			map[string]any{"id": fmt.Sprintf("b-%d", i), "group": "b", "value": 20.0},
		)
		holdoutRows = append(holdoutRows,
			map[string]any{"id": fmt.Sprintf("ha-%d", i), "group": "a", "value": 1.0},
			map[string]any{"id": fmt.Sprintf("hb-%d", i), "group": "b", "value": 20.0},
		)
	}
	records := append(append([]map[string]any{}, discoveryRows...), holdoutRows...)
	req := InvestigationRequest{
		DomainID: d.ID, Question: "sql groups", Records: records, HoldoutRecords: holdoutRows,
		Measures: []string{"value"}, GroupBy: []string{"group"},
		Swarm: true, Wait: true, MaxRounds: 3,
	}
	run, err := f.StartInvestigation(req)
	if err != nil {
		t.Fatal(err)
	}
	if len(run.ConfirmedPatterns) == 0 {
		t.Fatalf("SQL finding should confirm without a restart: %#v", run)
	}
	resumed := resumeAfterLastRound(t, f, run, req, records, discoveryRows, holdoutRows)
	if !sameConfirmed(resumed.ConfirmedPatterns, run.ConfirmedPatterns) {
		t.Fatalf("restart changed SQL confirmation:\n before %#v\n after %#v", run.ConfirmedPatterns, resumed.ConfirmedPatterns)
	}
}

type roundAwareProvider struct {
	failAfter int32
	hangAfter int32
	calls     atomic.Int32
}

func (p *roundAwareProvider) Name() string { return "round-aware" }

func (p *roundAwareProvider) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != "discovery_specialist" {
		return providers.Response{Parsed: map[string]any{"answer": "complete"}}, nil
	}
	n := p.calls.Add(1)
	if p.hangAfter > 0 && n > p.hangAfter {
		<-ctx.Done()
		return providers.Response{}, ctx.Err()
	}
	if p.failAfter > 0 && n > p.failAfter {
		return providers.Response{}, fmt.Errorf("discovery model unavailable")
	}
	plan := map[string]any{"kind": "starlark", "starlark": "result = []"}
	raw, _ := json.Marshal(plan)
	return providers.Response{Text: string(raw), Parsed: plan}, nil
}

func TestSwarmLastRoundTimeoutIsBudgetNotFailure(t *testing.T) {
	prov := &roundAwareProvider{hangAfter: 1000}
	f, err := Open(filepath.Join(t.TempDir(), "timeout.db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.BindRoles(prov)
	d := swarmSealDomain(t, f)
	records := supplierDelayRecordsEngine()
	// Finish two rounds, then hang until the wall clock expires.
	probe := &roundAwareProvider{}
	probeFactory, err := Open(filepath.Join(t.TempDir(), "probe.db"), probe, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	probeFactory.Roles = providers.BindRoles(probe)
	probeDomain := swarmSealDomain(t, probeFactory)
	if _, err := probeFactory.StartInvestigation(InvestigationRequest{
		DomainID: probeDomain.ID, Question: "probe", Records: records, Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, Wait: true, MaxRounds: 2, MaxWallMS: 20000,
	}); err != nil {
		t.Fatal(err)
	}
	_ = probeFactory.Close()
	prov.hangAfter = probe.calls.Load()
	run, err := f.StartInvestigation(InvestigationRequest{
		DomainID: d.ID, Question: "timeout last round", Records: records, Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, Wait: true, MaxRounds: 3, MaxWallMS: 4000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status != model.InvestigationBudget || run.StopReason != "max_wall_time" {
		t.Fatalf("last-round timeout should stop on the time limit, got status=%s stop=%s error=%s", run.Status, run.StopReason, run.Error)
	}
}

func TestSwarmLastRoundErrorKeepsEarlierSearch(t *testing.T) {
	prov := &roundAwareProvider{failAfter: 1000}
	f, err := Open(filepath.Join(t.TempDir(), "error.db"), prov, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.BindRoles(prov)
	d := swarmSealDomain(t, f)
	records := supplierDelayRecordsEngine()
	probe := &roundAwareProvider{}
	probeFactory, err := Open(filepath.Join(t.TempDir(), "probe-err.db"), probe, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	probeFactory.Roles = providers.BindRoles(probe)
	probeDomain := swarmSealDomain(t, probeFactory)
	if _, err := probeFactory.StartInvestigation(InvestigationRequest{
		DomainID: probeDomain.ID, Question: "probe", Records: records, Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, Wait: true, MaxRounds: 2, MaxWallMS: 20000,
	}); err != nil {
		t.Fatal(err)
	}
	_ = probeFactory.Close()
	prov.failAfter = probe.calls.Load()
	run, err := f.StartInvestigation(InvestigationRequest{
		DomainID: d.ID, Question: "error last round", Records: records, Measures: []string{"delay_days"},
		GroupBy: []string{"supplier"}, Swarm: true, Wait: true, MaxRounds: 3, MaxWallMS: 20000,
	})
	if err != nil {
		t.Fatal(err)
	}
	if run.Status == model.InvestigationFailed {
		t.Fatalf("an error in the last round must not fail a run whose earlier rounds searched: %#v", run)
	}
}

func supplierDelayRecordsEngine() []map[string]any {
	var out []map[string]any
	n := 0
	for _, storeName := range []string{"north", "south", "east"} {
		for _, supplier := range []string{"acme", "delayco"} {
			for i := 0; i < 8; i++ {
				n++
				delay := 1.0 + float64(i%2)
				late := false
				if supplier == "delayco" {
					delay = 9.0 + float64(i%3)
					late = true
				}
				out = append(out, map[string]any{
					"id": fmt.Sprintf("d%d", n), "store": storeName, "supplier": supplier,
					"delay_days": delay, "late": late,
				})
			}
		}
	}
	return out
}
