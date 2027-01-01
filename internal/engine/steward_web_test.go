package engine_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const searchDesign = `{"id":"recall-watch","case_definition":"product","skill":"Say whether the product was recalled.","allowed_answers":[],"tools":[],
"agents":[{"id":"searcher","role":"searcher","prompt":"Look the recall up.","tools":["web_search"],"after":[]},
{"id":"reader","role":"reader","prompt":"Read the case.","tools":[],"after":[]}],"assumptions":[],"questions":[],"change":""}`

// The improved design searches nothing and reads the product's name with care.
var carefulDesign = strings.NewReplacer(`["web_search"]`, `[]`, "Say whether", "Carefully say whether").Replace(searchDesign)

// stewardGemini plays the steward and its team. One agent alone is always wrong,
// the first team always says yes, and the improved team is always right. It
// counts searches and notes who could search.
type stewardGemini struct {
	mu        sync.Mutex
	searches  int
	brief     string
	maySearch map[string]int
	improving bool
	// designing runs while an improvement is being designed.
	designing func()
	spawning  bool
	helped    bool
}

func (g *stewardGemini) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var doc json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&doc)
	body := string(doc)
	g.mu.Lock()
	defer g.mu.Unlock()
	who := "coordinator"
	for _, name := range []string{"Look the recall up.", "Read the case.", "Help out."} {
		if strings.Contains(body, "You are one member of a team") && strings.Contains(body, name) {
			who = name
		}
	}
	g.helped = g.helped || who == "Help out."
	part, meta := map[string]any{}, map[string]any{}
	offered := strings.Contains(body, `"name":"web_search"`) && strings.Contains(body, `"functionDeclarations"`)
	if offered {
		g.maySearch[who]++
	}
	switch {
	case strings.Contains(body, `"google_search"`):
		g.searches++
		part["text"] = claim
		meta["webSearchQueries"] = []string{"widget recall"}
		meta["groundingChunks"] = []any{map[string]any{"web": map[string]any{"uri": "https://news.example/recall", "title": "news.example"}}}
		meta["groundingSupports"] = []any{map[string]any{"segment": map[string]any{"endIndex": len(claim), "text": claim}, "groundingChunkIndices": []int{0}}}
	case strings.Contains(body, "You are the steward."):
		g.brief = body
		part["text"] = searchDesign
		if g.improving {
			g.designing()
			part["text"] = carefulDesign
		}
	case strings.Contains(body, "You form the team"), strings.Contains(body, "The team has reported."):
		part["text"] = `{"specialists":[]}`
		if g.spawning && strings.Contains(body, "You form the team") {
			part["text"] = `{"specialists":[{"id":"helper","role":"helper","prompt":"Help out.","tools":[]}]}`
		}
	case who == "Look the recall up." && offered && !strings.Contains(body, `"functionResponse"`):
		part["functionCall"] = map[string]any{"name": "web_search", "args": map[string]any{"query": "Was the widget recalled?"}}
	case who != "coordinator":
		part["text"] = `{"finding":"RECALLED","reasons":["report"]}`
	case strings.Contains(body, "Synthesize the specialist outputs"):
		part["text"] = recallAnswer(!strings.Contains(body, "Carefully") || !strings.Contains(body, "safe-"))
	default:
		part["text"] = recallAnswer(strings.Contains(body, "safe-"))
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"candidates":    []any{map[string]any{"content": map[string]any{"parts": []any{part}}, "finishReason": "STOP", "groundingMetadata": meta}},
		"usageMetadata": map[string]any{"promptTokenCount": 100, "candidatesTokenCount": 10, "totalTokenCount": 110},
	})
}

func recallAnswer(yes bool) string {
	answer := "no"
	if yes {
		answer = "yes"
	}
	return `{"answer":"` + answer + `","answer_kind":"` + answer + `","reasons":["report"],"doubt":0.1,"cited_evidence":[]}`
}

func recallCases(t *testing.T) []engine.LabeledCase {
	t.Helper()
	var rows []map[string]any
	for i := 0; i < 12; i++ {
		row := map[string]any{"product": fmt.Sprintf("widget-%d", i), "answer": "yes"}
		if i%2 == 1 {
			row = map[string]any{"product": fmt.Sprintf("safe-%d", i), "answer": "no"}
		}
		rows = append(rows, row)
	}
	cases, err := engine.PastCases(rows, "")
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestStewardGivesAnAgentWebSearch(t *testing.T) {
	// The owner's last setting, made while an improvement runs, decides.
	t.Run("switched off meanwhile", func(t *testing.T) { stewardGrantsWebSearch(t, false, false) })
	t.Run("switched on meanwhile", func(t *testing.T) { stewardGrantsWebSearch(t, true, false) })
	t.Run("another improvement switched it off meanwhile", func(t *testing.T) { stewardGrantsWebSearch(t, false, true) })
}

func stewardGrantsWebSearch(t *testing.T, meanwhile, bySteward bool) {
	gemini := &stewardGemini{maySearch: map[string]int{}}
	llm := httptest.NewServer(gemini)
	t.Cleanup(llm.Close)
	f, err := engine.Open(t.TempDir()+"/web.db", providers.NewGemini(llm.URL, "k", "gemini-3.8-flash"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Spot recalls", Cases: recallCases(t), MaxRounds: 1})
	if err != nil || !build.TeamKept {
		t.Fatalf("kept %v: %s %v", build.TeamKept, build.Reason, err)
	}
	if !strings.Contains(gemini.brief, "Search the web for current") {
		t.Fatal("the steward was not told about web search")
	}
	if gemini.searches != 0 || len(gemini.maySearch) != 0 {
		t.Fatalf("the web was open while past cases were tried: %d searches, offered to %v", gemini.searches, gemini.maySearch)
	}
	if !strings.Contains(build.Reason, "can search the web, which was off while past cases were tried") {
		t.Fatalf("the result does not say how it was tested: %s", build.Reason)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if !d.WebSearch.Enabled || len(d.PatternVocab.Tools) != 0 || len(d.PatternVocab.Tasks) != 0 {
		t.Fatalf("web search %v, forecasting %+v", d.WebSearch.Enabled, d.PatternVocab)
	}
	gemini.spawning = true
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "new", AutoAdvance: &auto, Unattended: true,
		Evidence: []engine.InlineEvidence{{Name: "product", Value: "widget", Status: "present"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if gemini.searches != 1 || gemini.maySearch["Look the recall up."] == 0 {
		t.Fatalf("%d searches, offered to %v", gemini.searches, gemini.maySearch)
	}
	if !gemini.helped || gemini.maySearch["Read the case."] != 0 || gemini.maySearch["Help out."] != 0 {
		t.Fatalf("an agent that was not given web search could search, or the helper never ran: %v", gemini.maySearch)
	}
	// Past cases are compared without web search here too.
	past := newWebCase(t, f, d)
	raw, err := f.Store.Get("case", past.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw["decision_id"] = "settled"
	if err := errors.Join(f.Store.Put("case", past.ID, raw), f.Store.Put("decision", "settled", model.Decision{ID: "settled", ConfirmedAnswer: "yes"})); err != nil {
		t.Fatal(err)
	}
	gate, err := f.EvaluateBaselineGate(d.ID, owner().ID, []string{past.ID})
	if err != nil || gate.CaseCount != 1 || gemini.searches != 1 {
		t.Fatalf("%d cases compared with %d searches: %v", gate.CaseCount, gemini.searches, err)
	}
	// An improvement keeps the owner's choice.
	for _, on := range []bool{true, false} {
		d.WebSearch.Enabled = on
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		if kept, grantable, err := f.ImprovementWebSearch(d.ID); err != nil || kept != on || grantable != on {
			t.Fatalf("the owner set %v: kept %v, grantable %v, %v", on, kept, grantable, err)
		}
	}
	// It is still kept after a design without web search has been adopted, and so
	// are the owner's prices. They change it while the improvement runs.
	set := func(on bool) {
		t.Helper()
		if d, err = findDomain(f, d.ID); err != nil {
			t.Fatal(err)
		}
		d.WebSearch.Enabled, d.UnitCosts = on, map[string]float64{"web_search": 0.2}
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
	}
	set(!meanwhile)
	gemini.improving, gemini.spawning = true, false
	gemini.designing = func() {
		set(meanwhile)
		if bySteward {
			design, err := f.Store.Get("swarm_design", d.ID)
			if err == nil {
				design["web_search_adopted"] = meanwhile
				err = f.Store.Put("swarm_design", d.ID, design)
			}
			if err != nil {
				t.Error(err)
			}
		}
	}
	improved, err := f.ImproveSwarm(context.Background(), d.ID, "")
	if err != nil || improved.Status != model.SwarmBuildReady || strings.HasPrefix(improved.Reason, "unchanged") {
		t.Fatalf("the better design was not adopted: %s: %s %v", improved.Status, improved.Reason, err)
	}
	if strings.Contains(improved.Reason, "search the web") != meanwhile {
		t.Fatalf("web search is %v, but the result says: %s", meanwhile, improved.Reason)
	}
	if kept, grantable, err := f.ImprovementWebSearch(d.ID); err != nil || kept != meanwhile || grantable != (meanwhile || bySteward) {
		t.Fatalf("the owner's choice was forgotten: kept %v, grantable %v, %v", kept, grantable, err)
	}
	if d, err = findDomain(f, d.ID); err != nil || d.UnitCosts["web_search"] != 0.2 {
		t.Fatalf("the owner's prices were dropped: %v %v", d.UnitCosts, err)
	}
	set(!meanwhile)
	if kept, _, err := f.ImprovementWebSearch(d.ID); err != nil || kept == meanwhile {
		t.Fatalf("changed again, but kept %v, %v", kept, err)
	}
}

// The owner's choice outlives any number of adopted designs.
func TestOwnerWebSearchChoiceLasts(t *testing.T) {
	if got := engine.OwnerWebSearchAfter([]engine.AdoptedWebSearch{{Grants: false, OwnerSets: true}, {Grants: true, OwnerSets: true}, {Grants: false, OwnerSets: true}}); !got {
		t.Fatal("switched on by the owner, then lost after a design added and dropped it")
	}
	if got := engine.OwnerWebSearchAfter([]engine.AdoptedWebSearch{{Grants: false, OwnerSets: true}, {Grants: false, OwnerSets: false}, {Grants: true, OwnerSets: false}}); got {
		t.Fatal("switched off by the owner, then switched on by a design")
	}
}

func TestStewardIsOfferedWebSearchOnlyWithGemini(t *testing.T) {
	if got := engine.StewardGrantsFor(providers.NewOpenAICompatible("other", "http://localhost", "k", "m")); slices.Contains(got, "web_search") {
		t.Fatalf("offered %v", got)
	}
	if got := engine.StewardGrantsFor(providers.NewGemini("http://localhost", "k", "gemini-3.8-flash")); !slices.Contains(got, "web_search") {
		t.Fatalf("offered %v", got)
	}
}

// The turn itself holds 1 of the 1.02 dollars, so no money is left for a search.
func TestAWebSearchNeedsRoomInTheBudget(t *testing.T) {
	gemini := &fakeGemini{cite: func(string) string { return "product" }}
	f, _, c := webCase(t, gemini, func(d *domains.Domain) { d.SpendingLimit = 1.02 })
	_, _ = f.Propose(c.ID, "")
	if gemini.searches != 0 {
		t.Fatalf("%d searches went past the spending limit", gemini.searches)
	}
	if !strings.Contains(strings.Join(gemini.bodies, "\n"), "no search was made") {
		t.Fatal("the agent was not told why")
	}
	spent, err := f.Store.BudgetSnapshot("recalls", 1.02)
	if err != nil || spent["reserved"] != 0 {
		t.Fatalf("money is still held: %v %v", spent, err)
	}
}

// Each turn holds only a cent, so the searches themselves must keep to the limit.
func TestSearchesInOneTurnCannotSpendTheSameMoney(t *testing.T) {
	gemini := &fakeGemini{cite: func(string) string { return "product" }, again: 3}
	f, _, c := webCase(t, gemini, func(d *domains.Domain) {
		d.SpendingLimit, d.UnitCosts = 0.065, map[string]float64{"propose": 0.01}
	})
	_, _ = f.Propose(c.ID, "")
	if gemini.asked != 3 || gemini.searches != 1 {
		t.Fatalf("%d of %d searches were made", gemini.searches, gemini.asked)
	}
	spent, err := f.Store.BudgetSnapshot("recalls", 0.065)
	if err != nil || spent["committed"] < 0.014 || spent["committed"] > 0.028 || spent["reserved"] > 1e-9 {
		t.Fatalf("the search must be paid once: %v %v", spent, err)
	}
}
