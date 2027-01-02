package api_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/openapi"
)

func TestDiscoverySchemasMatchTheRecords(t *testing.T) {
	routes := []openapi.Route{}
	for _, route := range api.HTTPRoutes() {
		routes = append(routes, openapi.Route{Method: route.Method, Path: route.Path})
	}
	raw, err := openapi.Generate(routes)
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Components struct {
			Schemas map[string]struct {
				Properties map[string]any `json:"properties"`
			} `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	for name, record := range map[string]any{
		"Pattern": engine.PatternReviewView{}, "Rollout": engine.Rollout{}, "RolloutRequest": engine.RolloutInput{},
		"ExperimentReadout": engine.ExperimentReadout{}, "ExperimentReadoutRequest": engine.ExperimentReadoutInput{},
	} {
		want := map[string]bool{}
		typ := reflect.TypeOf(record)
		for i := range typ.NumField() {
			if key, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ","); key != "-" {
				want[key] = true
			}
		}
		got := doc.Components.Schemas[name].Properties
		for key := range want {
			if got[key] == nil {
				t.Errorf("%s does not document %s", name, key)
			}
		}
		for key := range got {
			if !want[key] {
				t.Errorf("%s documents %s, which the record does not have", name, key)
			}
		}
	}
}

func TestInvestigationTreeJoinsIdeasDebateAndCost(t *testing.T) {
	f, srv, token := startAPI(t, "tree.db")
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": writeDomain(t)})
	const domain = "catalog-cleanup"
	held := []map[string]any{{"id": "sealed-1", "store": "S1", "sales": 1.0}}
	// Two tables and no case: the whole question is about the data.
	run := post(t, token, srv.URL+"/api/investigations", map[string]any{
		"domain_id": domain, "question": "Which store loses sales?", "wait": true, "intake": false, "max_cost_usd": 5, "max_tokens": 1000,
		"tables": map[string]any{
			"sales":  []map[string]any{{"id": "a", "store": "S1", "sales": 2}, {"id": "b", "store": "S2", "sales": 9}, {"id": "c", "store": "S1", "sales": 3}, {"id": "d", "store": "S2", "sales": 8}},
			"stores": []map[string]any{{"id": "s1", "store": "S1", "region": "west"}, {"id": "s2", "store": "S2", "region": "east"}},
		},
		"holdout_records": held,
	})
	id, _ := run["id"].(string)
	if id == "" || run["snapshot_id"] == nil {
		t.Fatalf("run = %v", run)
	}
	for _, path := range []string{"/api/investigations", "/api/investigations/" + id} {
		if raw, _ := json.Marshal(get(t, token, srv.URL+path)); strings.Contains(string(raw), "holdout_records") || !strings.Contains(string(raw), id) {
			t.Fatalf("%s shows the sealed rows: %s", path, raw)
		}
	}

	slice := map[string]any{"store": "S1"}
	first, _, err := f.RegisterHypothesis(domain, id, "snap", slice, "stockout", "sales", "S1 runs out of stock", "all", 1, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.RegisterHypothesis(domain, id, "snap", map[string]any{"store": "S2"}, "price_rise", "margin", "S2 got dearer", "all", 1, false); err != nil {
		t.Fatal(err)
	}
	said, err := f.PostInvestigationFinding(model.InvestigationFinding{InvestigationID: id, DomainID: domain, Round: 1, AuthorID: "all", AuthorRole: "specialist", Kind: model.FindingKindFinding, Slice: slice, Mechanism: "stockout", Statistics: map[string]any{"measure": "sales"}, ExecutionStatus: model.ExecutionOK, Body: "S1 is low"}, false)
	if err != nil {
		t.Fatal(err)
	}
	_ = post(t, token, srv.URL+"/api/investigations/"+id+"/findings", map[string]any{"kind": "challenge", "body": "It was a holiday", "target_finding_id": said.ID})
	for _, cost := range []float64{0.25, 0.5} {
		if err := f.Store.PutDiscoveryTrace(model.DiscoveryHypothesisTrace{ID: "trace-" + string(rune('a'+int(cost*4))), DomainID: domain, InvestigationID: id, Hypothesis: "x", Mechanism: "stockout", Measure: "sales", Slice: slice, CostUSD: cost, Tokens: 100, Verdict: "supported"}); err != nil {
			t.Fatal(err)
		}
	}

	raw, _ := json.Marshal(get(t, token, srv.URL+"/api/investigations/"+id+"/tree"))
	var tree model.InvestigationTree
	if err := json.Unmarshal(raw, &tree); err != nil {
		t.Fatal(err)
	}
	if tree.GovernanceMode == "" || tree.Spending.MaxCostUSD != 5 || tree.Spending.MaxTokens != 1000 || len(tree.Ideas) != 2 {
		t.Fatalf("tree = %s", raw)
	}
	for _, idea := range tree.Ideas {
		if idea.ID != first.ID {
			if idea.CostUSD != nil || len(idea.Debate) != 0 {
				t.Errorf("an idea without a trace or debate = %+v", idea)
			}
			continue
		}
		if idea.CostUSD == nil || *idea.CostUSD != 0.75 || *idea.Tokens != 200 || len(idea.Debate) != 1 || idea.Debate[0].Body != "It was a holiday" {
			t.Errorf("idea = %+v", idea)
		}
	}
	status := func(as, path string) int {
		resp := streamReq(t, as, http.MethodGet, srv.URL+"/api/investigations/"+path+"/tree", nil, nil)
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	if code := status("", id); code != http.StatusUnauthorized {
		t.Errorf("without a token: %d", code)
	}
	if code := status(token, "inv_none"); code < 400 {
		t.Errorf("an unknown investigation: %d", code)
	}

	// A debate stores its own tree with the run, and that one is then shown.
	stored, err := f.Store.Get("investigation_run", id)
	if err != nil {
		t.Fatal(err)
	}
	stored["hypothesis_tree"] = []map[string]any{
		{"id": "T1", "statement": "Deliveries come late", "state": "tested", "ruling": "hold", "joined": true},
		{"id": "T2", "parent_ids": []string{"T1"}, "state": "falsified", "mechanism": "stockout", "measure": "sales", "slice": slice, "repeats": []map[string]any{{"round": 2, "partition": "all"}},
			"evidence": []map[string]any{{"kind": "falsification", "actor": "falsifier", "round": 1, "reason": "It is a holiday effect", "model": "m"}}},
	}
	if err := f.Store.Put("investigation_run", id, stored); err != nil {
		t.Fatal(err)
	}
	raw, _ = json.Marshal(get(t, token, srv.URL+"/api/investigations/"+id+"/tree"))
	tree = model.InvestigationTree{}
	if err := json.Unmarshal(raw, &tree); err != nil || len(tree.Ideas) != 2 {
		t.Fatalf("%v: %s", err, raw)
	}
	cause, idea := tree.Ideas[0], tree.Ideas[1]
	if !cause.Joined || cause.Status != model.HypothesisInconclusive || cause.Ruling != "hold" {
		t.Errorf("cause = %+v", cause)
	}
	if idea.Status != model.HypothesisRejected || idea.ParentIDs[0] != "T1" || idea.Repeats != 1 || idea.Debate[0].Body != "It is a holiday effect" || idea.CostUSD == nil || *idea.CostUSD != 0.75 {
		t.Errorf("idea = %+v", idea)
	}
}

func TestPatternsCanBeRankedByMoney(t *testing.T) {
	f, srv, token := startAPI(t, "ranked.db")
	_ = post(t, token, srv.URL+"/api/domains/load", map[string]any{"path": writeDomain(t)})
	worth := func(amount float64) *economics.Impact {
		return &economics.Impact{Amount: &economics.Amount{Expected: amount, Low: amount * 1.2, High: amount * 0.8, RiskAdjusted: amount * 0.8}, Currency: "USD", Material: true}
	}
	for _, p := range []engine.PatternValidation{
		{ID: "pat_small", CreatedAt: "2026-03-03T00:00:00Z", Impact: worth(-10)},
		{ID: "pat_big", CreatedAt: "2026-03-01T00:00:00Z", Impact: worth(-900), Summary: "Store 4 runs out of milk", Scope: map[string]any{"store": "4"}, DiscoveryRunID: "inv_1"},
		{ID: "pat_unknown", CreatedAt: "2026-03-02T00:00:00Z", Impact: economics.Unknown("no cost", "unit_cost")},
	} {
		p.DomainID, p.Verdict, p.Statement = "catalog-cleanup", "supports", p.ID
		raw, _ := json.Marshal(p)
		body := map[string]any{}
		_ = json.Unmarshal(raw, &body)
		if err := f.Store.Put("pattern", p.ID, body); err != nil {
			t.Fatal(err)
		}
	}
	order := func(query string) string {
		rows, _ := get(t, token, srv.URL+"/api/patterns?domain_id=catalog-cleanup"+query).([]any)
		ids := []string{}
		for _, row := range rows {
			ids = append(ids, row.(map[string]any)["id"].(string))
		}
		return strings.Join(ids, " ")
	}
	if got := order("&sort=impact"); got != "pat_big pat_small pat_unknown" {
		t.Errorf("by money: %s", got)
	}
	if got := order(""); got != "pat_small pat_unknown pat_big" {
		t.Errorf("by date: %s", got)
	}
	big, _ := get(t, token, srv.URL+"/api/patterns/pat_big").(map[string]any)
	if big["summary"] != "Store 4 runs out of milk" || big["investigation_id"] != "inv_1" || big["impact"] == nil {
		t.Errorf("pattern = %v", big)
	}
}
