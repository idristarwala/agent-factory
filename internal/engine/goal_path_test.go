package engine_test

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func incidentRecords() []map[string]any {
	var out []map[string]any
	for i := 0; i < 240; i++ {
		site := string(rune('A' + (i/7)%4))
		value := 10 + float64(i%5)*0.3
		if site == "C" {
			value += 8
		}
		out = append(out, map[string]any{"id": fmt.Sprintf("i%d", i), "site": site, "incidents": value, "staff": float64(3 + i%6), "cost": float64(90 + i%11)})
	}
	return out
}

func TestInvestigationPicksTheMeasureTheQuestionNames(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	run, err := f.StartInvestigation(engine.InvestigationRequest{DomainID: d.ID, Question: "why are incidents rising?", Records: incidentRecords(), Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	if run.NoPattern || len(run.Measures) != 1 || run.Measures[0] != "incidents" || !strings.Contains(run.Warning, "incidents") {
		t.Fatalf("no_pattern=%v measures=%v warning=%q", run.NoPattern, run.Measures, run.Warning)
	}
	if run.Patterns[0]["validation_status"] != "holdout_consistent" {
		t.Fatalf("holdout must check the chosen measure: %v", run.Patterns[0])
	}
	timed := incidentRecords()
	for i, row := range timed {
		row["ts"] = fmt.Sprintf("2026-03-%02dT%02d:00:00Z", 1+i/24, i%24)
	}
	withTime, err := f.StartInvestigation(engine.InvestigationRequest{DomainID: d.ID, Question: "why are incidents rising?", Records: timed, Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	if withTime.NoPattern || len(withTime.Patterns) == 0 || withTime.Patterns[0]["validation_status"] != "holdout_consistent" {
		t.Fatalf("a timed copy of the same records must still confirm: %#v", withTime.Patterns)
	}
	vague, err := f.StartInvestigation(engine.InvestigationRequest{DomainID: d.ID, Question: "what is going on?", Records: incidentRecords(), Wait: true})
	if vague.NoPattern || !strings.Contains(vague.Error+fmt.Sprint(err), "cost, incidents, staff") {
		t.Fatalf("an unclear question must say which columns it could mean: no_pattern=%v error=%q err=%v", vague.NoPattern, vague.Error, err)
	}
}

func TestConfirmedInvestigationKeepsItsRequest(t *testing.T) {
	engine.SetIntakeDefaultOffForTests(false)
	t.Cleanup(func() { engine.SetIntakeDefaultOffForTests(true) })
	f := openIntakeFactory(t, "keep-request.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, nil)
	run, err := f.StartInvestigation(engine.InvestigationRequest{
		DomainID: d.ID, Question: "what is going on?", Records: incidentRecords(),
		Measures: []string{"incidents"}, GroupBy: []string{"site"}, MaxRows: 200,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ConfirmIntake(run.IntakeID, engine.IntakeConfirmInput{ActorID: "owner-1"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 200 && run.Status != model.InvestigationCompleted && run.Status != model.InvestigationFailed; i++ {
		time.Sleep(10 * time.Millisecond)
		if run, err = f.GetInvestigation(run.ID); err != nil {
			t.Fatal(err)
		}
	}
	if run.NoPattern || len(run.Patterns) == 0 || !run.Truncated {
		t.Fatalf("measure, groups or row limit was lost: status=%s no_pattern=%v truncated=%v error=%q", run.Status, run.NoPattern, run.Truncated, run.Error)
	}
}

func TestPlainLanguageSuccessGuidesThePlan(t *testing.T) {
	f := openIntakeFactory(t, "success.db")
	d := defineIntakeDomain(t, f, model.GovernanceHybrid, enabledIntake())
	for answer, checked := range map[string]bool{"every red listing shares a group": false, "always_fail": true} {
		c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: answer})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.ConfirmIntake(c.IntakeID, engine.IntakeConfirmInput{ActorID: "owner-1", Answers: map[string]string{"success": answer}}); err != nil {
			t.Fatal(err)
		}
		eval, err := f.EvaluateCaseDone(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if eval.Unchecked == checked || eval.Passed == checked {
			t.Fatalf("%q: %#v", answer, eval)
		}
		got, err := f.Store.Get("case", c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(fmt.Sprint(got["success_means"]), answer) == checked {
			t.Fatalf("%q: success %v", answer, got["success_means"])
		}
	}
}

// The coordinator must be able to return a team through a provider that enforces its schema.
func TestCoordinatorCanReturnATeam(t *testing.T) {
	t.Run("operator pack", func(t *testing.T) { coordinatorReturnsATeam(t, false) })
	t.Run("API pack", func(t *testing.T) { coordinatorReturnsATeam(t, true) })
}

func coordinatorReturnsATeam(t *testing.T, fromHTTP bool) {
	var mu sync.Mutex
	var planned map[string]any
	roles := map[string]bool{}
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		content := `{"answer":"grouped","reasons":["same model"],"doubt":0.1,"cited_evidence":[]}`
		mu.Lock()
		if strings.Contains(string(raw), "You are the coordinator") {
			planned = body
			content = `{"specialists":[{"id":"width","role":"width-checker","prompt":"Compare widths.","tools":[],"model_tier":""}]}`
		} else if strings.Contains(string(raw), "Compare widths.") {
			roles["width"] = true
		}
		mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": content}}},
			"usage":   map[string]any{"prompt_tokens": 1, "completion_tokens": 1, "total_tokens": 2},
		})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "test-model")
	f, err := engine.Open(t.TempDir()+"/team.db", providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	off := false
	d, _, err := f.Define(engine.DefineInput{
		FromHTTP: fromHTTP, Skill: "Group listings that match.",
		Goal: "Group synthetic listings", AllowedAnswers: []string{"grouped", "split"}, CaseDefinition: "listing_set",
		Authorities: map[string][]string{"owner": {"decide", "policy"}}, People: []model.Person{owner()},
		Risk: "low", SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20, RandomReviewRate: engine.Float64Ptr(-1),
		TeamMode: model.TeamSpecialists, SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &off},
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := f.Admit(d.ID, "set-1", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ObserveRecords(c.ID, []engine.InlineEvidence{{Name: "listings", Status: "present", Value: "two", Source: "test"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Propose(c.ID, ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fmt.Sprint(planned["messages"]), "You form the team for this job") {
		t.Fatalf("coordinator was not given its task: %v", planned["messages"])
	}
	schema := fmt.Sprint(planned["response_format"])
	if !strings.Contains(schema, "specialists") || strings.Contains(schema, "answer_kind") {
		t.Fatalf("coordinator schema: %s", schema)
	}
	if !roles["width"] {
		t.Fatal("the specialist the coordinator asked for never ran")
	}
}
