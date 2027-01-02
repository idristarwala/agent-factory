package engine_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

const highDesign = `"Parcels are big from 80 up."`

// wrongFrom50 is a domain whose past cases say nothing about sizes from 50 to
// 79, so only what really happened can show that its design is wrong there.
func wrongFrom50(t *testing.T, governance string, next ...string) (*engine.Factory, *swarmModel, string) {
	t.Helper()
	early := strings.Replace(goodDesign, `"Parcels of 50 or more are big."`, highDesign, 1)
	m := &swarmModel{designs: append([]string{early}, next...)}
	f := stewardFactory(t, m)
	var known []engine.LabeledCase
	for _, item := range parcels(t) {
		if size := item.Input["size"].(float64); size < 50 || size >= 80 {
			known = append(known, item)
		}
	}
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: known, Governance: governance})
	if err != nil || build.Status != model.SwarmBuildReady {
		t.Fatalf("build %+v err %v", build, err)
	}
	return f, m, build.DomainID
}

func bigFrom(size float64) string {
	return strings.Replace(goodDesign, "Parcels of 50 or more are big.", fmt.Sprintf("Parcels are big from %.0f up.", size), 1)
}

// outcomesFor runs parcels of 50.5 to 78.5, which the first design calls small, and
// records what later turned out with the given details.
func outcomesFor(t *testing.T, f *engine.Factory, domainID string, details engine.OutcomeInput) []model.LiveOutcome {
	t.Helper()
	var outs []model.LiveOutcome
	for size := 50.5; size < 79; size += 2 {
		result, err := f.RunCase(domainID, map[string]any{"size": size})
		if err != nil || result.Answer != "small" {
			t.Fatalf("result %+v err %v", result, err)
		}
		in := details
		in.DomainID, in.CaseID = domainID, result.CaseID
		if in.Actual == nil {
			in.Actual = "big"
		}
		out, err := f.RecordOutcome("owner-1", in)
		if err != nil {
			t.Fatal(err)
		}
		outs = append(outs, out)
	}
	return outs
}

var scanned = engine.OutcomeInput{Source: "sorting-hall scale", Method: model.OutcomeObserved}

func TestTheSwarmImprovesFromVerifiedOutcomesAlone(t *testing.T) {
	f, _, domainID := wrongFrom50(t, model.GovernanceAutonomous, bigFrom(50))
	before, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil || !strings.Contains(before.Reason, "every practice case right") {
		t.Fatalf("without outcomes: %+v err %v", before, err)
	}
	outs := outcomesFor(t, f, domainID, scanned)
	improved, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if improved.Previous == nil || improved.Single == nil || improved.Single.Correct <= improved.Previous.Correct || strings.Contains(improved.Reason, "unchanged") {
		t.Fatalf("not improved: %+v", improved)
	}
	if result, err := f.RunCase(domainID, map[string]any{"size": 61.0}); err != nil || result.Answer != "big" {
		t.Fatalf("result %+v err %v", result, err)
	}
	cases, err := f.Store.Find("case", "domain_id", domainID)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range cases {
		dec, _ := raw["decision_id"].(string)
		if dec == "" {
			continue
		}
		if got, err := f.Store.Get("decision", dec); err != nil || got["actor_kind"] == "person" {
			t.Fatalf("a person decided: %v err %v", got, err)
		}
	}
	// Where each answer came from is on the report and with the case.
	saved, err := f.GetSwarmBuild(improved.ID)
	if err != nil || saved.OutcomeCases != len(outs) || len(saved.OutcomeSources) != len(outs) {
		t.Fatalf("saved %+v err %v", saved, err)
	}
	for _, from := range saved.OutcomeSources {
		if from.Source != scanned.Source || from.Method != model.OutcomeObserved || from.WindowStart == "" || from.WindowEnd == "" || from.CaseID == "" {
			t.Fatalf("provenance %+v", from)
		}
	}
	practice, heldOut := sidesOf(t, f, domainID)
	if !slices.ContainsFunc(practice, hasOutcome) || !slices.ContainsFunc(append(practice, heldOut...), func(item engine.LabeledCase) bool { return !hasOutcome(item) }) {
		t.Fatal("the design does not tell outcome-based answers from given ones")
	}
}

func hasOutcome(item engine.LabeledCase) bool { return len(item.Outcomes) > 0 }

func TestOutcomesThatAreNotVerifiedAreNotTruth(t *testing.T) {
	future := time.Now().Add(48 * time.Hour).UTC().Format(time.RFC3339)
	past := time.Now().Add(-48 * time.Hour).UTC().Format(time.RFC3339)
	unverified := map[string]engine.OutcomeInput{
		"no source or method":     {},
		"no method":               {Source: "scale"},
		"not observed yet":        {Source: "scale", Method: model.OutcomeObserved, ObservedAt: future},
		"window still open":       {Source: "scale", Method: model.OutcomeObserved, WindowEnd: future},
		"not available yet":       {Source: "scale", Method: model.OutcomeObserved, AvailableAt: future},
		"known before the answer": {Source: "scale", Method: model.OutcomeObserved, ObservedAt: past, WindowStart: past},
		"backtest without record": {Source: "replay", Method: model.OutcomeBacktest},
		"unknown backtest":        {Source: "replay", Method: model.OutcomeBacktest, VerificationIDs: []string{"pit_nothing"}},
		"kept for final scoring":  {Source: "scale", Method: model.OutcomeObserved, Reserved: true},
		"not one of the answers":  {Source: "scale", Method: model.OutcomeObserved, Actual: "enormous"},
		"censored":                {Source: "scale", Method: model.OutcomeObserved, Censored: true},
	}
	f, _, domainID := wrongFrom50(t, model.GovernanceAutonomous, bigFrom(50))
	used := map[string]string{}
	size := 50.5
	for name, details := range unverified {
		result, err := f.RunCase(domainID, map[string]any{"size": size})
		if err != nil || result.Answer != "small" {
			t.Fatalf("result %+v err %v", result, err)
		}
		size += 2
		details.DomainID, details.CaseID = domainID, result.CaseID
		if details.Actual == nil {
			details.Actual = "big"
		}
		if _, err := f.RecordOutcome("owner-1", details); err != nil {
			t.Fatal(err)
		}
		used[result.CaseID] = name
	}
	same, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	for _, from := range same.OutcomeSources {
		t.Errorf("used as truth: %s", used[from.CaseID])
	}
	if same.OutcomeCases != 0 || !strings.Contains(same.Reason, "unchanged") {
		t.Fatalf("%+v", same)
	}
}

func TestOutcomesDoNotDecideWhereApprovalIsAsked(t *testing.T) {
	for _, governance := range []string{model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		t.Run(governance, func(t *testing.T) {
			f, _, domainID := wrongFrom50(t, governance, bigFrom(50))
			outcomesFor(t, f, domainID, scanned)
			same, err := f.ImproveSwarm(context.Background(), domainID, "local")
			if err != nil || same.OutcomeCases != 0 || !strings.Contains(same.Reason, "unchanged") {
				t.Fatalf("%+v err %v", same, err)
			}
		})
	}
}

func TestAChangeThatDoesNotWinOnHeldBackOutcomesIsRejected(t *testing.T) {
	f, m, domainID := wrongFrom50(t, model.GovernanceAutonomous)
	outcomesFor(t, f, domainID, scanned)
	// Learning the cases once shows which outcomes are held back.
	if _, err := f.ImproveSwarm(context.Background(), domainID, "local"); err != nil {
		t.Fatal(err)
	}
	practice, heldOut := sidesOf(t, f, domainID)
	top := 0.0
	for _, item := range heldOut {
		if hasOutcome(item) {
			top = max(top, sizeOf(item))
		}
	}
	helps := slices.ContainsFunc(practice, func(item engine.LabeledCase) bool { return hasOutcome(item) && sizeOf(item) > top+1 })
	if top == 0 || !helps {
		t.Fatalf("the split leaves nothing to test: held back up to %v", top)
	}
	m.mu.Lock()
	m.designs = []string{bigFrom(top + 1)}
	m.mu.Unlock()
	rejected, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rejected.Reason, "did not do better on the held-back cases") {
		t.Fatalf("%+v", rejected)
	}
	if result, err := f.RunCase(domainID, map[string]any{"size": 79.2}); err != nil || result.Answer != "small" {
		t.Fatalf("the rejected design runs: %+v err %v", result, err)
	}
}

func sizeOf(item engine.LabeledCase) float64 {
	for _, fact := range item.Evidence {
		if size, ok := fact.Value.(float64); ok && fact.Name == "size" {
			return size
		}
	}
	return 0
}

func TestACorrectedOutcomeChangesWhatWasLearned(t *testing.T) {
	f, _, domainID := wrongFrom50(t, model.GovernanceAutonomous)
	outs := outcomesFor(t, f, domainID, scanned)
	if _, err := f.ImproveSwarm(context.Background(), domainID, "local"); err != nil {
		t.Fatal(err)
	}
	corrected, withdrawn := outs[0], outs[1]
	fix := scanned
	fix.DomainID, fix.CaseID, fix.PredictionID, fix.Actual, fix.Correction = domainID, corrected.CaseID, corrected.PredictionID, "small", true
	if _, err := f.RecordOutcome("owner-1", fix); err != nil {
		t.Fatal(err)
	}
	// This correction does not say where it comes from, so the truth is unknown.
	if _, err := f.RecordOutcome("owner-1", engine.OutcomeInput{DomainID: domainID, CaseID: withdrawn.CaseID, PredictionID: withdrawn.PredictionID, Actual: "small", Correction: true}); err != nil {
		t.Fatal(err)
	}
	again, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if again.OutcomeCases != len(outs)-1 {
		t.Fatalf("outcome cases %d of %d", again.OutcomeCases, len(outs))
	}
	practice, heldOut := sidesOf(t, f, domainID)
	found := false
	for _, item := range append(practice, heldOut...) {
		if item.ID == withdrawn.CaseID && hasOutcome(item) {
			t.Fatal("a withdrawn outcome still counts")
		}
		if item.ID == corrected.CaseID {
			found = item.Expected == "small" && hasOutcome(item)
		}
	}
	if !found {
		t.Fatal("the corrected outcome did not reach the design")
	}
}

// Realized results of discovered problems reach the steward and discovery.
func TestResultsOfDiscoveredProblemsFeedBack(t *testing.T) {
	f, m, domainID := wrongFrom50(t, model.GovernanceAutonomous, bigFrom(50))
	record := func(kind string, actual any, details engine.OutcomeInput) {
		t.Helper()
		for i := range 3 {
			finding, err := f.SubmitFinding("owner-1", engine.FindingInput{DomainID: domainID, Statement: fmt.Sprintf("%s in store %d", kind, i), Mechanism: kind, Slice: fmt.Sprintf("store-%d", i), DatasetRef: "store-log"})
			if err != nil {
				t.Fatal(err)
			}
			details.DomainID, details.FindingID, details.Actual = domainID, finding.ID, actual
			if _, err := f.RecordOutcome("owner-1", details); err != nil {
				t.Fatal(err)
			}
		}
	}
	record("stockout", true, scanned)
	record("shrink", false, scanned)
	record("late_delivery", false, engine.OutcomeInput{})
	build, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	if len(build.TrackRecord) != 2 || build.TrackRecord[0].FindingType != "stockout" || build.TrackRecord[0].Held != 3 || build.TrackRecord[1].Held != 0 || build.TrackRecord[1].Outcomes[0].Source != scanned.Source {
		t.Fatalf("track record %+v", build.TrackRecord)
	}
	brief := m.briefs[len(m.briefs)-1]
	if len(m.briefs) < 2 || !strings.Contains(brief, "results_of_discovered_problems") || !strings.Contains(brief, "shrink") || strings.Contains(brief, "late_delivery") {
		t.Fatalf("the steward was not told: %s", brief)
	}
	// Practice was all right, so the failed findings are why it tried again, and
	// the held-back cases still decide.
	if !strings.Contains(build.Reason, "did not do better on the held-back cases") {
		t.Fatalf("reason %q", build.Reason)
	}
	d, err := findDomain(f, domainID)
	if err != nil {
		t.Fatal(err)
	}
	d.PatternVocab.Mechanisms = []string{"shrink", "late_delivery", "stockout"}
	var rows []map[string]any
	for i := range 40 {
		rows = append(rows, map[string]any{"id": fmt.Sprintf("r-%d", i), "store": fmt.Sprintf("s-%d", i%2), "value": float64(i % 7)})
	}
	search := func(clean bool) string {
		t.Helper()
		m.searches = nil
		_, _, _ = f.RunDiscoverySpecialist(context.Background(), d, engine.InvestigationRequest{DomainID: domainID, Question: "what went wrong", Measures: []string{"value"}, GroupBy: []string{"store"}, CleanMemory: clean}, rows, "all")
		if len(m.searches) == 0 {
			t.Fatal("discovery did not ask the model")
		}
		return strings.ReplaceAll(strings.Join(m.searches, "\n"), `\`, "")
	}
	asked := search(false)
	if !strings.Contains(asked, `"track_record":[`) || !strings.Contains(asked, `"mechanisms":["stockout","late_delivery"`) {
		t.Fatalf("discovery does not start from what held up: %s", asked)
	}
	if strings.Contains(search(true), `"track_record":[`) {
		t.Fatal("a run with clean memory was told earlier results")
	}
}

// The whole way: a problem the swarm found, evidence for what causes it, a small
// trial, the full change, its measured outcome, and a steward that learns from it.
func TestAFindingBecomesAMeasuredChangeTheStewardLearnsFrom(t *testing.T) {
	f, m, domainID := wrongFrom50(t, model.GovernanceAutonomous, bigFrom(50))
	r := engine.ActOnAPattern(t, f, domainID)
	outcomesFor(t, f, domainID, scanned)
	build, err := f.ImproveSwarm(context.Background(), domainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(build.TrackRecord, func(track model.OutcomeTrack) bool { return track.FindingType == "overpriced" })
	if i < 0 {
		t.Fatalf("track record %+v", build.TrackRecord)
	}
	track := build.TrackRecord[i]
	if track.Scored != 2 || track.Held != 2 || len(track.Outcomes) != 2 {
		t.Fatalf("track %+v", track)
	}
	for _, from := range track.Outcomes {
		known := slices.ContainsFunc(r.Stages, func(stage engine.RolloutStage) bool { return stage.OutcomeID == from.OutcomeID })
		if !known || from.Source != "daily_sales" || from.Method != model.OutcomeExperiment || from.WindowStart == "" || from.WindowEnd <= from.WindowStart {
			t.Fatalf("provenance %+v of %+v", from, r.Stages)
		}
	}
	if brief := m.briefs[len(m.briefs)-1]; !strings.Contains(brief, "results_of_discovered_problems") || !strings.Contains(brief, "overpriced") {
		t.Fatalf("the steward was not told: %s", brief)
	}
}
