package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func openProveIt(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "proveit.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestProveItCatalogCoversEveryDomain(t *testing.T) {
	catalog := ProveItCatalog()
	if len(catalog) < 16 {
		t.Fatalf("expected 12 phases plus phase 13 packs, got %d", len(catalog))
	}
	if err := CheckHoldoutCoverage(HoldoutManifest()); err != nil {
		t.Fatal(err)
	}
	if err := CheckHoldoutCoverage(HoldoutManifest()[:3]); err == nil {
		t.Fatal("missing holdout should fail")
	}
	for _, d := range PatternFindingDomains() {
		if !d.NullControls {
			t.Fatalf("%s missing null controls", d.ID)
		}
	}
}

func TestComputeLiftDirectionsAndZeroDenominator(t *testing.T) {
	up := ComputeLift("accuracy", true, 0.9, 0.8, []float64{0.9, 0.9}, []float64{0.8, 0.8})
	if up.Lift <= 0 {
		t.Fatalf("higher-is-better lift %#v", up)
	}
	down := ComputeLift("mae", false, 1.0, 2.0, []float64{1, 1}, []float64{2, 2})
	if down.Lift <= 0 {
		t.Fatalf("lower-is-better lift %#v", down)
	}
	zero := ComputeLift("mae", false, 0, 0, nil, nil)
	if zero.RelativeLift != 0 {
		t.Fatalf("zero denom %#v", zero)
	}
	neg := ComputeLift("accuracy", true, 0.5, 0, nil, nil)
	if neg.RelativeLift != 1 {
		t.Fatalf("positive lift over zero baseline %#v", neg)
	}
}

func TestSQLSliceSearchUsesSharedFDR(t *testing.T) {
	var records []map[string]any
	for i := 0; i < 40; i++ {
		records = append(records, map[string]any{"store_id": "S1", "category": "dairy", "outcome": 1.0})
	}
	for i := 0; i < 40; i++ {
		outcome := 0.0
		if i%2 == 0 {
			outcome = 1.0
		}
		records = append(records, map[string]any{"store_id": "S2", "category": "grocery", "outcome": outcome})
	}
	found := SQLSliceSearch(records, []string{"store_id", "category"}, "outcome", 0.05)
	if len(found) == 0 {
		t.Fatal("expected a significant slice")
	}
	if found[0]["correction"] != learning.DefaultCorrection {
		t.Fatalf("correction %#v", found[0])
	}
}

func TestConfirmDiscoveryUsesLedgerAndHoldout(t *testing.T) {
	f := openProveIt(t)
	discovery, holdout := plantedPhase13Records()
	agent := &cannedProvider{reply: map[string]any{"findings": []any{map[string]any{
		"mechanism": "phantom_inventory", "slice": map[string]any{"store_id": "S1", "sku": "SKU-D1"}, "measure": "sales_qty",
		"compare_with": "others", "statement": "SKU-D1 stopped selling at S1.",
	}}}}
	f.Provider, f.Roles.Worker = agent, agent
	result, err := f.ConfirmDiscovery("pattern-discovery", discovery, holdout)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(result.Detector, "engine.discovery.specialist") || strings.Contains(result.Detector, "pack_detector") {
		t.Fatalf("detector %s", result.Detector)
	}
	for _, row := range result.Confirmed {
		checks := map[string]bool{}
		for _, check := range row["checks"].([]findingCheck) {
			checks[check.Name] = check.Passed
		}
		if !checks["false_discovery"] || !checks["effect_size"] || !checks["holdout"] || !checks["replication"] {
			t.Fatalf("a confirmed finding must record the checks behind it: %#v", row)
		}
		if row["statement"] != "SKU-D1 stopped selling at S1." {
			t.Fatalf("a finding must say what the agent said: %v", row["statement"])
		}
		if row["path"] == discoveryPathDetector {
			t.Fatalf("a built-in check was reported as a discovery: %#v", row)
		}
	}
	base := result.DetectorBaseline
	if base == nil || base.Error != "" || base.Detector != discoveryPathDetector || len(base.Confirmed) == 0 {
		t.Fatalf("the built-in checks must be scored on their own: %#v", base)
	}
	if result.HypothesesTried < len(result.Candidates) {
		t.Fatalf("only %d comparisons were counted", result.HypothesesTried)
	}
	if len(result.Candidates) == 0 {
		t.Fatal("expected planted candidates")
	}
	if result.HypothesesTried == 0 {
		t.Fatal("hypothesis ledger was not used")
	}
	if len(result.Confirmed) == 0 {
		t.Fatalf("expected holdout confirmation: %#v", result)
	}
}

// Reporting the best of 40 stores is 40 comparisons, however few are reported.
func TestConfirmDiscoveryCountsEveryComparisonBehindAFinding(t *testing.T) {
	f := openProveIt(t)
	rows := func(from, to int) []map[string]any {
		var out []map[string]any
		start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
		for hour := from; hour < to; hour++ {
			for store := 0; store < 40; store++ {
				wait := 10 + float64((hour*7+store*13)%5)
				if store == 17 {
					wait += 15
				}
				out = append(out, map[string]any{"table": "visits", "ts": start.Add(time.Duration(hour) * time.Hour).Format(time.RFC3339), "store_id": fmt.Sprintf("S%02d", store), "wait": wait})
			}
		}
		return out
	}
	result, err := f.ConfirmDiscovery("pattern-discovery", rows(0, 48), rows(48, 72))
	if err != nil {
		t.Fatal(err)
	}
	if result.HypothesesTried < 40 {
		t.Fatalf("only %d comparisons were counted for %d candidates", result.HypothesesTried, len(result.Candidates))
	}
	for _, row := range result.Candidates {
		if row["hypotheses_tested"] != result.HypothesesTried || row["correction"] != discoveryCorrection {
			t.Fatalf("the correction must use every comparison: %#v", row)
		}
	}
	for _, row := range result.Confirmed {
		if fmt.Sprint(row["slice"]) != "map[store_id:S17]" {
			t.Fatalf("unexpected finding: %v %v", row["slice"], row["mechanism"])
		}
	}
	if len(result.Confirmed) == 0 {
		t.Fatal("the store that is really different must still be found")
	}
}

func TestConfirmDiscoveryNullHasNoConfirmed(t *testing.T) {
	f := openProveIt(t)
	null := nullPhase13Records()
	result, err := f.ConfirmDiscovery("pattern-discovery", null, null)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Confirmed) != 0 {
		t.Fatalf("null confirmed %#v", result.Confirmed)
	}
}

func TestFDRGateBoundariesAndRecall(t *testing.T) {
	required := []string{"pattern-discovery"}
	pass := trialsFor("pattern-discovery", 8, 0, 3, 3)
	report := EvaluateFDRGate(pass, required, 8, 0.05, 0.5)
	if !report.Passed {
		t.Fatalf("expected pass %#v", report)
	}
	equal := trialsFor("pattern-discovery", 8, 0, 3, 3)
	// 1 of 20 confirmed false => FDR 0.05 if we set confirmed/false carefully.
	equal[0].Confirmed = 20
	equal[0].FalseDiscoveries = 1
	for i := 1; i < 8; i++ {
		equal[i].Confirmed = 0
		equal[i].FalseDiscoveries = 0
	}
	eqReport := EvaluateFDRGate(equal, required, 8, 0.05, 0.5)
	if eqReport.Domains["pattern-discovery"].FDR > 0.05+1e-12 {
		t.Fatalf("equal boundary %#v", eqReport)
	}
	fail := trialsFor("pattern-discovery", 8, 1, 3, 3)
	failReport := EvaluateFDRGate(fail, required, 8, 0.05, 0.5)
	if failReport.Passed {
		t.Fatal("noisy detector should fail")
	}
	silent := trialsFor("pattern-discovery", 8, 0, 3, 0)
	silentReport := EvaluateFDRGate(silent, required, 8, 0.05, 0.5)
	if silentReport.Passed {
		t.Fatal("silent detector should fail recall")
	}
	missing := EvaluateFDRGate(pass[:2], required, 8, 0.05, 0.5)
	if missing.Passed {
		t.Fatal("missing trials should fail closed")
	}
	errTrials := trialsFor("pattern-discovery", 8, 0, 3, 3)
	errTrials[0].Errors = 1
	if EvaluateFDRGate(errTrials, required, 8, 0.05, 0.5).Passed {
		t.Fatal("errors should fail closed")
	}
}

func TestFDRGateCountsFalseFindsOnPlantedTrials(t *testing.T) {
	trials := trialsFor("pattern-discovery", 60, 0, 3, 3)
	for i := range trials {
		if trials[i].Kind == "planted" {
			trials[i].Confirmed = trials[i].TrueHits + 1
			trials[i].FalseDiscoveries = 1
		}
	}
	report := EvaluateFDRGate(trials, []string{"pattern-discovery"}, 60, 0.05, 0.5)
	score := report.Domains["pattern-discovery"]
	if report.Passed || score.NullFDR != 0 || score.PlantedFDR <= 0.05 || !strings.Contains(score.Reason, "planted trials") {
		t.Fatalf("false finds beside a planted pattern must fail the gate: %#v", report)
	}
}

func TestFDRGateOneDomainBlocksPooledPass(t *testing.T) {
	required := []string{"pattern-discovery", "incident-rca"}
	trials := append(trialsFor("pattern-discovery", 8, 0, 3, 3), trialsFor("incident-rca", 8, 1, 3, 3)...)
	report := EvaluateFDRGate(trials, required, 8, 0.05, 0.5)
	if report.Passed {
		t.Fatal("one failing domain must block even if pooled looks fine")
	}
	if report.Domains["incident-rca"].Passed {
		t.Fatal("incident-rca should fail")
	}
}

func TestReleaseHoldoutRejectsStaleReuseAndPostViewChange(t *testing.T) {
	f := openProveIt(t)
	parts := map[string]any{"prompts": "v1", "thresholds": 0.05}
	freeze, err := f.FreezeRelease("v1.3.0", parts)
	if err != nil {
		t.Fatal(err)
	}
	results := map[string]any{"domains": map[string]any{}}
	for _, d := range ProveItCatalog() {
		results["domains"].(map[string]any)[d.ID] = map[string]any{"score": 1}
	}
	ok, err := f.EvaluateReleaseHoldout("v1.3.0", freeze.ConfigHash, results, []int{13}, 99)
	if err != nil || ok["passed"] != true {
		t.Fatalf("fresh holdout %#v %v", ok, err)
	}
	stale, _ := f.EvaluateReleaseHoldout("v1.3.0", freeze.ConfigHash, map[string]any{"stale": true, "domains": results["domains"]}, nil, 99)
	if stale["passed"] == true {
		t.Fatal("stale should fail")
	}
	reused, _ := f.EvaluateReleaseHoldout("v1.3.0", freeze.ConfigHash, results, []int{99}, 99)
	if reused["passed"] == true {
		t.Fatal("reused seed should fail")
	}
	changed, _ := f.EvaluateReleaseHoldout("v1.3.0", freeze.ConfigHash, map[string]any{"viewed_then_changed": true, "domains": results["domains"]}, nil, 101)
	if changed["passed"] == true {
		t.Fatal("post-view change should fail")
	}
	if _, err := f.AccessSealedHoldout("owner-1", "pattern-discovery", "holdout", "tuning"); err == nil {
		t.Fatal("tuning must not read sealed holdouts")
	}
	if _, err := f.AccessSealedHoldout("owner-1", "pattern-discovery", "holdout", "release_eval"); err != nil {
		t.Fatal(err)
	}
}

func trialsFor(domain string, n, falseEach, planted, hits int) []FDRTrial {
	var out []FDRTrial
	for i := 0; i < n; i++ {
		confirmed := 0
		if falseEach > 0 {
			confirmed = falseEach
		}
		out = append(out, FDRTrial{
			DomainID: domain, Seed: 100 + i, Kind: "null", Confirmed: confirmed,
			FalseDiscoveries: falseEach, Candidates: confirmed,
		})
	}
	out = append(out, FDRTrial{DomainID: domain, Seed: 7, Kind: "planted", Planted: planted, TrueHits: hits, Confirmed: hits})
	return out
}

func plantedPhase13Records() (discovery, holdout []map[string]any) {
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	add := func(dst *[]map[string]any, hour int, zeroSales bool) {
		ts := start.Add(time.Duration(hour) * time.Hour).Format("2006-01-02T15:04:05Z")
		qty := 5.0
		if zeroSales {
			qty = 0
		}
		*dst = append(*dst,
			map[string]any{"table": "sales", "ts": ts, "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "sales_qty": qty},
			map[string]any{"table": "inventory", "ts": ts, "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "on_hand": 12.0},
		)
	}
	for hour := 0; hour < 72; hour++ {
		add(&discovery, hour, hour >= 10)
	}
	for hour := 72; hour < 96; hour++ {
		add(&holdout, hour, true)
	}
	return discovery, holdout
}

func nullPhase13Records() []map[string]any {
	start := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	var rows []map[string]any
	for hour := 0; hour < 48; hour++ {
		ts := start.Add(time.Duration(hour) * time.Hour).Format("2006-01-02T15:04:05Z")
		rows = append(rows,
			map[string]any{"table": "sales", "ts": ts, "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "sales_qty": 4.0 + float64(hour%3)},
			map[string]any{"table": "inventory", "ts": ts, "store_id": "S1", "category": "dairy", "sku": "SKU-D1", "on_hand": 10.0},
			map[string]any{"table": "series", "ts": ts, "series_id": "chain-demand", "value": 40.0 + float64(hour%2)},
			map[string]any{"table": "tickets", "ts": ts, "store_id": "S1", "pos_version": "pos-3.1", "ticket_count": 1.0, "service_node": "pos-gateway"},
			map[string]any{"table": "deliveries", "ts": ts, "supplier_id": "SUP-A", "promised_lead_hours": 20.0, "actual_lead_hours": 20.0, "store_id": "S1"},
			map[string]any{"table": "promotions", "ts": ts, "store_id": "S1", "category": "dairy", "promo_flag": 0.0, "discount": 1.0},
		)
	}
	_ = fmt.Sprintf("%d", len(rows))
	return rows
}

// cannedProvider gives the same answer every time.
type cannedProvider struct{ reply map[string]any }

func (*cannedProvider) Name() string { return "canned" }

func (p *cannedProvider) Complete(context.Context, providers.Request) (providers.Response, error) {
	return providers.Response{Parsed: p.reply}, nil
}

// A rate made of two tables is measured the same way on the later rows, by the
// holdout check, the replication, and the swarm.
func TestAComputedFindingIsConfirmedOnLaterRows(t *testing.T) {
	rows := func(from, to int, late float64) []map[string]any {
		var out []map[string]any
		start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
		for day := from; day < to; day++ {
			at := start.AddDate(0, 0, day).Format("2006-01-02")
			for depot := 0; depot < 6; depot++ {
				sent := float64(100 + 40*depot + (day*7+depot*3)%11)
				rate := 0.05 + float64((day*5+depot*7)%9)/1000
				if depot == 1 && day >= 50 {
					rate += late
				}
				name := fmt.Sprintf("D%d", depot)
				out = append(out, map[string]any{"table": "sent", "id": fmt.Sprintf("s%d-%d", day, depot), "ts": at, "depot": name, "parcels": sent},
					map[string]any{"table": "late", "id": fmt.Sprintf("l%d-%d", day, depot), "ts": at, "depot": name, "parcels_late": sent * rate})
			}
		}
		return out
	}
	query := "SELECT s.depot, s.ts AS day, l.parcels_late / s.parcels AS late_rate FROM sent s JOIN late l ON l.depot = s.depot AND l.ts = s.ts"
	agent := &cannedProvider{reply: map[string]any{"findings": []any{map[string]any{
		"mechanism": "late_deliveries", "slice": map[string]any{"depot": "D1"}, "measure": "late_rate", "compare_with": "past",
		"statement": "D1 started delivering late.", "values": map[string]any{"sql": query},
	}}}}
	f := openProveIt(t)
	f.Provider, f.Roles.Worker = agent, agent
	for name, want := range map[string]struct {
		later     float64
		confirmed int
	}{"it lasts": {0.1, 1}, "it is gone": {0, 0}} {
		discovery, holdout := rows(0, 100, 0.1), rows(100, 125, want.later)
		result, err := f.ConfirmDiscovery("pattern-discovery", discovery, holdout)
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Candidates) != 1 || len(result.Confirmed) != want.confirmed || result.Candidates[0]["query"] != query {
			t.Fatalf("%s: %#v", name, result.Candidates)
		}
		_, found, err := f.RunDiscoverySpecialist(context.Background(), model.Domain{ID: "pattern-discovery"}, InvestigationRequest{Question: "what changed"}, discovery, "all")
		if err != nil || len(found) != 1 {
			t.Fatalf("%s: %#v %v", name, found, err)
		}
		verdicts := f.confirmSwarmPatternVerdicts(context.Background(), model.Domain{ID: "pattern-discovery"}, model.InvestigationRun{ID: "run-" + name, DomainID: "pattern-discovery"}, "snap-"+name, found, discovery, holdout, model.DatasetSnapshot{}, InvestigationRequest{})
		if len(verdicts) != 1 || verdicts[0]["confirmed"] != (want.confirmed == 1) {
			t.Fatalf("%s: %#v", name, verdicts)
		}
	}
}
