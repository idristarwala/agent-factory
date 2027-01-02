package engine

import (
	"context"
	"fmt"
	"math/rand"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func seriesRecords(values []float64) []map[string]any {
	out := make([]map[string]any, len(values))
	for i, v := range values {
		out[i] = map[string]any{"ts": fmt.Sprintf("%05d", i), "series": "a", "value": v}
	}
	return out
}

// ticketRows has two ordinary stores and one with a burst from hour 20 to 38. The
// burst is over long before the later rows start.
func ticketRows(seed int64, burst float64) (discovery, later []map[string]any) {
	rng := rand.New(rand.NewSource(seed))
	for hour := 0; hour < 96; hour++ {
		for _, store := range []string{"S1", "S2", "S3"} {
			count := float64(1 + rng.Intn(2))
			if store == "S2" && hour >= 20 && hour < 38 {
				count += burst
			}
			row := map[string]any{"ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24), "store_id": store, "pos_version": "pos-1", "service_node": "gateway", "ticket_count": count}
			if hour < 72 {
				discovery = append(discovery, row)
			} else {
				later = append(later, row)
			}
		}
	}
	return discovery, later
}

func TestABurstThatIsOverIsConfirmedAndLabeled(t *testing.T) {
	// The later rows are ordinary, so whether their average is a little above or
	// below the other stores must not decide anything.
	for seed := int64(1); seed <= 8; seed++ {
		f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
		if err != nil {
			t.Fatal(err)
		}
		d, _, err := f.Define(DefineInput{
			Goal: "find patterns", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
			People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}}, AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
			CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20,
			Sources: []map[string]any{{"name": "x"}}, Checks: []map[string]any{{"name": "format"}},
			PatternVocab: model.PatternVocab{
				Mechanisms: []string{"ticket_burst"},
				Detectors:  []model.PatternDetector{{Mechanism: "ticket_burst", GroupBy: []string{"store_id"}, Metric: "ticket_count", Rule: "threshold_cross", Threshold: 8, MinRun: 3}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		discovery, later := ticketRows(seed, 9)
		result, err := f.ConfirmDiscovery(d.ID, discovery, later)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		if len(result.Confirmed) != 1 || result.Confirmed[0]["event_over"] != true || result.Confirmed[0]["reason"] != eventOverReason {
			t.Fatalf("seed %d: %#v", seed, result.Confirmed)
		}
	}
}

func TestASavedPastEventKeepsItsLabel(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "factory.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := model.Domain{ID: "gate", PatternVocab: model.PatternVocab{SliceKeys: []string{"store_id"}}}
	discovery, later := ticketRows(1, 9)
	hit := detectedPattern{Mechanism: "ticket_burst", Slice: map[string]any{"store_id": "S2"}, Measure: "ticket_count", QueryKind: discoveryKindClaim}
	found := verifyDiscoveryFindings([]detectedPattern{hit}, discovery, DiscoveryQueryPlan{Measure: "ticket_count"})
	if len(found) != 1 || !found[0].EventOver {
		t.Fatalf("%#v", found)
	}
	got := f.confirmSwarmPatterns(context.Background(), d, model.InvestigationRun{ID: "inv-1", DomainID: d.ID}, "snap", found, discovery, later, model.DatasetSnapshot{}, InvestigationRequest{Measures: []string{"ticket_count"}})
	if len(got) != 1 {
		t.Fatalf("the burst must be confirmed: %#v", got)
	}
	view, err := f.GetPatternReview(fmt.Sprint(got[0]["pattern_id"]))
	if err != nil {
		t.Fatal(err)
	}
	if !view.EventOver || view.Reason != eventOverReason {
		t.Fatalf("a reader must see that later data did not repeat it: %#v", view)
	}
	if view.Monitor != nil {
		t.Fatal("a past event must not be watched, because normal new rows would expire it")
	}
	list, err := f.ListPatternReviews(d.ID, "", "", 0)
	if err != nil || len(list) != 1 || !list[0].EventOver {
		t.Fatalf("%#v %v", list, err)
	}
}
