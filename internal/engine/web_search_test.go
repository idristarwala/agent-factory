package engine_test

import (
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const claim = "The recall was announced on 3 May."

var sourceID = regexp.MustCompile(`web_[0-9a-f]{32}_1`)

// fakeGemini searches when asked to and cites whatever cite returns for the
// source id it was shown.
type fakeGemini struct {
	mu       sync.Mutex
	searches int
	noSource bool
	// again is how many searches the agent asks for, one after another.
	again  int
	asked  int
	cite   func(seen string) string
	bodies []string
}

func (g *fakeGemini) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	body := string(raw)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.bodies = append(g.bodies, body)
	part, meta := map[string]any{}, map[string]any{}
	seen := sourceID.FindString(body)
	reply := `{"answer":"yes","answer_kind":"yes","reasons":["the web says so"],"doubt":0.1,"cited_evidence":["` + g.cite(seen) + `"]}`
	switch {
	case strings.Contains(body, `"google_search"`):
		g.searches++
		part["text"] = claim
		meta["webSearchQueries"] = []string{"widget recall"}
		if !g.noSource {
			meta["searchEntryPoint"] = map[string]any{"renderedContent": "<div>widget recall</div>"}
			meta["groundingChunks"] = []any{map[string]any{"web": map[string]any{"uri": "https://news.example/recall", "title": "news.example"}}}
			meta["groundingSupports"] = []any{map[string]any{"segment": map[string]any{"endIndex": len(claim), "text": claim}, "groundingChunkIndices": []int{0}}}
		}
	case strings.Contains(body, `"functionDeclarations"`) && (!strings.Contains(body, `"functionResponse"`) || g.asked < g.again):
		g.asked++
		part["functionCall"] = map[string]any{"name": "web_search", "args": map[string]any{"query": "Was the widget recalled?"}}
	case strings.Contains(body, "You are one member of a team"):
		part["text"] = `{"finding":"Recalled on 3 May [` + seen + `]","reasons":["news"]}`
	case strings.Contains(body, "You form the team"), strings.Contains(body, "The team has reported."):
		part["text"] = `{"specialists":[]}`
	default:
		part["text"] = reply
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"candidates":    []any{map[string]any{"content": map[string]any{"parts": []any{part}}, "finishReason": "STOP", "groundingMetadata": meta}},
		"usageMetadata": map[string]any{"promptTokenCount": 100, "candidatesTokenCount": 10, "totalTokenCount": 110},
	})
}

func webCase(t *testing.T, gemini http.Handler, change func(*domains.Domain)) (*engine.Factory, model.Domain, model.Case) {
	t.Helper()
	llm := httptest.NewServer(gemini)
	t.Cleanup(llm.Close)
	f, err := engine.Open(t.TempDir()+"/web.db", providers.NewGemini(llm.URL, "k", "gemini-3.8-flash"), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	def := &domains.Domain{
		ID: "recalls", Version: "1", Goal: "Spot recalls", CaseDefinition: "product", AllowedAnswers: []string{"yes", "no"},
		Skill: "Say whether the product was recalled.", Sources: []map[string]any{{"name": "product"}},
		Checks: []map[string]any{{"name": "format"}, {"name": "allowed"}, {"name": "citations"}}, Authorities: map[string][]string{"owner": {"decide", "policy"}},
		Risk: "low", HMax: 0.05, SpendingLimit: 5, ExpertTimeLimit: 40, ExecutionMode: model.ModePractice,
		WebSearch: model.WebSearchConfig{Enabled: true},
	}
	if change != nil {
		change(def)
	}
	d, _, err := f.LoadDomainDefinitionFromAPI("", def, nil)
	if err != nil {
		t.Fatal(err)
	}
	return f, d, newWebCase(t, f, d)
}

func newWebCase(t *testing.T, f *engine.Factory, d model.Domain) model.Case {
	t.Helper()
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: d.ID, ItemID: ids.New("widget"), AutoAdvance: &auto, Unattended: true,
		Evidence: []engine.InlineEvidence{{Name: "product", Value: "widget", Status: "present"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func citeSeen(seen string) string { return seen }

func assertCitesTheWeb(t *testing.T, f *engine.Factory, prop model.Proposal, calls int) {
	t.Helper()
	if len(prop.WebSources) != 1 || prop.WebSources[0].URL != "https://news.example/recall" || prop.WebSources[0].ID != prop.CitedEvidence[0] {
		t.Fatalf("sources %+v, cited %v", prop.WebSources, prop.CitedEvidence)
	}
	if got := prop.WebSources[0].Passages; len(got) != 1 || got[0] != claim {
		t.Fatalf("passages %v", got)
	}
	if len(prop.WebSuggestions) != 1 || prop.WebSuggestions[0] != "<div>widget recall</div>" {
		t.Fatalf("suggestions %v", prop.WebSuggestions)
	}
	results, err := f.Check(prop.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, result := range results {
		if result.CheckName == "citations" && result.Finding != model.CheckPassed {
			t.Fatalf("citations check: %+v", result)
		}
	}
	raw, err := f.Store.Get("case", prop.CaseID)
	if err != nil || raw["tainted"] != true {
		t.Fatalf("a case that read the web must be marked: %v %v", raw["tainted"], err)
	}
	spent, err := f.Store.BudgetSnapshot("recalls", 5)
	if err != nil {
		t.Fatal(err)
	}
	// Every call reads 100 tokens and writes 10. The search adds its fee.
	price, ok := providers.LookupPrice("gemini-3.8-flash")
	if !ok {
		t.Fatal("the test model has no price")
	}
	tokens := float64(calls) * (100*price.PromptUSDPerMillion + 10*price.CompletionUSDPerMillion) / 1e6
	if got := spent["committed"]; math.Abs(got-tokens-0.014) > 1e-9 {
		t.Fatalf("%d calls and one search cost %v: %v", calls, tokens+0.014, spent)
	}
}

func TestAnswerCitesWebSources(t *testing.T) {
	gemini := &fakeGemini{cite: citeSeen}
	f, _, c := webCase(t, gemini, nil)
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	assertCitesTheWeb(t, f, prop, len(gemini.bodies))
	if gemini.searches != 1 {
		t.Fatalf("%d searches", gemini.searches)
	}
}

func TestTeamMemberCanSearchTheWeb(t *testing.T) {
	gemini := &fakeGemini{cite: citeSeen}
	open := false
	f, _, c := webCase(t, gemini, func(d *domains.Domain) {
		d.TeamMode = model.TeamSpecialists
		d.Specialists = []model.SpecialistTemplate{{ID: "scout", Role: "scout", Prompt: "Look it up.", Tools: []string{"web_search"}, Reports: model.ReportsFinding}}
		d.SpecialistPolicy = model.SpecialistPolicy{MaxSpecialists: 2, MaxTotalTokens: 60000, MaxCostUSD: 2, MaxTurnsPerSpecialist: 3, RequireBaselineGate: &open}
	})
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if prop.SpecialistTraceID == "" {
		t.Fatal("the team did not run")
	}
	assertCitesTheWeb(t, f, prop, len(gemini.bodies))
}

func TestInventedAndBorrowedWebSourcesAreRefused(t *testing.T) {
	gemini := &fakeGemini{cite: func(string) string { return "web_00000000000000000000000000000000_1" }}
	f, d, c := webCase(t, gemini, nil)
	if prop, err := f.Propose(c.ID, ""); err == nil {
		t.Fatalf("an invented source was accepted: %+v", prop.CitedEvidence)
	}
	other := ""
	gemini.cite = func(seen string) string { other = seen; return seen }
	if _, err := f.Propose(newWebCase(t, f, d).ID, ""); err != nil {
		t.Fatal(err)
	}
	borrowed := other
	gemini.cite = func(string) string { return borrowed }
	if prop, err := f.Propose(newWebCase(t, f, d).ID, ""); err == nil {
		t.Fatalf("a source from another case was accepted: %+v", prop.CitedEvidence)
	}
}

func TestSearchWithoutSourcesTeachesNothing(t *testing.T) {
	gemini := &fakeGemini{noSource: true, cite: func(string) string { return "" }}
	f, _, c := webCase(t, gemini, nil)
	_, _ = f.Propose(c.ID, "")
	last := gemini.bodies[len(gemini.bodies)-1]
	if !strings.Contains(last, "treat the fact as unknown") || strings.Contains(last, claim) {
		t.Fatalf("an unsourced claim reached the model: %s", last)
	}
}

func TestWebSearchIsOffByDefault(t *testing.T) {
	gemini := &fakeGemini{cite: func(string) string { return "" }}
	f, _, c := webCase(t, gemini, func(d *domains.Domain) { d.WebSearch.Enabled = false })
	_, _ = f.Propose(c.ID, "")
	for _, body := range gemini.bodies {
		if strings.Contains(body, "web_search") || strings.Contains(body, "google_search") {
			t.Fatalf("web search was offered: %s", body)
		}
	}
}

func TestWebSearchSaysWhichModelItNeeds(t *testing.T) {
	var bodies []string
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		message := map[string]any{"content": `{"answer":"no","reasons":["unknown"],"doubt":0.9,"cited_evidence":[]}`}
		if len(bodies) == 1 {
			message = map[string]any{"content": "", "tool_calls": []any{map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "web_search", "arguments": `{"query":"recall?"}`}}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"finish_reason": "stop", "message": message}}})
	}))
	t.Cleanup(llm.Close)
	f, _, c := webCase(t, &fakeGemini{cite: citeSeen}, nil)
	f.Provider = providers.NewOpenAI(llm.URL, "k", "m")
	f.Roles = providers.RoleSet{Default: f.Provider}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(bodies[len(bodies)-1], "web search needs a worker model that can search the web") {
		t.Fatalf("the agent was not told why: %s", bodies[len(bodies)-1])
	}
}

func TestTheFactoryNeverLearnsFromTheWeb(t *testing.T) {
	for name, web := range map[string]bool{"without the web": false, "with the web": true} {
		t.Run(name, func(t *testing.T) {
			fact := ""
			gemini := &fakeGemini{cite: func(seen string) string {
				if seen == "" {
					return fact
				}
				return seen
			}}
			f, d, c := webCase(t, gemini, func(def *domains.Domain) { def.WebSearch.Enabled = web })
			ana := model.Person{ID: "ana", Name: "Ana", Authorities: []string{"owner"}}
			f.People[ana.ID] = ana
			if err := f.Store.Put("person", ana.ID, ana); err != nil {
				t.Fatal(err)
			}
			settle := func(c model.Case, verdict string) model.Proposal {
				t.Helper()
				facts, err := f.SnapshotFacts(c.SnapshotID)
				if err != nil || len(facts) == 0 {
					t.Fatalf("facts %v: %v", facts, err)
				}
				fact = facts[0].ID
				prop, err := f.Propose(c.ID, "")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := f.Check(prop.ID, nil); err != nil {
					t.Fatal(err)
				}
				if _, err := f.Decide(prop.ID, "ana", verdict, "checked by hand", ""); err != nil {
					t.Fatal(err)
				}
				return prop
			}
			settle(c, "accept")
			second := newWebCase(t, f, d)
			settle(second, "reject")
			learned := !web
			for _, id := range []string{c.ID, second.ID} {
				rec := model.ShadowRecord{ID: ids.New("shadow"), DomainID: d.ID, CaseID: id, Compared: true, CreatedAt: f.Clock.NowISO()}
				if err := f.Store.Put("shadow_record", rec.ID, rec); err != nil {
					t.Fatal(err)
				}
			}
			gaps, err := f.MineGaps(d.ID, "30d")
			disagree := slices.ContainsFunc(gaps, func(gap model.Gap) bool { return gap.Kind == "shadow_disagreement" })
			if err != nil || disagree != learned || (web && len(gaps) > 0) {
				t.Fatalf("gaps %+v: %v", gaps, err)
			}

			settled, err := f.SettledCasesForTest(d.ID)
			if err != nil || (len(settled) > 0) != learned {
				t.Fatalf("settled cases to learn from: %v %v", settled, err)
			}
			if d, err = f.SetDecisionMemory(d.ID, "ana", true, 3); err != nil {
				t.Fatal(err)
			}
			prop := settle(newWebCase(t, f, d), "accept")
			if (len(prop.MemoryCitations) > 0) != learned {
				t.Fatalf("precedents %+v", prop.MemoryCitations)
			}
			for _, kind := range []string{model.MemoryKindPrecedent, model.MemoryKindAntiPrecedent} {
				if kept, err := f.ListDomainMemories(d.ID, kind); err != nil || (len(kept) > 0) != learned {
					t.Fatalf("%s memories %+v: %v", kind, kept, err)
				}
			}
			for tool, args := range map[string]map[string]any{
				"memory":             {"command": "create", "path": "/memories/domain/note.md", "file_text": claim},
				"ingest_wiki_source": {"content": claim},
				"put_wiki_page":      {"path": "recalls.md", "body": claim},
			} {
				err := f.HandleMemoryAndWikiTool(c, d, tool, args)
				if refused := err != nil && strings.Contains(err.Error(), "must not be remembered"); refused != web {
					t.Fatalf("%s: %v", tool, err)
				}
			}
		})
	}
}

func TestAVerifierSeesTheSourcesOfASingleField(t *testing.T) {
	gemini := &fakeGemini{cite: citeSeen}
	f, _, c := webCase(t, gemini, nil)
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	web := prop.WebSources[0].ID
	fields := []any{map[string]any{"name": "answer", "cited_evidence": []any{web, "web_00000000000000000000000000000000_1"}}}
	if got := f.WithFieldSources(c.ID, []string{"ev_1"}, fields); !slices.Equal(got, []string{"ev_1", web}) {
		t.Fatalf("cited %v", got)
	}
}
