package engine

import (
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

// stockDomain has one store that rose much more than its controls, so only the
// scores decide whether a pattern about it is confirmed. Case ids are random and
// decide the holdout split, so there are enough controls for every split to get
// the three it needs.
func stockDomain(t *testing.T) (*Factory, model.Domain) {
	t.Helper()
	f := openWave1(t)
	d := defineWave1(t, f)
	for i := range 160 {
		for store, after := range map[string]float64{"store-a": 12, "store-b": 5.1} {
			if store == "store-a" && i >= 40 {
				continue
			}
			if _, err := f.AdmitCase(AdmitOptions{
				DomainID: d.ID, ItemID: fmt.Sprintf("%s-%d", store, i), AutoAdvance: boolPtr(false),
				Metadata: map[string]any{"store": store, "period": "w1", "category": "parts", "before": 5.0, "after": after + float64(i%3)/10},
			}); err != nil {
				t.Fatal(err)
			}
		}
	}
	return f, d
}

func perfectScores(ids []string) (base, cand map[string][]float64) {
	base, cand = map[string][]float64{}, map[string][]float64{}
	for _, id := range ids {
		base[id], cand[id] = []float64{0, 0, 0, 0, 0}, []float64{1, 1, 1, 1, 1}
	}
	return base, cand
}

func TestPatternsAreConfirmedOnConfirmationScoresOnly(t *testing.T) {
	f, d := stockDomain(t)
	split, err := f.EnsureHoldoutSplit(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	discoveryBase, discoveryCand := perfectScores(split.Discovery)
	got, err := f.ValidatePattern(d.ID, "store-a rises", "store-a", "", nil, discoveryBase, discoveryCand)
	if err != nil {
		t.Fatal(err)
	}
	if got.Match.Verdict != "supports" {
		t.Fatalf("the matched controls should not be what stops it: %+v", got.Match)
	}
	if got.Verdict != "inconclusive" || got.Reason != "no confirmation case has a score" || got.RawP != 1 {
		t.Fatalf("%s: %s, p %v", got.Verdict, got.Reason, got.RawP)
	}
	if used := got.Holdout["baseline_scores"].(map[string][]float64); len(used) != 0 {
		t.Fatalf("discovery scores were used: %v", used)
	}

	finding, err := f.SubmitFinding("owner-1", FindingInput{
		DomainID: d.ID, Statement: "store-a rises every week", Slice: "store-a", DatasetRef: "ds-1", Baseline: discoveryBase, Candidate: discoveryCand,
	})
	if err != nil {
		t.Fatal(err)
	}
	if finding.ValidationStatus == "supports" {
		t.Fatalf("an external finding was confirmed on discovery scores: %+v", finding)
	}

	// The same scores on the confirmation cases get past that point.
	base, cand := perfectScores(split.Validation)
	good, err := f.ValidatePattern(d.ID, "store-a rises for real", "store-a", "", nil, base, cand)
	if err != nil {
		t.Fatal(err)
	}
	if good.RawP > 0.05 || good.Reason == got.Reason {
		t.Fatalf("%s: %s, p %v", good.Verdict, good.Reason, good.RawP)
	}
}

func TestFamiliesCanChangeDuringValidation(t *testing.T) {
	f, d := stockDomain(t)
	split, err := f.EnsureHoldoutSplit(d.ID)
	if err != nil {
		t.Fatal(err)
	}
	base, cand := perfectScores(split.Validation)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
				f.mu.Lock()
				f.Families[fmt.Sprint("case-", i%50)] = "family"
				f.mu.Unlock()
			}
		}
	}()
	var wg sync.WaitGroup
	for i := range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.ValidatePattern(d.ID, fmt.Sprint("store-a rises ", i), "store-a", "", nil, base, cand); err != nil {
				t.Error(err)
			}
			if _, _, err := f.applyHoldout(model.Lesson{ID: fmt.Sprint("l", i), DomainID: d.ID}, split.Validation, AssessOptions{}); err != nil {
				t.Error(err)
			}
			_ = len(factoryLessonsHost{f}.Families())
		}()
	}
	wg.Wait()
	close(stop)
	<-done
}

func TestFiltersKeepOnlyTheTimeRange(t *testing.T) {
	var rows []map[string]any
	for day := 1; day <= 5; day++ {
		for _, store := range []string{"a", "b"} {
			rows = append(rows, map[string]any{"id": fmt.Sprintf("%s%d", store, day), "store": store, "sold_at": fmt.Sprintf("2026-03-%02dT18:00:00Z", day)})
		}
	}
	rows = append(rows, map[string]any{"id": "a-unknown", "store": "a", "sold_at": "soon"})
	for name, tt := range map[string]struct {
		window  map[string]any
		want    string
		undated int
	}{
		"both ends, whole last day": {map[string]any{"field": "sold_at", "start": "2026-03-02", "end": "2026-03-04"}, "a2 a3 a4", 1},
		"an end with a time":        {map[string]any{"field": "sold_at", "end": "2026-03-02T18:00:00Z"}, "a1 a2", 1},
		"from, and no field named":  {map[string]any{"from": "2026-03-05"}, "a5", 1},
		"only a field":              {map[string]any{"field": "sold_at"}, "a1 a2 a3 a4 a5 a-unknown", 0},
		"nothing":                   {nil, "a1 a2 a3 a4 a5 a-unknown", 0},
	} {
		got, undated, err := applyFilters(rows, map[string]any{"store": "a"}, tt.window, nil)
		var ids []string
		for _, row := range got {
			ids = append(ids, fmt.Sprint(row["id"]))
		}
		if err != nil || strings.Join(ids, " ") != tt.want || undated != tt.undated {
			t.Errorf("%s: got %v, %d undated, err %v", name, ids, undated, err)
		}
	}
	for name, window := range map[string]map[string]any{
		"unreadable bound": {"field": "sold_at", "start": "last week"},
		"unknown key":      {"field": "sold_at", "after": "2026-03-01"},
		"reversed":         {"field": "sold_at", "start": "2026-03-04", "end": "2026-03-01"},
		"no such column":   {"field": "shipped_at", "start": "2026-03-04"},
	} {
		if _, _, err := applyFilters(rows, nil, window, nil); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestAnInvestigationReadsOnlyItsTimeRange(t *testing.T) {
	f := openWave1(t)
	d := defineWave1(t, f)
	sales := []map[string]any{}
	for day := 1; day <= 9; day++ {
		sales = append(sales, map[string]any{"id": fmt.Sprint("sale-", day), "store": "a", "sold_at": fmt.Sprintf("2026-03-%02d", day), "units": day})
	}
	sales = append(sales, map[string]any{"id": "sale-x", "store": "a", "units": 1})
	records, snap, err := f.materializeInvestigationDataset(InvestigationRequest{
		DomainID: d.ID, MaxRows: 6, TimeRange: map[string]any{"field": "sold_at", "start": "2026-03-05", "end": "2026-03-09"},
		Tables: map[string][]map[string]any{"sales": sales, "stores": {{"id": "a", "region": "west"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	// Five sales and the store list, which has no time to be outside of. The limit
	// of six rows is not used up by sales nobody asked about.
	if len(records) != 6 || snap.Truncated || !strings.Contains(snap.Warning, "1 records without a readable time") {
		t.Fatalf("%d records, truncated %v, warning %q", len(records), snap.Truncated, snap.Warning)
	}
}
