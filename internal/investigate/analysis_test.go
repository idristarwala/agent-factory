package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/elasticity"
	"github.com/idristarwala/agent-factory/internal/optimize"
)

type recordedCatalog struct {
	sources []SourceInfo
	asked   []DataRequest
}

func (c *recordedCatalog) Sources() ([]SourceInfo, error) { return c.sources, nil }
func (c *recordedCatalog) RequestData(r DataRequest) (DataRequest, error) {
	r.ID, r.Status = "dreq-1", "open"
	c.asked = append(c.asked, r)
	return r, nil
}

func analysisSession(t *testing.T, tables map[string][]map[string]any) *Session {
	t.Helper()
	data, err := OpenRecords(tables)
	if err != nil {
		t.Fatal(err)
	}
	return &Session{Data: data, Budget: &Budget{}}
}

func call(t *testing.T, s *Session, tool string, args map[string]any) any {
	t.Helper()
	got, err := s.Call(context.Background(), tool, args)
	if err != nil {
		t.Fatalf("%s: %v", tool, err)
	}
	return got
}

func refused(t *testing.T, s *Session, tool string, args map[string]any, want string) {
	t.Helper()
	if _, err := s.Call(context.Background(), tool, args); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("%s %v: got %v, want an error with %q", tool, args, err, want)
	}
}

func TestElasticityToolRecoversPlantedResponseFromAJoin(t *testing.T) {
	var sales, prices []map[string]any
	for store := 0; store < 6; store++ {
		for week := 0; week < 30; week++ {
			price := 10 * (1 + 0.1*math.Sin(float64(store*7+week*3)))
			units := 50 * float64(store+1) * math.Pow(price/10, -2) * (1 + 0.02*math.Cos(float64(store*5+week*11)))
			key := fmt.Sprintf("%d-%d", store, week)
			sales = append(sales, map[string]any{"row_key": key, "store_id": fmt.Sprintf("S%d", store), "week": week, "units": units})
			prices = append(prices, map[string]any{"row_key": key, "price": price})
		}
	}
	s := analysisSession(t, map[string][]map[string]any{"sales": sales, "prices": prices})
	got := call(t, s, ToolElasticity, map[string]any{
		"query": "SELECT sales.store_id, sales.week, sales.units, prices.price FROM sales JOIN prices ON sales.row_key = prices.row_key",
		"units": "units", "price": "price", "places": []any{"store_id"}, "time": "week",
	}).(elasticity.Result)
	if math.Abs(got.Elasticity.Estimate+2) > 0.1 {
		t.Fatalf("elasticity %+v", got.Elasticity)
	}
	if shown := fmt.Sprint(PromptResult(got)); !strings.Contains(shown, "elasticity") {
		t.Fatalf("the result cannot be shown to a model: %s", shown)
	}
	s.Limits.MaxRows = 20
	refused(t, s, ToolElasticity, map[string]any{"query": "SELECT * FROM sales", "units": "units", "price": "units"}, "more than 20 rows")
	refused(t, s, ToolElasticity, map[string]any{"table": "sales", "units": 4}, "units cannot be a number")
}

func TestOptimizeToolKeepsConstraintsAndSaysWhenNoneFits(t *testing.T) {
	s := analysisSession(t, map[string][]map[string]any{"sales": {{"id": "1"}}})
	problem := map[string]any{"maximize": true,
		"variables":   []any{map[string]any{"name": "a", "objective": 3, "integer": true}, map[string]any{"name": "b", "objective": 2, "integer": true}},
		"constraints": []any{map[string]any{"terms": map[string]any{"a": 2, "b": 1}, "op": "<=", "value": 5}, map[string]any{"terms": map[string]any{"b": 1}, "op": "<=", "value": 2}},
	}
	got := call(t, s, ToolOptimize, problem).(optimize.Solution)
	if got.Objective == nil || math.Abs(*got.Objective-8) > 1e-6 {
		t.Fatalf("plan %+v", got)
	}
	problem["constraints"] = []any{map[string]any{"terms": map[string]any{"a": 1}, "op": "<=", "value": -1}}
	if got := call(t, s, ToolOptimize, problem).(optimize.Solution); got.Values != nil {
		t.Fatalf("an impossible problem got a plan: %+v", got)
	}
}

func TestSimulatePolicyReadsDemandFromATable(t *testing.T) {
	var rows []map[string]any
	for i := 0; i < 60; i++ {
		rows = append(rows, map[string]any{"day": i, "units": 8 + i%5})
	}
	s := analysisSession(t, map[string][]map[string]any{"demand": rows})
	args := map[string]any{"kind": "stock", "table": "demand", "column": "units", "lead_time": 2, "unit_margin": 5, "unit_cost": 10, "runs": 50,
		"policies": []any{map[string]any{"name": "empty shelves", "reorder_point": 0, "order_up_to": 5}, map[string]any{"name": "covered", "reorder_point": 35, "order_up_to": 60}}}
	if got := call(t, s, ToolSimulatePolicy, args).(map[string]any); got["best"] != "covered" {
		t.Fatalf("simulation %v", got)
	}
	got := call(t, s, ToolSimulatePolicy, map[string]any{"kind": "price", "prices": []any{9, 12}, "current_price": 10, "current_units": 100, "elasticity": -0.5, "unit_cost": 4, "periods": 4, "runs": 50}).(map[string]any)
	if len(got["options"].([]optimize.Outcome)) < 2 {
		t.Fatalf("prices %v", got)
	}
	refused(t, s, ToolSimulatePolicy, map[string]any{"kind": "weather"}, "use stock or price")
}

func TestAssociationAndGraphToolsRefusePersonalColumns(t *testing.T) {
	var rows, people []map[string]any
	for i := 0; i < 200; i++ {
		basket := fmt.Sprintf("B%d", i)
		rows = append(rows, map[string]any{"basket_id": basket, "item_id": fmt.Sprintf("filler-%d", i%9)})
		if i%4 == 0 {
			rows = append(rows, map[string]any{"basket_id": basket, "item_id": "pasta"}, map[string]any{"basket_id": basket, "item_id": "sauce"})
		}
		people = append(people, map[string]any{"customer_id": fmt.Sprintf("C%d", i), "card_id": fmt.Sprintf("K%d", i), "email": "x@example.com"})
	}
	for _, card := range []string{"ring-1", "ring-2", "ring-3", "ring-4", "ring-5"} {
		people = append(people, map[string]any{"customer_id": "C1", "card_id": card}, map[string]any{"customer_id": "C2", "card_id": card})
	}
	s := analysisSession(t, map[string][]map[string]any{"baskets": rows, "people": people})
	raw, _ := json.Marshal(call(t, s, ToolAssociations, map[string]any{"table": "baskets", "basket": "basket_id", "item": "item_id"}))
	if !strings.Contains(string(raw), `"then":"sauce"`) {
		t.Fatalf("associations %s", raw)
	}
	raw, _ = json.Marshal(call(t, s, ToolEntityGraph, map[string]any{"table": "people", "entity": "customer_id", "shared": []any{"card_id"}}))
	if !strings.Contains(string(raw), `"a":"C1","b":"C2","shared":5`) {
		t.Fatalf("graph %s", raw)
	}
	refused(t, s, ToolEntityGraph, map[string]any{"table": "people", "entity": "email", "shared": []any{"card_id"}}, "personal details")
	refused(t, s, ToolAssociations, map[string]any{"table": "people", "basket": "card_id", "item": "email"}, "personal details")
	refused(t, s, ToolTreatment, map[string]any{"table": "people", "outcome": "a", "treatment": "b", "segments": []any{"email"}}, "personal details")
	refused(t, s, ToolReadout, map[string]any{"table": "people", "unit": "email"}, "personal details")
}

func TestAnalysisStopsAtTheTimeLimitAndNeedsAGrant(t *testing.T) {
	s := analysisSession(t, map[string][]map[string]any{"sales": {{"id": "1"}}})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Call(ctx, ToolOptimize, map[string]any{"variables": []any{map[string]any{"name": "a"}}}); err == nil {
		t.Fatal("a cancelled call ran")
	}
	s.Granted = []string{ToolQuerySQL}
	for _, name := range append(append([]string{}, analysisToolNames...), catalogToolNames...) {
		if _, err := s.Call(context.Background(), name, map[string]any{}); err == nil {
			t.Fatalf("%s ran without a grant", name)
		}
	}
}

func TestCatalogListsSourcesWithoutAnswersOrAddresses(t *testing.T) {
	data, err := OpenRecordsHidden(map[string][]map[string]any{
		"sales":  {{"sale_id": "1", "store_id": "S1", "qty": 4, "label": "x", "secret_flag": "y"}, {"sale_id": "2", "store_id": "S2", "qty": 5, "label": "x", "secret_flag": "n"}},
		"stores": {{"store_id": "S1", "region": "north"}, {"store_id": "S2", "region": "south"}},
	}, []string{"secret_flag"})
	if err != nil {
		t.Fatal(err)
	}
	catalog := &recordedCatalog{sources: []SourceInfo{
		{Name: "supplier_feed", Kind: "http", Loaded: true, Rows: 99, Columns: []string{"supplier_id", "ground_truth", "secret_flag"}},
		{Name: "gold_answers", Kind: "sql"}, {Name: "holdout-2026", Kind: "sql"}, {Name: "feed-CANARY7", Kind: "sql"}, {Name: "sales", Kind: "sql"},
		{Name: "expected_deliveries", Kind: "sql"},
	}}
	s := &Session{Data: data, Budget: &Budget{}, Catalog: catalog, Canaries: []string{"CANARY7"}}
	listed := call(t, s, ToolListSources, nil).([]SourceInfo)
	var names []string
	for _, info := range listed {
		names = append(names, info.Name)
		if info.Name == "supplier_feed" && (info.Loaded || info.Rows != 0 || fmt.Sprint(info.Columns) != "[supplier_id]") {
			t.Fatalf("an unloaded source claims rows or answers: %+v", info)
		}
	}
	if got := strings.Join(names, " "); got != "expected_deliveries sales stores supplier_feed" {
		t.Fatalf("sources %q", got)
	}
	raw, _ := json.Marshal(call(t, s, ToolSchemaCatalog, nil))
	for _, leak := range []string{"secret_flag", `"label"`, "ground_truth", "CANARY7"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("the catalog shows %s: %s", leak, raw)
		}
	}
	if !strings.Contains(string(raw), `"joins":{"stores":["store_id"]}`) || !strings.Contains(string(raw), `"withheld_columns":1`) {
		t.Fatalf("catalog %s", raw)
	}
	raw, _ = json.Marshal(call(t, s, ToolSchemaCatalog, map[string]any{"source": "supplier_feed"}))
	if !strings.Contains(string(raw), "not loaded") {
		t.Fatalf("unloaded source %s", raw)
	}
	refused(t, s, ToolSchemaCatalog, map[string]any{"source": "gold_answers"}, "unknown source")
}

func TestRequestDataRecordsAndFetchesNothing(t *testing.T) {
	s := analysisSession(t, map[string][]map[string]any{"sales": {{"id": "1"}}})
	ask := map[string]any{"hypothesis": "late trucks empty the shelves", "needed": "arrival times per delivery", "decides": "stockouts follow late arrivals", "source": "deliveries", "columns": []any{"arrived_at"}, "status": "fulfilled", "domain_id": "other"}
	refused(t, s, ToolRequestData, ask, "nowhere to record")
	catalog := &recordedCatalog{}
	s.Catalog = catalog
	got := call(t, s, ToolRequestData, ask).(map[string]any)
	if got["fetched"] != false || len(catalog.asked) != 1 || catalog.asked[0].Status != "open" || catalog.asked[0].DomainID != "" {
		t.Fatalf("request %v %+v", got, catalog.asked)
	}
	refused(t, s, ToolRequestData, map[string]any{"needed": "more", "decides": "x"}, "required")
	ask["columns"] = []any{"ground_truth"}
	refused(t, s, ToolRequestData, ask, "cannot be requested")
	ask["columns"], ask["source"] = nil, "holdout"
	refused(t, s, ToolRequestData, ask, "cannot be requested")
	ask["source"], ask["needed"] = "", strings.Repeat("x", 4000)
	refused(t, s, ToolRequestData, ask, "too long")
	if len(catalog.asked) != 1 {
		t.Fatalf("a refused request was recorded: %+v", catalog.asked)
	}
}

func TestExperimentToolsPlanAndReadWithoutStartingAnything(t *testing.T) {
	var rows []map[string]any
	for store := 0; store < 12; store++ {
		for week := 0; week < 40; week++ {
			noise := math.Sin(float64(store*13+week*7)) + math.Cos(float64(store*5+week*17))
			promo := float64((store*3+week*5+store*week)%4) / 2
			rows = append(rows, map[string]any{"store": fmt.Sprintf("S%02d", store), "week": week, "promo": promo, "units": 100 + 3*promo + noise})
		}
	}
	s := analysisSession(t, map[string][]map[string]any{"sales": rows})
	before, _ := json.Marshal(s.Data.Tables())
	effect := call(t, s, ToolTreatment, map[string]any{"table": "sales", "outcome": "units", "treatment": "promo", "hold": []any{"store"}, "unit": "store", "time": "week"}).(causal.TreatmentEffect)
	if math.Abs(effect.Effect.Estimate-3) > 0.5 {
		t.Fatalf("effect %+v", effect)
	}
	design := call(t, s, ToolDesign, map[string]any{"table": "sales", "kind": "matched_pairs", "outcome": "units", "unit": "store", "time": "week", "periods": 8, "min_effect_percent": 5}).(causal.Design)
	if len(design.Assignments) != 12 || !design.Powered {
		t.Fatalf("design %+v", design)
	}
	var treated []any
	for _, a := range design.Assignments {
		if a.Group == "treatment" {
			treated = append(treated, a.Unit)
		}
	}
	lift := call(t, s, ToolReadout, map[string]any{"table": "sales", "kind": "matched_pairs", "outcome": "units", "unit": "store", "time": "week", "treated": treated, "start": "32", "end": "39"}).(causal.Readout)
	if lift.Treated != 6 || lift.Control != 6 {
		t.Fatalf("readout %+v", lift)
	}
	if after, _ := json.Marshal(s.Data.Tables()); string(after) != string(before) {
		t.Fatal("a causal tool changed the data")
	}
}

type proposalCatalog struct {
	recordedCatalog
	proposal map[string]any
	history  []map[string]any
}

func (c *proposalCatalog) ProposeChange(_ context.Context, proposal map[string]any, history []map[string]any) (any, error) {
	c.proposal, c.history = proposal, history
	return map[string]any{"status": "proposed"}, nil
}

func TestProposeChangeReadsTheHistoryFromTheTables(t *testing.T) {
	data, err := OpenRecords(map[string][]map[string]any{"sales": {{"store": "A", "units": 1}, {"store": "B", "units": 2}}})
	if err != nil {
		t.Fatal(err)
	}
	host := &proposalCatalog{}
	s := &Session{Data: data, Catalog: host}
	args := map[string]any{"finding_id": "f", "table": "sales", "domain_id": "other", "history": []any{map[string]any{"store": "invented"}}}
	if _, err := s.Call(context.Background(), ToolProposeChange, args); err != nil {
		t.Fatal(err)
	}
	if len(host.history) != 2 || host.proposal["domain_id"] != nil || host.proposal["history"] != nil {
		t.Fatalf("%v %v", host.proposal, host.history)
	}
	s.Catalog = &recordedCatalog{}
	if _, err := s.Call(context.Background(), ToolProposeChange, args); err == nil {
		t.Fatal("a run without a host took a proposal")
	}
}
