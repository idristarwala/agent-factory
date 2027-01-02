package discovery

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestDiscoveryEffectPassesRejectsSmallSliceAndTinyLevelShift(t *testing.T) {
	small := []map[string]any{
		{"store_id": "S2", "value": 50.0},
		{"store_id": "S1", "value": 1.0},
		{"store_id": "S1", "value": 1.1},
		{"store_id": "S3", "value": 0.9},
	}
	hit := gateHit("S2")
	if DiscoveryEffectPasses(hit, small, "value") {
		t.Fatal("a slice with fewer than two rows must not pass the effect check")
	}

	var shift []map[string]any
	for i := 0; i < 20; i++ {
		value := 10.0 + float64(i%5)*0.8
		if i >= 10 {
			value += 0.05
		}
		shift = append(shift, map[string]any{"series_id": "a", "ts": fmt.Sprintf("2026-03-01T%02d:00:00Z", i), "value": value})
	}
	level := Pattern{Mechanism: "regime_shift", Slice: map[string]any{"series_id": "a"}, Measure: "value", LevelShift: true, Onset: "2026-03-01T10:00:00Z"}
	if DiscoveryEffectPasses(level, shift, "value") {
		t.Fatal("a tiny level shift must not bypass the effect-size floor")
	}
	for i := range shift {
		if i >= 10 {
			shift[i]["value"] = 30.0
		}
	}
	if !DiscoveryEffectPasses(level, shift, "value") {
		t.Fatal("a large level shift must still pass")
	}
}

func TestCriticKeepsAFindingWhenTheReasonIsMissing(t *testing.T) {
	if got := criticBlockedReasons([]any{"F1", map[string]any{"id": "F2"}}); len(got) != 0 {
		t.Fatalf("a bare id is not evidence: %#v", got)
	}
	if got := criticBlockedReasons([]string{"F1"}); len(got) != 0 {
		t.Fatalf("a bare id list is not evidence: %#v", got)
	}
}

func TestVerificationKeepsTheRejectionReason(t *testing.T) {
	records := holidayDistractorRecords()
	hit := Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "sales_qty", QueryKind: discoveryKindClaim, PValue: 1e-6, Support: 20}
	kept, rejected := verifyDiscoveryFindings([]Pattern{hit}, records, DiscoveryQueryPlan{Measure: "sales_qty", TimeFields: []string{"ts"}})
	if len(kept) != 0 {
		t.Fatalf("holiday finding must be dropped: %#v", kept)
	}
	if len(rejected) == 0 || len(rejected[0].Reasons) == 0 {
		t.Fatalf("the rejection reason must be kept: %#v", rejected)
	}
}

func TestCriticKeepsANovelMechanism(t *testing.T) {
	d := model.Domain{ID: "discover", PatternVocab: model.PatternVocab{Mechanisms: []string{"phantom_inventory"}}}
	found := []Pattern{{Mechanism: "cold_chain_break", Slice: map[string]any{"store_id": "S2"}, Measure: "value", Support: 8}}
	got := (&Loop{}).criticDiscoveryFindings(context.Background(), d, Request{}, found, nil, nil, nil)
	if len(got) != 1 || got[0].Mechanism != "cold_chain_break" {
		t.Fatalf("a mechanism outside PatternVocab must not be dropped: %#v", got)
	}
}

func holidayDistractorRecords() []map[string]any {
	var out []map[string]any
	for day := 1; day <= 20; day++ {
		holiday := 0
		if day == 10 || day == 11 || day == 12 {
			holiday = 1
		}
		for _, store := range []string{"S1", "S2", "S3"} {
			sales := 10.0 + float64(day%3)
			if holiday == 1 {
				sales += 20
			}
			// S2 is oversampled on the holiday, so a naive slice test blames the store.
			if store == "S2" && holiday == 0 && day%2 == 0 {
				continue
			}
			out = append(out, map[string]any{
				"id": fmt.Sprintf("%s-%d", store, day), "ts": fmt.Sprintf("2026-03-%02d", day),
				"store_id": store, "holiday": holiday, "sales_qty": sales,
			})
		}
	}
	return out
}

func TestHolidayConfounderRejectsAStoreFinding(t *testing.T) {
	records := holidayDistractorRecords()
	hit := Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "sales_qty", QueryKind: discoveryKindClaim}
	in, rest := splitMeasure(hit, records, "sales_qty")
	if meanOf(in) <= meanOf(rest) {
		t.Fatal("fixture must make S2 look high before the confounder check")
	}
	verdict := VerifyFinding(hit, records, DiscoveryQueryPlan{Measure: "sales_qty", TimeFields: []string{"ts"}})
	if verdict.Passed {
		t.Fatalf("a holiday-driven finding must be rejected: %#v", verdict)
	}
	found := false
	for _, reason := range verdict.Reasons {
		if reason != "" {
			found = true
		}
	}
	if !found {
		t.Fatal("the rejection must record why")
	}
}

func TestSeasonalityDoesNotRejectARealHourlyStoreShift(t *testing.T) {
	var records []map[string]any
	stores := []string{"S1", "S2", "S3", "S4"}
	for hour := 0; hour < 120; hour++ {
		store := stores[hour%len(stores)]
		value := 10 + float64(hour%3)*0.2
		if store == "S2" {
			value += 8
		}
		records = append(records, map[string]any{
			"id": fmt.Sprintf("h%d", hour), "ts": fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+hour/24, hour%24),
			"store_id": store, "sales_qty": value,
		})
	}
	hit := Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "sales_qty", QueryKind: discoveryKindClaim}
	verdict := VerifyFinding(hit, records, DiscoveryQueryPlan{Measure: "sales_qty", TimeFields: []string{"ts"}})
	if !verdict.Passed {
		t.Fatalf("a real store shift with one row per hour must not be called seasonality: %#v", verdict)
	}
	skipped := false
	for _, check := range verdict.Checks {
		if check.Name == "confounder" && strings.Contains(check.Reason, "seasonality check skipped") {
			skipped = true
		}
	}
	if !skipped {
		t.Fatalf("the skipped seasonality check must say so: %#v", verdict.Checks)
	}
}

func TestPromoAndSeasonalConfoundersAreRejected(t *testing.T) {
	var promo []map[string]any
	for day := 1; day <= 16; day++ {
		flag := 0
		if day%4 == 0 {
			flag = 1
		}
		for _, store := range []string{"S1", "S2"} {
			sales := 8.0
			if flag == 1 {
				sales = 24
			}
			if store == "S2" && flag == 0 && day%2 == 0 {
				continue
			}
			promo = append(promo, map[string]any{"ts": fmt.Sprintf("2026-04-%02d", day), "store_id": store, "promo_flag": flag, "sales_qty": sales})
		}
	}
	hit := Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "sales_qty", QueryKind: discoveryKindClaim}
	if VerifyFinding(hit, promo, DiscoveryQueryPlan{Measure: "sales_qty", TimeFields: []string{"ts"}}).Passed {
		t.Fatal("a promo-driven finding must be rejected")
	}

	var seasonal []map[string]any
	for day := 1; day <= 28; day++ {
		weekend := 0
		if day%7 == 0 || day%7 == 6 {
			weekend = 1
		}
		for _, store := range []string{"S1", "S2"} {
			sales := 10.0
			if weekend == 1 {
				sales = 30
			}
			if store == "S2" && weekend == 0 && day%2 == 0 {
				continue
			}
			seasonal = append(seasonal, map[string]any{"ts": fmt.Sprintf("2026-05-%02d", day), "store_id": store, "sales_qty": sales})
		}
	}
	if VerifyFinding(hit, seasonal, DiscoveryQueryPlan{Measure: "sales_qty", TimeFields: []string{"ts"}}).Passed {
		t.Fatal("a seasonal finding must be rejected")
	}
}

func TestDataQualityArtifactsAreRejected(t *testing.T) {
	uom := []map[string]any{}
	for i := 0; i < 12; i++ {
		uom = append(uom,
			map[string]any{"store_id": "S2", "uom": "g", "value": 1000.0 + float64(i%2)},
			map[string]any{"store_id": "S1", "uom": "kg", "value": 1.0 + float64(i%2)/10},
		)
	}
	hit := Pattern{Mechanism: "slice_difference", Slice: map[string]any{"store_id": "S2"}, Measure: "value", QueryKind: discoveryKindClaim}
	if VerifyFinding(hit, uom, DiscoveryQueryPlan{Measure: "value"}).Passed {
		t.Fatal("a unit-of-measure mismatch must be rejected")
	}

	var duplicated []map[string]any
	for i := 0; i < 10; i++ {
		duplicated = append(duplicated, map[string]any{"store_id": "S1", "value": 5.0 + float64(i%2)})
		row := map[string]any{"store_id": "S2", "value": 20.0}
		duplicated = append(duplicated, row, row, row)
	}
	if VerifyFinding(hit, duplicated, DiscoveryQueryPlan{Measure: "value"}).Passed {
		t.Fatal("duplicate rows that create the difference must be rejected")
	}

	var missing []map[string]any
	for i := 0; i < 12; i++ {
		missing = append(missing, map[string]any{"store_id": "S1", "value": 5.0 + float64(i%3)})
		if i < 2 {
			missing = append(missing, map[string]any{"store_id": "S2", "value": 40.0})
			continue
		}
		missing = append(missing, map[string]any{"store_id": "S2", "value": nil})
	}
	if VerifyFinding(hit, missing, DiscoveryQueryPlan{Measure: "value"}).Passed {
		t.Fatal("a finding driven by missing values must be rejected")
	}
}

func TestQueryThatDoesNotTestTheHypothesisFailsFaithfulness(t *testing.T) {
	hit := Pattern{
		Mechanism: "regime_shift", Slice: map[string]any{"store_id": "S2"}, Measure: "sales_qty",
		QueryKind: "sql", Query: "SELECT 1 AS n", LevelShift: true,
	}
	ok, reason := QueryTestsHypothesis(hit, DiscoveryQueryPlan{Kind: "sql", SQL: hit.Query, Measure: "sales_qty"}, []string{"ts"})
	if ok || reason == "" {
		t.Fatalf("a query that never reads the hypothesis must fail: ok=%v reason=%q", ok, reason)
	}
	good := hit
	good.Query = "SELECT ts, store_id, sales_qty FROM records WHERE store_id = 'S2'"
	if ok, reason := QueryTestsHypothesis(good, DiscoveryQueryPlan{Kind: "sql", SQL: good.Query, Measure: "sales_qty"}, []string{"ts"}); !ok {
		t.Fatalf("a query that reads the slice, measure, and time must pass: %s", reason)
	}
}

func TestVerifierDoesNotReadPlantedLabels(t *testing.T) {
	records := gateRecords(30, 6)
	for i, rec := range records {
		rec["planted"] = "secret-label"
		rec["ground_truth"] = i
		records[i] = rec
	}
	hit := gateHit("S2")
	plain := VerifyFinding(hit, RedactVerifierView(records), DiscoveryQueryPlan{Measure: "value"})
	labeled := VerifyFinding(hit, records, DiscoveryQueryPlan{Measure: "value"})
	if plain.Passed != labeled.Passed {
		t.Fatalf("planted labels changed the verdict: plain=%v labeled=%v", plain.Passed, labeled.Passed)
	}
	if !plain.Passed {
		t.Fatalf("a real shift must survive verification: %#v", plain)
	}
}

func TestExistingFDRGatesStillRejectAWeakFinding(t *testing.T) {
	weak := gateRecords(30, 0.85)
	hit := gateHit("S2")
	if got := VerifyDiscoveryFindings([]Pattern{hit}, weak, DiscoveryQueryPlan{}); len(got) != 0 {
		t.Fatalf("FDR gates must still reject a weak finding: %#v", got)
	}
	if got := VerifyDiscoveryFindings([]Pattern{hit}, gateRecords(30, 6), DiscoveryQueryPlan{}); len(got) != 1 {
		t.Fatal("a clear shift must still pass FDR, effect, and verification")
	}
}
