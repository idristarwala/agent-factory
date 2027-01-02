package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

const (
	ProveItFDRMax           = 0.05
	ProveItMinNullTrials    = 60
	ProveItMinPlantedRecall = 0.5
	ProveItKindBaseline     = "baseline"
	ProveItKindHoldout      = "holdout"
	ProveItKindFDR          = "fdr_gate"
	ProveItKindRelease      = "release_gate"
)

// ProveItDomain is one benchmark domain that must carry a sealed holdout.
type ProveItDomain struct {
	ID             string   `json:"id"`
	Phase          int      `json:"phase"`
	Pack           string   `json:"pack,omitempty"`
	PatternFinding bool     `json:"pattern_finding"`
	Chronological  bool     `json:"chronological"`
	GroupBy        string   `json:"group_by,omitempty"`
	Tasks          []string `json:"tasks"`
	License        string   `json:"license,omitempty"`
	Redistribute   bool     `json:"redistribute_in_git"`
	NullControls   bool     `json:"null_controls"`
}

// DiscoveryConfirmResult is the Agent Factory discovery and confirmation path.
type DiscoveryConfirmResult struct {
	DomainID        string                          `json:"domain_id"`
	Candidates      []map[string]any                `json:"candidates"`
	Confirmed       []map[string]any                `json:"confirmed"`
	HypothesesTried int                             `json:"hypotheses_tried"`
	Correction      string                          `json:"correction"`
	Alpha           float64                         `json:"alpha"`
	HoldoutSplitID  string                          `json:"holdout_split_id,omitempty"`
	Detector        string                          `json:"detector"`
	Recovered       bool                            `json:"recovered,omitempty"`
	Recovery        string                          `json:"recovery,omitempty"`
	OriginalError   string                          `json:"original_error,omitempty"`
	Path            string                          `json:"path,omitempty"`
	Fallback        string                          `json:"fallback_reason,omitempty"`
	StopReason      string                          `json:"stop_reason,omitempty"`
	Turns           int                             `json:"turns,omitempty"`
	BySource        map[string]DiscoverySourceScore `json:"by_source,omitempty"`
	// DetectorBaseline is what the pack's own checks find on the same rows. It runs
	// after the agents finish and is never part of their result.
	DetectorBaseline *DetectorBaselineResult `json:"detector_baseline,omitempty"`
}

// DetectorBaselineResult is the fixed-detector score to compare the agents with.
type DetectorBaselineResult struct {
	Detector        string           `json:"detector"`
	Candidates      []map[string]any `json:"candidates"`
	Confirmed       []map[string]any `json:"confirmed"`
	HypothesesTried int              `json:"hypotheses_tried"`
	Error           string           `json:"error,omitempty"`
}

// DiscoverySourceScore is planted-pattern confirmation counted by finding source.
// Recall and FDR need labels, so the benchmark harness fills those in. The engine
// reports the confirmed findings that belong to each source.
type DiscoverySourceScore struct {
	Confirmed int              `json:"confirmed"`
	Findings  []map[string]any `json:"findings"`
}

// FDRTrial is one null or planted trial after confirmation.
type FDRTrial struct {
	DomainID         string  `json:"domain_id"`
	Seed             int     `json:"seed"`
	Kind             string  `json:"kind"`
	Candidates       int     `json:"candidates"`
	Confirmed        int     `json:"confirmed"`
	FalseDiscoveries int     `json:"false_discoveries"`
	TrueHits         int     `json:"true_hits"`
	Planted          int     `json:"planted"`
	Abstentions      int     `json:"abstentions"`
	Duplicates       int     `json:"duplicates"`
	TimestampOnly    int     `json:"timestamp_only"`
	Errors           int     `json:"errors"`
	HypothesesTried  int     `json:"hypotheses_tried"`
	FDP              float64 `json:"false_discovery_proportion"`
	// CaseIDs and InvestigationID name the work behind the trial. Its scores are
	// written to the traces of that work.
	CaseIDs         []string `json:"case_ids,omitempty"`
	InvestigationID string   `json:"investigation_id,omitempty"`
	TraceID         string   `json:"trace_id,omitempty"`
	CostUSD         float64  `json:"cost_usd,omitempty"`
}

// FDRGateReport is the release-blocking false-discovery result.
type FDRGateReport struct {
	Passed           bool                      `json:"passed"`
	MaxFDR           float64                   `json:"max_fdr"`
	MinTrials        int                       `json:"min_trials"`
	MinRecall        float64                   `json:"min_recall"`
	PooledFDR        float64                   `json:"pooled_fdr"`
	PooledNullFDR    float64                   `json:"pooled_null_fdr"`
	PooledPlantedFDR float64                   `json:"pooled_planted_fdr"`
	PooledGeneralFDR float64                   `json:"pooled_general_fdr"`
	PooledRecall     float64                   `json:"pooled_recall"`
	Domains          map[string]FDRDomainScore `json:"domains"`
	Missing          []string                  `json:"missing,omitempty"`
	Errors           []string                  `json:"errors,omitempty"`
	Reason           string                    `json:"reason,omitempty"`
}

// FDRDomainScore is per-domain FDR, interval, and planted recall.
type FDRDomainScore struct {
	Trials          int     `json:"trials"`
	FDR             float64 `json:"fdr"`
	NullFDR         float64 `json:"null_fdr"`
	PlantedFDR      float64 `json:"planted_fdr"`
	GeneralFDR      float64 `json:"general_fdr"`
	CILow           float64 `json:"ci_low"`
	CIHigh          float64 `json:"ci_high"`
	Candidates      int     `json:"candidates"`
	Confirmed       int     `json:"confirmed"`
	HypothesesTried int     `json:"hypotheses_tried"`
	Recall          float64 `json:"recall"`
	PlantedTrials   int     `json:"planted_trials"`
	Passed          bool    `json:"passed"`
	Reason          string  `json:"reason,omitempty"`
}

// LiftScore compares Agent Factory with one baseline.
type LiftScore struct {
	Metric         string  `json:"metric"`
	HigherIsBetter bool    `json:"higher_is_better"`
	AgentFactory   float64 `json:"agent_factory"`
	Baseline       float64 `json:"baseline"`
	Lift           float64 `json:"lift"`
	RelativeLift   float64 `json:"relative_lift"`
	CILow          float64 `json:"ci_low"`
	CIHigh         float64 `json:"ci_high"`
}

// ProveItCatalog lists every domain that Wave 1 covers.
func ProveItCatalog() []ProveItDomain {
	phases := []ProveItDomain{
		{ID: "phase-1-retail-catalog", Phase: 1, Tasks: []string{"classification", "single_llm"}, License: "mixed-public", Redistribute: false},
		{ID: "phase-2-health-wellness", Phase: 2, Tasks: []string{"classification", "single_llm"}, License: "mixed-public", Redistribute: false},
		{ID: "phase-3-supply-chain", Phase: 3, Tasks: []string{"classification", "forecasting", "single_llm"}, Chronological: true, License: "mixed-public"},
		{ID: "phase-4-cybersecurity", Phase: 4, Tasks: []string{"classification", "single_llm"}, License: "mixed-public"},
		{ID: "phase-5-finance", Phase: 5, Tasks: []string{"classification", "single_llm"}, License: "mixed-public"},
		{ID: "phase-6-taubench-retail", Phase: 6, Tasks: []string{"multi_turn", "single_llm"}, License: "MIT", Redistribute: true},
		{ID: "phase-7-last-mile", Phase: 7, Tasks: []string{"classification", "single_llm"}, License: "mixed-public"},
		{ID: "phase-8-freight-routing", Phase: 8, Tasks: []string{"tools", "single_llm"}, License: "synthetic"},
		{ID: "phase-9-ticketing", Phase: 9, Tasks: []string{"classification", "single_llm"}, License: "mixed-public"},
		{ID: "phase-10-lia-availability", Phase: 10, Tasks: []string{"classification", "single_llm"}, License: "mixed-public"},
		{ID: "phase-11-assortment", Phase: 11, Tasks: []string{"tools", "single_llm"}, License: "synthetic"},
		{ID: "phase-12-cid-feed", Phase: 12, Tasks: []string{"classification", "single_llm"}, GroupBy: "family", License: "mixed-public"},
		{ID: "phase-13-incident-cluster", Phase: 13, Pack: "benchmarks/phase13/domains/incident-rca", PatternFinding: true, Chronological: true, Tasks: []string{"slice_search", "anomaly", "single_llm"}, NullControls: true, License: "mixed", Redistribute: false},
		{ID: "phase-14-inventory-censor", Phase: 14, Pack: "benchmarks/phase13/domains/inventory-anomaly", PatternFinding: true, Chronological: true, Tasks: []string{"slice_search", "anomaly", "single_llm"}, NullControls: true, License: "mixed", Redistribute: false},
		{ID: "phase-15-forecast-hierarchy", Phase: 15, Pack: "benchmarks/phase13/domains/forecast-regime", PatternFinding: true, Chronological: true, Tasks: []string{"forecasting", "anomaly", "slice_search", "single_llm"}, NullControls: true, License: "mixed", Redistribute: false},
	}
	packs := []ProveItDomain{
		{ID: "pattern-discovery", Phase: 13, Pack: "benchmarks/phase13/domains/pattern-discovery", PatternFinding: true, Chronological: true, Tasks: []string{"slice_search", "anomaly", "forecasting", "single_llm"}, NullControls: true, License: "synthetic", Redistribute: true},
		{ID: "incident-rca", Phase: 13, Pack: "benchmarks/phase13/domains/incident-rca", PatternFinding: true, Chronological: true, Tasks: []string{"slice_search", "anomaly", "single_llm"}, NullControls: true, License: "mixed", Redistribute: false},
		{ID: "inventory-anomaly", Phase: 13, Pack: "benchmarks/phase13/domains/inventory-anomaly", PatternFinding: true, Chronological: true, Tasks: []string{"slice_search", "anomaly", "single_llm"}, NullControls: true, License: "mixed", Redistribute: false},
		{ID: "forecast-regime", Phase: 13, Pack: "benchmarks/phase13/domains/forecast-regime", PatternFinding: true, Chronological: true, Tasks: []string{"forecasting", "anomaly", "slice_search", "single_llm"}, NullControls: true, License: "mixed", Redistribute: false},
		{ID: "energy-load", Phase: 13, Pack: "benchmarks/phase13/domains/energy-load", PatternFinding: true, Chronological: true, Tasks: []string{"forecasting", "anomaly", "slice_search", "single_llm"}, NullControls: true, License: "synthetic", Redistribute: true},
		{ID: "finance-anomaly", Phase: 13, Pack: "benchmarks/phase13/domains/finance-anomaly", PatternFinding: true, Chronological: true, Tasks: []string{"anomaly", "slice_search", "single_llm"}, NullControls: true, License: "synthetic", Redistribute: true},
		{ID: "healthcare-ops", Phase: 13, Pack: "benchmarks/phase13/domains/healthcare-ops", PatternFinding: true, Chronological: true, Tasks: []string{"anomaly", "slice_search", "single_llm"}, NullControls: true, License: "synthetic", Redistribute: true},
	}
	return append(phases, packs...)
}

// PatternFindingDomains returns catalog entries that require null controls.
func PatternFindingDomains() []ProveItDomain {
	var out []ProveItDomain
	for _, d := range ProveItCatalog() {
		if d.PatternFinding {
			out = append(out, d)
		}
	}
	return out
}

func catalogByID(id string) (ProveItDomain, bool) {
	for _, d := range ProveItCatalog() {
		if d.ID == id {
			return d, true
		}
	}
	return ProveItDomain{}, false
}

// ConfirmDiscovery runs the discovery agents, hypothesis ledger, FDR correction,
// and holdout confirmation. Then it runs the pack's own detectors through the same
// gates and reports them on their own, as a baseline. It does not call oracle.py.
func (f *Factory) ConfirmDiscovery(domainID string, discovery, holdout []map[string]any) (DiscoveryConfirmResult, error) {
	if domainID == "" {
		domainID = "pattern-discovery"
	}
	result := DiscoveryConfirmResult{
		DomainID: domainID, Correction: discoveryCorrection, Alpha: learning.DefaultAlpha,
		Detector: "engine.discovery.specialist", Candidates: []map[string]any{}, Confirmed: []map[string]any{},
		BySource: map[string]DiscoverySourceScore{},
	}
	vocab := f.patternVocab(domainID)
	d := model.Domain{ID: domainID, PatternVocab: vocab}
	if loaded, err := f.getDomain(domainID); err == nil {
		d = loaded
	}
	req := InvestigationRequest{DomainID: domainID, Question: "Find every real pattern in this data.", GroupBy: vocab.SliceKeys, CleanMemory: true}
	if seed := proveItSeed(); seed != 0 {
		req.ModelSeed = seed
	}
	if temp, ok := proveItTemperature(); ok {
		req.Temperature = &temp
	} else if req.Seed != 0 {
		zero := 0.0
		req.Temperature = &zero
	}
	ctx, closeCatalogs := f.retainDiscoveryCatalogs(f.gradedContext())
	defer closeCatalogs()
	plan, candidates, err := f.RunDiscoverySpecialist(ctx, d, req, discovery, "all")
	if err != nil {
		return result, err
	}
	result.Recovered = plan.Recovered
	result.Recovery = plan.Recovery
	result.OriginalError = plan.OriginalError
	result.Path = first(plan.Path, "hypothesis_loop")
	result.Fallback = plan.Fallback
	if plan.Recovered && plan.Recovery != "" {
		result.Detector = "engine.discovery.specialist+" + plan.Recovery
	}
	result.StopReason, result.Turns = plan.StopReason, plan.Turns
	if len(holdout) == 0 {
		return result, f.refuse("ConfirmDiscovery", "holdout records are required")
	}
	split := learning.SplitHoldout(domainID, domainID, holdoutIndex(discovery, holdout), true)
	result.HoldoutSplitID = split.ID
	trial := confirmTrial{domain: d, req: req, invID: "proveit-" + domainID, path: result.Path, snap: snapshotHashOf(discovery), discovery: discovery, holdout: holdout}
	result.Candidates, result.Confirmed, result.HypothesesTried, err = f.confirmCandidates(ctx, trial, plan, candidates)
	if err != nil {
		return result, err
	}
	result.BySource = scoreDiscoverySources(result.Confirmed)
	if len(d.PatternVocab.Detectors) > 0 {
		result.DetectorBaseline = f.detectorBaseline(ctx, trial)
	}
	return result, nil
}

// discoveryCorrection holds for tests that depend on each other, as slices of the
// same rows do.
const discoveryCorrection = "benjamini_yekutieli"

// confirmTrial is what a confirmation run needs besides its candidates.
type confirmTrial struct {
	domain             model.Domain
	req                InvestigationRequest
	invID, path, snap  string
	discovery, holdout []map[string]any
}

// DetectorsOnly runs a pack's fixed checks and nothing else. It calls no model. The
// findings are what the checks report, before any holdout repeats them.
func (f *Factory) DetectorsOnly(ctx context.Context, domainID string, records []map[string]any) ([]map[string]any, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	if len(d.PatternVocab.Detectors) == 0 {
		return nil, f.refuse("DetectorsOnly", "the domain declares no detectors")
	}
	loop, done := f.discoveryLoopFrom(ctx)
	defer done()
	req := InvestigationRequest{DomainID: domainID, GroupBy: d.PatternVocab.SliceKeys, CleanMemory: true}
	_, found, err := loop.RunDetectorBaseline(ctx, d, discoveryRequest(req), records)
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for _, p := range found {
		out = append(out, map[string]any{"mechanism": p.Mechanism, "slice": p.Slice, "measure": p.Measure, "onset": p.Onset, "effect": p.Effect, "raw_p": patternRawP(p), "statement": p.Statement})
	}
	return out, nil
}

func (f *Factory) detectorBaseline(ctx context.Context, trial confirmTrial) *DetectorBaselineResult {
	out := &DetectorBaselineResult{Detector: discoveryPathDetector, Candidates: []map[string]any{}, Confirmed: []map[string]any{}}
	loop, done := f.discoveryLoopFrom(ctx)
	defer done()
	plan, candidates, err := loop.RunDetectorBaseline(ctx, trial.domain, discoveryRequest(trial.req), trial.discovery)
	if err == nil {
		trial.invID += "-baseline"
		trial.path = discoveryPathDetector
		out.Candidates, out.Confirmed, out.HypothesesTried, err = f.confirmCandidates(ctx, trial, plan, candidates)
	}
	if err != nil {
		out.Error = err.Error()
	}
	return out
}

// confirmCandidates corrects the candidates for every comparison the run made and
// repeats each of them on the holdout rows.
func (f *Factory) confirmCandidates(ctx context.Context, trial confirmTrial, plan DiscoveryQueryPlan, candidates []detectedPattern) (rows, confirmed []map[string]any, tested int, err error) {
	rows, confirmed = []map[string]any{}, []map[string]any{}
	domainID := trial.domain.ID
	raw := make([]float64, 0, len(candidates))
	for _, cand := range candidates {
		raw = append(raw, patternRawP(cand))
		_, _, err := f.RegisterHypothesis(domainID, trial.invID, trial.snap, cand.Slice, cand.Mechanism, "proveit", cand.Mechanism, "proveit", 1, false)
		if err != nil {
			return rows, confirmed, 0, err
		}
	}
	tried, err := f.ListHypotheses(domainID, trial.invID)
	if err != nil {
		return rows, confirmed, 0, err
	}
	tested = max(max(len(tried), plan.HypothesesTested), len(candidates))
	adjusted := learning.AdjustPValuesInFamily(raw, discoveryCorrection, tested)
	ebh := learning.EBHFromP(raw, learning.DefaultAlpha)
	for i, cand := range candidates {
		cand.Measure = first(cand.Measure, plan.Measure)
		path := first(cand.Path, trial.path)
		checks := append([]findingCheck{}, cand.Checks...)
		queryKind, query := cand.EvidenceQuery()
		row := map[string]any{
			"mechanism": cand.Mechanism, "slice": cand.Slice, "measure": cand.Measure, "onset": cand.Onset,
			"support": cand.Support, "effect": cand.Effect, "raw_p": raw[i], "adjusted_p": adjusted[i],
			"correction": discoveryCorrection, "hypotheses_tested": tested, "confirmed": false,
			"query_kind": first(queryKind, plan.Kind), "query": query, "statement": cand.Statement, "path": path, "source": discoveryFindingSource(path),
			"checks": checks, "impact": cand.Impact,
		}
		rows = append(rows, row)
		check := func(name string, passed bool, reason string) bool {
			if passed {
				reason = ""
			}
			checks = append(checks, findingCheck{Name: name, Passed: passed, Reason: reason})
			row["checks"] = checks
			if !passed {
				row["reason"] = reason
				_ = f.markHypothesisBySlice(domainID, trial.invID, trial.snap, cand, "rejected", raw[i], adjusted[i])
			}
			return passed
		}
		if !check("false_discovery", adjusted[i] <= learning.DefaultAlpha && ebh[i], "the finding could be chance, given how many comparisons were made") ||
			!check("effect_size", discoveryEffectPasses(cand, trial.discovery, cand.Measure), "the difference is too small to matter") {
			continue
		}
		holdCand := cand
		if !holdCand.LevelShift {
			holdCand.Effect = meanDifferenceEffect(holdCand, trial.discovery)
		}
		fillShiftLevels(&holdCand, trial.discovery, holdCand.Measure)
		holdOK, _, holdErr := f.replicateDiscoveryHoldout(ctx, candidateQueryPlan(cand, plan.SliceKeys), holdCand, trial.holdout, trial.domain, trial.req)
		if !check("holdout", holdErr == nil && holdOK, "the holdout rows did not show the same pattern") {
			continue
		}
		subject := cand.Mechanism + "|" + fmt.Sprint(cand.Slice)
		f.rememberReplicationHoldout(domainID, subject, replicationEvidence{Slice: cand.Slice, Mechanism: cand.Mechanism, Holdout: trial.holdout, Vocab: trial.domain.PatternVocab, SliceKeys: plan.SliceKeys, Query: cand.Query, QueryKind: cand.QueryKind, Measure: cand.Measure, Effect: holdCand.Effect, LevelShift: cand.LevelShift || holdCand.BeforeLevel != holdCand.AfterLevel, EventOver: cand.EventOver, SQLSchema: cand.SQLSchema, BeforeLevel: holdCand.BeforeLevel, AfterLevel: holdCand.AfterLevel, Finding: computedFinding(holdCand)})
		gate, gateErr := f.RunReplicationGate(domainID, "pattern", subject, 1, true)
		row["replication"] = gate
		if !check("replication", gateErr == nil && gate.Passed, replicationRefuseReason(gate)) {
			continue
		}
		row["confirmed"] = true
		if cand.EventOver {
			row["event_over"], row["reason"] = true, eventOverReason
		}
		confirmed = append(confirmed, row)
		_ = f.markHypothesisBySlice(domainID, trial.invID, trial.snap, cand, "confirmed", raw[i], adjusted[i])
	}
	return rows, confirmed, tested, nil
}

func scoreDiscoverySources(confirmed []map[string]any) map[string]DiscoverySourceScore {
	out := map[string]DiscoverySourceScore{}
	for _, row := range confirmed {
		source := strings.TrimSpace(fmt.Sprint(row["source"]))
		if source == "" || source == "<nil>" {
			source = discoveryFindingSource(fmt.Sprint(row["path"]))
		}
		score := out[source]
		score.Findings = append(score.Findings, row)
		score.Confirmed = len(score.Findings)
		out[source] = score
	}
	return out
}

func (f *Factory) markHypothesisBySlice(domainID, invID, snap string, cand detectedPattern, status string, rawP, adjP float64) error {
	fp := HypothesisFingerprint(cand.Slice, cand.Mechanism, "proveit", snap)
	rec, err := f.Store.GetHypothesisByFingerprint(domainID, snap, fp)
	if err != nil || rec == nil {
		return err
	}
	return f.markHypothesis(*rec, status, rawP, adjP, nil)
}

func (f *Factory) patternVocab(domainID string) model.PatternVocab {
	d, err := f.getDomain(domainID)
	if err == nil {
		return d.PatternVocab
	}
	pack := filepath.Join(repoRootGuess(), "benchmarks", "phase13", "domains", domainID)
	if catalog, ok := catalogByID(domainID); ok && strings.TrimSpace(catalog.Pack) != "" {
		pack = filepath.Join(repoRootGuess(), filepath.FromSlash(catalog.Pack))
	}
	loaded, loadErr := domains.Load(pack)
	if loadErr != nil {
		return model.PatternVocab{}
	}
	return loaded.PatternVocab
}

// computedFinding keeps a whole finding when its readings come from a query, and
// nothing for one about a plain column.
func computedFinding(cand detectedPattern) *detectedPattern {
	if cand.Basis == nil {
		return nil
	}
	return &cand
}

// patternRawP returns the p-value the detector tested. A candidate without one
// gets 1, so it can never be confirmed.
func patternRawP(cand detectedPattern) float64 {
	if cand.PValue > 0 && cand.PValue <= 1 {
		return cand.PValue
	}
	return 1
}

func holdoutIndex(discovery, holdout []map[string]any) []learning.HoldoutRecord {
	var out []learning.HoldoutRecord
	add := func(prefix string, rows []map[string]any) {
		for i, rec := range rows {
			id := asString(rec["id"])
			if id == "" {
				id = fmt.Sprintf("%s-%d-%s", prefix, i, asString(rec["ts"]))
			}
			out = append(out, learning.HoldoutRecord{
				ID: id, Family: asString(rec["store_id"]) + asString(rec["series_id"]) + asString(rec["supplier_id"]),
				CreatedAt: asString(rec["ts"]),
			})
		}
	}
	add("d", discovery)
	add("h", holdout)
	return out
}

// SQLSliceSearch is the independent GROUP BY baseline. Significance uses
// learning.RateDifferencePValue against the rest rate and learning.AdjustPValues.
func SQLSliceSearch(records []map[string]any, dimensions []string, outcomeKey string, threshold float64) []map[string]any {
	if outcomeKey == "" {
		outcomeKey = "outcome"
	}
	if threshold <= 0 {
		threshold = learning.DefaultAlpha
	}
	if len(dimensions) == 0 {
		dimensions = []string{"store_id", "category", "supplier_id", "service_node"}
	}
	type bucket struct {
		slice map[string]any
		hits  int
		n     int
	}
	groups := map[string]*bucket{}
	order := []string{}
	globalHits, globalN := 0, 0
	for _, rec := range records {
		globalN++
		if asFloatVal(rec[outcomeKey]) > 0 {
			globalHits++
		}
		slice := map[string]any{}
		parts := []string{}
		for _, dim := range dimensions {
			if v := asString(rec[dim]); v != "" {
				slice[dim] = v
				parts = append(parts, dim+"="+v)
			}
		}
		if len(parts) == 0 {
			continue
		}
		key := strings.Join(parts, "|")
		if groups[key] == nil {
			groups[key] = &bucket{slice: slice}
			order = append(order, key)
		}
		groups[key].n++
		if asFloatVal(rec[outcomeKey]) > 0 {
			groups[key].hits++
		}
	}
	sort.Strings(order)
	raw := make([]float64, 0, len(order))
	rows := make([]map[string]any, 0, len(order))
	for _, key := range order {
		g := groups[key]
		restHits := globalHits - g.hits
		restN := globalN - g.n
		p := learning.RateDifferencePValue(g.hits, g.n, restHits, restN)
		raw = append(raw, p)
		rows = append(rows, map[string]any{
			"slice": g.slice, "hits": g.hits, "n": g.n, "raw_p": p,
			"rest_hits": restHits, "rest_n": restN,
			"method": "sql_group_by", "threshold": threshold,
		})
	}
	adjusted := learning.AdjustPValues(raw, learning.DefaultCorrection)
	out := []map[string]any{}
	for i, row := range rows {
		row["adjusted_p"] = adjusted[i]
		row["correction"] = learning.DefaultCorrection
		if adjusted[i] <= threshold {
			row["confirmed"] = true
			row["mechanism"] = "sql_slice"
			out = append(out, row)
		}
	}
	return out
}

// ComputeLift returns Agent Factory lift against one baseline score.
func ComputeLift(metric string, higherIsBetter bool, agent, baseline float64, pairedAgent, pairedBase []float64) LiftScore {
	score := LiftScore{Metric: metric, HigherIsBetter: higherIsBetter, AgentFactory: agent, Baseline: baseline}
	if higherIsBetter {
		score.Lift = agent - baseline
	} else {
		score.Lift = baseline - agent
	}
	denom := math.Abs(baseline)
	if denom == 0 {
		if score.Lift == 0 {
			score.RelativeLift = 0
		} else if score.Lift > 0 {
			score.RelativeLift = 1
		} else {
			score.RelativeLift = -1
		}
	} else {
		score.RelativeLift = score.Lift / denom
	}
	low, high := bootstrapLiftCI(higherIsBetter, pairedAgent, pairedBase, 200, 13)
	score.CILow, score.CIHigh = low, high
	return score
}

func bootstrapLiftCI(higherIsBetter bool, agent, baseline []float64, draws, seed int) (float64, float64) {
	n := len(agent)
	if n == 0 || n != len(baseline) {
		return 0, 0
	}
	if draws < 20 {
		draws = 20
	}
	rng := newDetRand(seed)
	samples := make([]float64, draws)
	for i := 0; i < draws; i++ {
		sumA, sumB := 0.0, 0.0
		for j := 0; j < n; j++ {
			k := rng.Intn(n)
			sumA += agent[k]
			sumB += baseline[k]
		}
		meanA, meanB := sumA/float64(n), sumB/float64(n)
		if higherIsBetter {
			samples[i] = meanA - meanB
		} else {
			samples[i] = meanB - meanA
		}
	}
	sort.Float64s(samples)
	lo := samples[int(0.025*float64(draws))]
	hi := samples[int(0.975*float64(draws))-1]
	if hi < lo {
		hi = lo
	}
	return lo, hi
}

type detRand struct{ state uint64 }

func newDetRand(seed int) *detRand {
	if seed == 0 {
		seed = 1
	}
	return &detRand{state: uint64(seed)}
}

func (r *detRand) Intn(n int) int {
	r.state = r.state*6364136223846793005 + 1
	if n <= 0 {
		return 0
	}
	return int(r.state % uint64(n))
}

// EvaluateFDRGate scores null and planted trials. The limit applies to each kind on
// its own, so quiet null trials cannot hide false finds beside a planted pattern.
// Missing results fail closed.
func EvaluateFDRGate(trials []FDRTrial, required []string, minTrials int, maxFDR, minRecall float64) FDRGateReport {
	if minTrials <= 0 {
		minTrials = ProveItMinNullTrials
	}
	if maxFDR <= 0 {
		maxFDR = ProveItFDRMax
	}
	if minRecall <= 0 {
		minRecall = ProveItMinPlantedRecall
	}
	if len(required) == 0 {
		for _, d := range PatternFindingDomains() {
			required = append(required, d.ID)
		}
	}
	report := FDRGateReport{
		MaxFDR: maxFDR, MinTrials: minTrials, MinRecall: minRecall,
		Domains: map[string]FDRDomainScore{},
	}
	byDomain := map[string][]FDRTrial{}
	for _, trial := range trials {
		if trial.Errors > 0 {
			report.Errors = append(report.Errors, fmt.Sprintf("%s seed %d recorded %d errors", trial.DomainID, trial.Seed, trial.Errors))
		}
		byDomain[trial.DomainID] = append(byDomain[trial.DomainID], trial)
	}
	var pooledNull, pooledPlanted, pooledGeneral []float64
	plantedHits, plantedTotal := 0, 0
	for _, domainID := range required {
		rows := byDomain[domainID]
		nulls := []FDRTrial{}
		planted := []FDRTrial{}
		for _, row := range rows {
			if row.Kind == "planted" {
				planted = append(planted, row)
			} else {
				nulls = append(nulls, row)
			}
		}
		score := FDRDomainScore{Trials: len(nulls), PlantedTrials: len(planted)}
		if len(nulls) < minTrials {
			score.Reason = fmt.Sprintf("need %d null trials, got %d", minTrials, len(nulls))
			report.Missing = append(report.Missing, domainID)
			report.Domains[domainID] = score
			continue
		}
		nullFDP, plantedFDP, generals := []float64{}, []float64{}, []float64{}
		for _, row := range rows {
			if row.Kind == "planted" {
				plantedFDP = append(plantedFDP, falseDiscoveryProportion(row))
			} else {
				nullFDP = append(nullFDP, falseDiscoveryProportion(row))
			}
			generals = append(generals, generalFDR(row))
			score.Candidates += row.Candidates
			score.Confirmed += row.Confirmed
			score.HypothesesTried += row.HypothesesTried
		}
		pooledNull = append(pooledNull, nullFDP...)
		pooledPlanted = append(pooledPlanted, plantedFDP...)
		pooledGeneral = append(pooledGeneral, generals...)
		all := append(append([]float64{}, nullFDP...), plantedFDP...)
		score.NullFDR, score.PlantedFDR, score.FDR = meanFloat(nullFDP), meanFloat(plantedFDP), meanFloat(all)
		score.GeneralFDR = meanFloat(generals)
		score.CILow, score.CIHigh = wilsonOrBootstrap(all)
		hits, total := 0, 0
		for _, row := range planted {
			hits += row.TrueHits
			total += row.Planted
		}
		plantedHits += hits
		plantedTotal += total
		if total > 0 {
			score.Recall = float64(hits) / float64(total)
		}
		switch {
		case score.NullFDR > maxFDR:
			score.Reason = fmt.Sprintf("FDR %.4f on null trials exceeds %.2f", score.NullFDR, maxFDR)
		case score.PlantedFDR > maxFDR:
			score.Reason = fmt.Sprintf("FDR %.4f on planted trials exceeds %.2f", score.PlantedFDR, maxFDR)
		case len(planted) == 0:
			score.Reason = "missing planted recall trials"
			report.Missing = append(report.Missing, domainID+":recall")
		case score.Recall < minRecall:
			score.Reason = fmt.Sprintf("planted recall %.4f below %.2f", score.Recall, minRecall)
		default:
			score.Passed = true
		}
		report.Domains[domainID] = score
	}
	report.PooledFDR = meanFloat(append(append([]float64{}, pooledNull...), pooledPlanted...))
	report.PooledNullFDR, report.PooledPlantedFDR = meanFloat(pooledNull), meanFloat(pooledPlanted)
	report.PooledGeneralFDR = meanFloat(pooledGeneral)
	if plantedTotal > 0 {
		report.PooledRecall = float64(plantedHits) / float64(plantedTotal)
	}
	switch {
	case len(report.Errors) > 0:
		report.Reason = "provider or detector errors fail closed"
	case len(report.Missing) > 0:
		report.Reason = "missing domain results fail closed"
	case math.Max(report.PooledNullFDR, report.PooledPlantedFDR) > maxFDR:
		report.Reason = fmt.Sprintf("pooled FDR %.4f exceeds %.2f", math.Max(report.PooledNullFDR, report.PooledPlantedFDR), maxFDR)
	default:
		report.Passed = true
		for _, domainID := range required {
			if !report.Domains[domainID].Passed {
				report.Passed = false
				report.Reason = report.Domains[domainID].Reason
				if report.Reason == "" {
					report.Reason = domainID + " failed the FDR gate"
				}
				break
			}
		}
		if report.Passed && report.PooledRecall < minRecall {
			report.Passed = false
			report.Reason = "pooled planted recall below the minimum"
		}
		if report.Passed {
			report.Reason = "every domain and the pooled FDR are within 5% and planted recall holds"
		}
	}
	return report
}

func falseDiscoveryProportion(trial FDRTrial) float64 {
	if trial.Confirmed <= 0 {
		return 0
	}
	return float64(trial.FalseDiscoveries) / float64(trial.Confirmed)
}

func generalFDR(trial FDRTrial) float64 {
	denom := trial.Confirmed
	if denom < 1 {
		denom = 1
	}
	return float64(trial.FalseDiscoveries) / float64(denom)
}

func meanFloat(values []float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sum := 0.0
	for _, v := range values {
		sum += v
	}
	return sum / float64(len(values))
}

func wilsonOrBootstrap(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	mean := meanFloat(values)
	if len(values) == 1 {
		return mean, mean
	}
	variance := 0.0
	for _, v := range values {
		d := v - mean
		variance += d * d
	}
	se := math.Sqrt(variance/float64(len(values)-1)) / math.Sqrt(float64(len(values)))
	low := mean - 1.96*se
	high := mean + 1.96*se
	if low < 0 {
		low = 0
	}
	if high > 1 {
		high = 1
	}
	return low, high
}

// FrozenConfigHash hashes prompts, packs, lessons, and thresholds.
func FrozenConfigHash(parts map[string]any) string {
	raw, err := canonical.JSON(parts)
	if err != nil {
		raw, _ = json.Marshal(parts)
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// RecordBaselineRun persists a baseline comparison.
func (f *Factory) RecordBaselineRun(body map[string]any) (store.ProveItRun, error) {
	run, err := f.putProveIt(ProveItKindBaseline, asString(body["domain_id"]), asString(body["status"]), body)
	if err == nil {
		f.traceBaseline(run)
	}
	return run, err
}

// ListBaselineRuns returns stored baseline comparisons.
func (f *Factory) ListBaselineRuns() ([]store.ProveItRun, error) {
	return f.Store.ListProveItRuns(ProveItKindBaseline)
}

// GetProveItRun loads one stored Prove It run.
func (f *Factory) GetProveItRun(id string) (*store.ProveItRun, error) {
	return f.Store.GetProveItRun(id)
}

func (f *Factory) putProveIt(kind, domainID, status string, body map[string]any) (store.ProveItRun, error) {
	if body == nil {
		body = map[string]any{}
	}
	if status == "" {
		status = "recorded"
	}
	now := f.Clock.NowISO()
	run := store.ProveItRun{
		ID: ids.New("pit"), Kind: kind, DomainID: domainID, Status: status,
		Body: body, CreatedAt: now, UpdatedAt: now, TenantID: f.Store.CurrentTenant(),
	}
	body["id"] = run.ID
	body["kind"] = kind
	if err := f.Store.PutProveItRun(run); err != nil {
		return run, err
	}
	return run, nil
}

// HoldoutManifest is the public sealed-holdout catalog. Sealed rows stay outside git.
func HoldoutManifest() []map[string]any {
	out := make([]map[string]any, 0, len(ProveItCatalog()))
	for _, d := range ProveItCatalog() {
		split := "entity"
		if d.Chronological {
			split = "chronological"
		} else if d.GroupBy != "" {
			split = d.GroupBy
		}
		out = append(out, map[string]any{
			"domain_id": d.ID, "phase": d.Phase, "split": split, "split_version": "v1.3.0-wave1",
			"pattern_finding": d.PatternFinding, "null_controls": d.NullControls,
			"license": d.License, "redistribute_in_git": d.Redistribute,
			"public_partitions": []string{"train", "development"},
			"sealed_partitions": []string{"holdout", "release_test"},
			"commitment":        FrozenConfigHash(map[string]any{"domain_id": d.ID, "split_version": "v1.3.0-wave1"}),
		})
	}
	return out
}

// CheckHoldoutCoverage fails when a catalog domain is missing a sealed holdout.
func CheckHoldoutCoverage(manifest []map[string]any) error {
	have := map[string]bool{}
	for _, row := range manifest {
		have[asString(row["domain_id"])] = true
	}
	var missing []string
	for _, d := range ProveItCatalog() {
		if !have[d.ID] {
			missing = append(missing, d.ID)
		}
	}
	if len(missing) > 0 {
		return errs.Refuse("sealed holdout missing for " + strings.Join(missing, ", "))
	}
	return nil
}

// FreezeRelease records the frozen configuration before sealed evaluation.
func (f *Factory) FreezeRelease(releaseID string, parts map[string]any) (store.ReleaseFreeze, error) {
	if strings.TrimSpace(releaseID) == "" {
		return store.ReleaseFreeze{}, errs.Refuse("release_id is required")
	}
	hash := FrozenConfigHash(parts)
	now := f.Clock.NowISO()
	row := store.ReleaseFreeze{
		ID: ids.New("frz"), ReleaseID: releaseID, ConfigHash: hash, Status: "frozen",
		Body: map[string]any{"parts": parts, "config_hash": hash}, CreatedAt: now, UpdatedAt: now,
		TenantID: f.Store.CurrentTenant(),
	}
	if err := f.Store.PutReleaseFreeze(row); err != nil {
		return row, err
	}
	_, _ = f.putProveIt(ProveItKindHoldout, "", "frozen", map[string]any{"release_id": releaseID, "config_hash": hash})
	return row, nil
}

// AccessSealedHoldout logs access and refuses pull-request or tuning purposes.
func (f *Factory) AccessSealedHoldout(actorID, domainID, splitID, purpose string) (store.SealedHoldoutAccess, error) {
	purpose = strings.ToLower(strings.TrimSpace(purpose))
	if _, ok := catalogByID(domainID); !ok {
		return store.SealedHoldoutAccess{}, errs.Refuse("unknown benchmark domain " + domainID)
	}
	if purpose == "" {
		purpose = "release_eval"
	}
	switch purpose {
	case "tune", "tuning", "prompt", "prompt_development", "pull_request", "development":
		_ = f.logHoldoutAccess(actorID, domainID, splitID, purpose, "refused")
		return store.SealedHoldoutAccess{}, errs.Refuse("sealed holdout is not available for " + purpose)
	}
	row := f.logHoldoutAccess(actorID, domainID, splitID, purpose, "granted")
	return row, nil
}

func (f *Factory) logHoldoutAccess(actorID, domainID, splitID, purpose, status string) store.SealedHoldoutAccess {
	row := store.SealedHoldoutAccess{
		ID: ids.New("acc"), DomainID: domainID, SplitID: splitID, ActorID: actorID, Purpose: purpose,
		Body: map[string]any{"status": status}, CreatedAt: f.Clock.NowISO(), TenantID: f.Store.CurrentTenant(),
	}
	_ = f.Store.PutSealedHoldoutAccess(row)
	return row
}

// EvaluateReleaseHoldout fails closed on missing, stale, reused, or post-view edits.
func (f *Factory) EvaluateReleaseHoldout(releaseID, configHash string, results map[string]any, retiredSeeds []int, releaseSeed int) (map[string]any, error) {
	freeze, err := f.Store.GetReleaseFreeze(releaseID)
	if err != nil {
		return nil, err
	}
	report := map[string]any{"release_id": releaseID, "passed": false}
	if freeze == nil {
		report["reason"] = "missing frozen configuration"
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	if configHash == "" {
		report["reason"] = "config_hash is required to show that the configuration did not change after the freeze"
		report["frozen_hash"] = freeze.ConfigHash
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	if freeze.ConfigHash != configHash {
		report["reason"] = "configuration changed after freeze; sealed evaluation is invalid"
		report["frozen_hash"] = freeze.ConfigHash
		report["current_hash"] = configHash
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	if results == nil {
		report["reason"] = "missing sealed holdout results"
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	if stale, _ := results["stale"].(bool); stale {
		report["reason"] = "stale holdout results"
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	for _, seed := range retiredSeeds {
		if seed == releaseSeed {
			report["reason"] = "retired release seed reused"
			_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
			return report, nil
		}
	}
	if viewed, _ := results["viewed_then_changed"].(bool); viewed {
		report["reason"] = "prompt or threshold changed after viewing sealed results"
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	domains, ok := results["domains"].(map[string]any)
	if !ok || len(domains) == 0 {
		report["reason"] = "missing sealed holdout results"
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	missing := []string{}
	for _, d := range ProveItCatalog() {
		if _, exists := domains[d.ID]; !exists {
			missing = append(missing, d.ID)
		}
	}
	if len(missing) > 0 {
		report["reason"] = "missing holdout results for " + strings.Join(missing, ", ")
		report["missing"] = missing
		_, _ = f.putProveIt(ProveItKindHoldout, "", "failed", report)
		return report, nil
	}
	report["passed"] = true
	report["config_hash"] = freeze.ConfigHash
	report["reason"] = "sealed holdout results match the frozen configuration"
	_, _ = f.putProveIt(ProveItKindHoldout, "", "passed", report)
	return report, nil
}

// RecordFDRGate persists a gate report.
func (f *Factory) RecordFDRGate(trials []FDRTrial) (FDRGateReport, store.ProveItRun, error) {
	report := EvaluateFDRGate(trials, nil, ProveItMinNullTrials, ProveItFDRMax, ProveItMinPlantedRecall)
	status := "failed"
	if report.Passed {
		status = "passed"
	}
	body := map[string]any{"report": report, "trials": trials}
	run, err := f.putProveIt(ProveItKindFDR, "", status, body)
	if err == nil {
		f.traceTrials(run, report, trials)
	}
	return report, run, err
}

// LatestFDRGate returns the most recent stored gate.
func (f *Factory) LatestFDRGate() (*store.ProveItRun, error) {
	rows, err := f.Store.ListProveItRuns(ProveItKindFDR)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return &rows[0], nil
}

// EvaluateReleaseGate requires baselines, sealed holdouts, and the FDR gate.
func (f *Factory) EvaluateReleaseGate(releaseID, configHash string, holdoutResults map[string]any, trials []FDRTrial, retiredSeeds []int, releaseSeed int) (map[string]any, error) {
	if _, lockErr := f.LockEvaluator("release", releaseID, "", nil); lockErr != nil {
		return nil, lockErr
	}
	holdout, err := f.EvaluateReleaseHoldout(releaseID, configHash, holdoutResults, retiredSeeds, releaseSeed)
	if err != nil {
		return nil, err
	}
	fdr := EvaluateFDRGate(trials, nil, ProveItMinNullTrials, ProveItFDRMax, ProveItMinPlantedRecall)
	passed := holdout["passed"] == true && fdr.Passed
	report := map[string]any{
		"release_id": releaseID, "passed": passed, "holdout": holdout, "fdr_gate": fdr,
	}
	if !passed {
		report["reason"] = "release gate failed"
	} else {
		report["reason"] = "baselines may publish; sealed holdouts and FDR gate passed"
	}
	status := "failed"
	if passed {
		status = "passed"
	}
	lock, verifyErr := f.VerifyEvaluatorLock("release", releaseID, "", nil)
	if verifyErr != nil {
		report["passed"] = false
		report["reason"] = verifyErr.Error()
		report["evaluator_tampered"] = true
		_, _ = f.putProveIt(ProveItKindRelease, "", "failed", report)
		return report, verifyErr
	}
	report["evaluator_hash"] = lock.Hash
	_, _ = f.putProveIt(ProveItKindRelease, "", status, report)
	_, _, _ = f.RecordFDRGate(trials)
	return report, nil
}

// ListHoldoutAccess returns sealed access logs.
func (f *Factory) ListHoldoutAccess(domainID string) ([]store.SealedHoldoutAccess, error) {
	return f.Store.ListSealedHoldoutAccess(domainID)
}

// GetReleaseFreeze loads a freeze record.
func (f *Factory) GetReleaseFreeze(releaseID string) (*store.ReleaseFreeze, error) {
	return f.Store.GetReleaseFreeze(releaseID)
}

func proveItSeed() int64 {
	raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_DISCOVERY_SEED"))
	if raw == "" {
		return 0
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func proveItTemperature() (float64, bool) {
	raw := strings.TrimSpace(os.Getenv("AGENT_FACTORY_DISCOVERY_TEMPERATURE"))
	if raw == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}
