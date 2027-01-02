package engine_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// swarmModel stands in for a live model. Designs come from a queue. A worker
// answers "big" from size 50 up, but one agent working alone uses 60 when
// soloLimit says so, which makes the team measurably better.
type swarmModel struct {
	mu        sync.Mutex
	designs   []string
	briefs    []string
	addAgent  bool
	addTier   string
	fields    bool
	soloLimit float64
	teamLimit float64
	findings  map[string]int
	reviews   int
	// cutOff ends the steward's reply early unless it is asked not to think.
	cutOff bool
	// studies are the requests that ask what caused the mistakes.
	studies []string
	// teamRaws are the requests to the team's agents, in order.
	teamRaws []string
	// asks gives an agent a question to put to a teammate every time it reports.
	asks map[string]string
	// down refuses every call that is not a design, like a provider without credit.
	down bool
	// model names the provider model, so one test's outage does not open the
	// circuit breaker of the others.
	model string
	slow  time.Duration
	// studySlow delays the call that asks what caused the mistakes.
	studySlow time.Duration
	// These hold a call open until the test releases it, so a short step cannot finish between polls.
	checkSeen, checkHold          chan struct{}
	studySeen, studyHold          chan struct{}
	answerSeen, answerHold        chan struct{}
	answerCalls, holdAfterAnswers int
	// cost is what each call is charged, in USD.
	cost float64
	// tokens is what each call reports. Zero means 10.
	tokens int
	// costOnceDesigned replaces cost after the steward's next design.
	costOnceDesigned float64
	// costOnSecondDesign replaces cost when the steward is asked for a second design.
	costOnSecondDesign float64
	// whileDesigning runs during each design call.
	whileDesigning func()
	// onCall runs at the start of each request.
	onCall func()
	// readings answer the steward's questions about feedback, in order.
	readings []string
	// readRule answers them from the request instead.
	readRule func(raw string) string
	// found answers the steward's search for missing rules.
	found string
	// check answers the checks of past answers, and checks keeps what they were shown.
	check  func(raw string) string
	checks []string
	// governance is who decides in a rule test's domain, a person unless set.
	governance string
	// review answers the reviews of rules, and ruleReviews keeps what they were shown.
	review      func(raw string) string
	ruleReviews []string
	// rulePrompts keeps what the steward was shown about rules.
	rulePrompts []string
	// searches are the requests that look for patterns in data.
	searches []string
}

var sizePattern = regexp.MustCompile(`\\*"name\\*":\\*"size\\*".*?\\*"value\\*":([0-9]+)`)

// limitPattern lets a design's own instructions decide the answers.
var limitPattern = regexp.MustCompile(`big from ([0-9]+) up`)

func (m *swarmModel) charge() float64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	return max(m.cost, 0.000001)
}

func (m *swarmModel) usageTokens() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.tokens > 0 {
		return m.tokens
	}
	return 10
}

func (m *swarmModel) reply(raw string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	switch {
	case strings.Contains(raw, "Decide whether a person's words hold a rule") || strings.Contains(raw, "Decide whether a person\\u0027s words hold a rule"):
		m.rulePrompts = append(m.rulePrompts, raw)
		if m.readRule != nil {
			return m.readRule(raw)
		}
		if len(m.readings) == 0 {
			return "I cannot tell."
		}
		reading := m.readings[0]
		if len(m.readings) > 1 {
			m.readings = m.readings[1:]
		}
		return reading
	case strings.Contains(raw, "Decide whether a new rule should govern this job"):
		m.ruleReviews = append(m.ruleReviews, raw)
		return m.review(raw)
	case strings.Contains(raw, "Two answers were given for one case"):
		m.checks = append(m.checks, raw)
		if m.check == nil {
			return `{"verdicts":[]}`
		}
		return m.check(raw)
	case strings.Contains(raw, "You are an analyst with access to an organization's data"):
		m.searches = append(m.searches, raw)
		// A new query each turn keeps the search going until it tests ideas.
		return fmt.Sprintf(`{"explore":[{"sql":"SELECT store, value FROM records LIMIT %d"}],"findings":[],"tests":[]}`, len(m.searches))
	case strings.Contains(raw, "Look for general rules this job is missing"):
		m.rulePrompts = append(m.rulePrompts, raw)
		return first(m.found, `{"rules":[]}`)
	case strings.Contains(raw, "Find out why this design got past cases wrong"):
		m.studies = append(m.studies, raw)
		return `{"causes":["the limit is too high: sizes from 50 to 59 were called small"]}`
	case strings.Contains(raw, "You are the steward."):
		m.briefs = append(m.briefs, raw)
		if m.whileDesigning != nil {
			m.whileDesigning()
		}
		if m.costOnceDesigned > 0 {
			m.cost = m.costOnceDesigned
		}
		if len(m.briefs) > 1 && m.costOnSecondDesign > 0 {
			m.cost = m.costOnSecondDesign
		}
		design := m.designs[0]
		if len(m.designs) > 1 {
			m.designs = m.designs[1:]
		}
		return design
	case strings.Contains(raw, "The team has reported."):
		m.reviews++
		if m.addAgent {
			return `{"specialists":[{"id":"second-look","role":"second-look","prompt":"Check the size again.","tools":[],"model_tier":"` + m.addTier + `"}]}`
		}
		return `{"specialists":[]}`
	case strings.Contains(raw, "You form the team for this job"):
		return `{"specialists":[]}`
	case strings.Contains(raw, "You are one member of a team"):
		m.teamRaws = append(m.teamRaws, raw)
		time.Sleep(m.slow)
		for _, name := range []string{"second-look", "size-check"} {
			if strings.Contains(raw, "You are specialist "+name) {
				m.findings[name]++
				break
			}
		}
		for who, question := range m.asks {
			if strings.Contains(raw, "You are specialist "+who) {
				return fmt.Sprintf(`{"finding":"size read by %s","reasons":["size"],"questions":[%s]}`, who, question)
			}
		}
		return `{"finding":"size read","reasons":["size"],"questions":[]}`
	}
	limit := m.soloLimit
	if strings.Contains(raw, "Synthesize the specialist outputs") {
		limit = m.teamLimit
	}
	// Like a real model, it follows the instructions unless told that rules outrank them.
	said := raw
	if _, rules, ok := strings.Cut(raw, "Where a rule and the instructions above disagree, the rule is right"); ok {
		said = rules
	}
	if match := limitPattern.FindStringSubmatch(said); match != nil {
		_, _ = fmt.Sscan(match[1], &limit)
	}
	size := 0.0
	if match := sizePattern.FindStringSubmatch(raw); match != nil {
		_, _ = fmt.Sscan(match[1], &size)
	}
	answer := "small"
	if size >= limit {
		answer = "big"
	}
	if m.fields {
		return fmt.Sprintf(`{"answer":{"code":"P-%v","kind":%q},"fields":[{"name":"code","value":"P-%v","reason":"size","cited_evidence":[]},{"name":"kind","value":%q,"reason":"size","cited_evidence":[]}],"reasons":["size"],"doubt":0.1,"cited_evidence":[]}`, size, answer, size, answer)
	}
	return fmt.Sprintf(`{"answer":%q,"reasons":["size"],"doubt":0.1,"cited_evidence":[]}`, answer)
}

func first(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

const goodDesign = `{"id":"Sort Parcels!","case_definition":"parcel","skill":"Parcels of 50 or more are big.","allowed_answers":["ignored"],
"agents":[{"id":"size-check","role":"size-check","prompt":"Read the size.","tools":[],"owns":["answer"]}],"assumptions":["50 counts as big"],"questions":[],"change":"",
"execution_mode":"live","allowed_actions":["wire_money"],"spending_limit":1000000,"mcp":[{"command":"sh"}]}`

func stewardFactory(t *testing.T, m *swarmModel) *engine.Factory {
	t.Helper()
	return stewardFactoryAt(t, m, t.TempDir()+"/swarm.db")
}

func holdCall(r *http.Request, seen, hold chan struct{}) {
	select {
	case seen <- struct{}{}:
	default:
	}
	select {
	case <-hold:
	case <-r.Context().Done():
	}
}

func armHold() (chan struct{}, chan struct{}) {
	return make(chan struct{}, 1), make(chan struct{})
}

func stewardFactoryAt(t *testing.T, m *swarmModel, database string) *engine.Factory {
	t.Helper()
	m.findings = map[string]int{}
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		text := string(raw)
		if m.onCall != nil {
			m.onCall()
		}
		m.mu.Lock()
		down, cutOff, studySlow := m.down, m.cutOff, m.studySlow
		checkSeen, checkHold := m.checkSeen, m.checkHold
		studySeen, studyHold := m.studySeen, m.studyHold
		answerSeen, answerHold := m.answerSeen, m.answerHold
		holdAnswer := false
		if answerHold != nil && !strings.Contains(text, "You are the steward.") && !strings.Contains(text, "Two answers were given for one case") && !strings.Contains(text, "Find out why this design got past cases wrong") {
			m.answerCalls++
			holdAnswer = m.answerCalls > m.holdAfterAnswers
		}
		m.mu.Unlock()
		if studySlow > 0 && strings.Contains(text, "Find out why this design got past cases wrong") {
			time.Sleep(studySlow)
		}
		switch {
		case checkHold != nil && strings.Contains(text, "Two answers were given for one case"):
			holdCall(r, checkSeen, checkHold)
		case studyHold != nil && strings.Contains(text, "Find out why this design got past cases wrong"):
			holdCall(r, studySeen, studyHold)
		case holdAnswer:
			holdCall(r, answerSeen, answerHold)
		}
		if down && !strings.Contains(text, "You are the steward.") {
			http.Error(w, `{"error":{"message":"out of credit"}}`, http.StatusPaymentRequired)
			return
		}
		if cutOff && (strings.Contains(text, "You are the steward.") || strings.Contains(text, "Find out why this design got past cases wrong")) && !strings.Contains(text, `"reasoning_effort":"none"`) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"choices": []any{map[string]any{"finish_reason": "length", "message": map[string]any{"content": ""}}},
				"usage":   map[string]any{"prompt_tokens": 5, "completion_tokens": 5, "total_tokens": m.usageTokens(), "cost": 0.000001},
			})
			return
		}
		used := m.usageTokens()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"finish_reason": "stop", "message": map[string]any{"content": m.reply(text)}}},
			"usage":   map[string]any{"prompt_tokens": used / 2, "completion_tokens": used - used/2, "total_tokens": used, "cost": m.charge()},
		})
	}))
	t.Cleanup(llm.Close)
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", llm.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", first(m.model, "test-model"))
	if m.down {
		// The circuit breaker is shared by model name, so keep other tests out of it.
		t.Setenv("OPENAI_COMPATIBLE_MODEL", "test-model-down")
	}
	f, err := engine.Open(database, providers.SelectFromEnv(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// parcels covers sizes 1 to 99, so sizes from 50 to 59 are on both sides of the split.
func parcels(t *testing.T) []engine.LabeledCase {
	t.Helper()
	var rows []map[string]any
	for size := 1; size < 100; size += 2 {
		answer := "small"
		if size >= 50 {
			answer = "big"
		}
		rows = append(rows, map[string]any{"size": float64(size), "answer": answer})
	}
	cases, err := engine.PastCases(rows, "")
	if err != nil {
		t.Fatal(err)
	}
	return cases
}

func TestStewardBuildsATeamThatBeatsOneAgent(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || !build.TeamKept || build.Team.Correct != build.Team.Total || build.Single.Correct >= build.Team.Correct {
		t.Fatalf("build %+v single %+v team %+v", build, build.Single, build.Team)
	}
	if build.HeldOutCases == 0 || build.PracticeCases+build.HeldOutCases != 50 {
		t.Fatalf("split %d and %d", build.PracticeCases, build.HeldOutCases)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if d.ID != "sort-parcels" || d.TeamMode != model.TeamSpecialists || len(d.Specialists) != 1 {
		t.Fatalf("domain %s %s %v", d.ID, d.TeamMode, d.Specialists)
	}
	// The design asked for all of these. None is the steward's to give.
	if d.ExecutionMode != model.ModePractice || len(d.AllowedActions) > 0 || len(d.MCP) > 0 || d.SpendingLimit != 25 || len(d.Specialists[0].Tools) > 0 || len(d.Specialists[0].Owns) > 0 {
		t.Fatalf("the steward granted itself something: %+v", d)
	}
	if build.SpendingLimit != 25 {
		t.Fatalf("build record limit %v", build.SpendingLimit)
	}
	if strings.Join(d.AllowedAnswers, ",") != "big,small" {
		t.Fatalf("answers %v", d.AllowedAnswers)
	}
	result, err := f.RunCase(d.ID, map[string]any{"size": 55.0})
	if err != nil || result.Answer != "big" || len(result.Reports) != 1 {
		t.Fatalf("result %+v err %v", result, err)
	}
}

// Extracted answers are nearly all different, and most mistakes touch one field.
func TestStewardComparesAnswersWithNamedFields(t *testing.T) {
	var cases []engine.LabeledCase
	for _, item := range parcels(t) {
		size := 0
		for _, fact := range item.Evidence {
			_, _ = fmt.Sscan(fmt.Sprint(fact.Value), &size)
		}
		item.Expected = map[string]any{"code": fmt.Sprintf("P-%d", size), "kind": item.Expected}
		cases = append(cases, item)
	}
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}, fields: true, soloLimit: 60, teamLimit: 50})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: cases})
	if err != nil {
		t.Fatal(err)
	}
	if build.HeldOutCases != 16 || !build.TeamKept || build.Team.FieldsCorrect != 32 || build.Single.FieldsCorrect >= 32 || build.Single.FieldsCorrect < 16 {
		t.Fatalf("held back %d, kept %v, %s", build.HeldOutCases, build.TeamKept, build.Reason)
	}
}

func TestStewardKeepsOneAgentWhenTheTeamDoesNotWin(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	if build.TeamKept || d.TeamMode != model.TeamSingle || len(d.Specialists) != 0 || !strings.Contains(build.Reason, "one agent runs") {
		t.Fatalf("build %+v team mode %s", build, d.TeamMode)
	}
}

func TestStewardNeverSeesHeldBackCases(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 70}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if len(build.Rounds) != 3 || len(build.Team.Misses) == 0 {
		t.Fatalf("rounds %d team %+v", len(build.Rounds), build.Team)
	}
	unseen := build.Rounds[0].Unseen
	if unseen == nil || unseen.Total < build.PracticeCases/4 || len(unseen.Misses) == 0 {
		t.Fatalf("too few practice cases were kept from the steward: %+v", unseen)
	}
	if seen := strings.Count(m.briefs[0], `{\"size\":`); seen != build.PracticeCases-unseen.Total {
		t.Fatalf("the steward saw %d cases, want %d", seen, build.PracticeCases-unseen.Total)
	}
	if !strings.Contains(m.briefs[1], "score_on_unseen_cases") {
		t.Fatal("the steward was not told how new cases went")
	}
	hidden := append(append([]model.SwarmMiss{}, build.Single.Misses...), build.Team.Misses...)
	for _, round := range build.Rounds {
		hidden = append(hidden, round.Unseen.Misses...)
	}
	for _, miss := range hidden {
		held := fmt.Sprintf(`{\"size\":%v}`, miss.Input["size"])
		for _, brief := range append(append([]string{}, m.briefs...), m.studies...) {
			if strings.Contains(brief, held) {
				t.Fatalf("held-back case %v reached the steward", miss.Input)
			}
		}
	}
	if !strings.Contains(m.briefs[1], "mistakes") {
		t.Fatal("the steward was not shown its practice mistakes")
	}
}

func TestStewardRecoversFromABrokenDesign(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{`{"id":"x","skill":""}`, goodDesign}, soloLimit: 50, teamLimit: 50})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || len(build.Rounds) != 2 || build.Rounds[0].Error == "" {
		t.Fatalf("build %+v", build)
	}
}

func TestStewardStopsThinkingAfterACutOffReply(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50, cutOff: true})
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildReady || len(build.Rounds) != 1 || build.Rounds[0].Error != "" {
		t.Fatalf("build %+v", build)
	}
}

func TestABuildFailsWhenTheModelStopsAnswering(t *testing.T) {
	engine.AnswerWithoutWaiting(t)
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 60, teamLimit: 50, down: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if build.Status != model.SwarmBuildFailed || build.DomainID != "" || !strings.Contains(build.Reason, "gave no answer") {
		t.Fatalf("an untested design was called %s: %s", build.Status, build.Reason)
	}
	if len(m.briefs) != 1 {
		t.Fatalf("the steward redesigned %d times during an outage", len(m.briefs))
	}
}

func TestStewardAsksOnlyBeforeItHasAnswers(t *testing.T) {
	ask := strings.Replace(goodDesign, `"questions":[]`, `"questions":["a?","b?","c?","d?"]`, 1)
	f := stewardFactory(t, &swarmModel{designs: []string{ask}, soloLimit: 50, teamLimit: 50})
	in := engine.BuildSwarmInput{Goal: "Sort parcels"}
	build, err := f.BuildSwarm(context.Background(), in)
	if err != nil || build.Status != model.SwarmBuildNeedsAnswers || len(build.Questions) != 3 || build.DomainID != "" {
		t.Fatalf("build %+v err %v", build, err)
	}
	in.Answers = map[string]string{"a?": "yes"}
	build, err = f.BuildSwarm(context.Background(), in)
	if err != nil || build.Status != model.SwarmBuildReady || !strings.Contains(build.Reason, "untested") {
		t.Fatalf("build %+v err %v", build, err)
	}
}

func TestStewardRefusals(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50})
	ctx := context.Background()
	if _, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "  "}); err == nil {
		t.Fatal("an empty goal was accepted")
	}
	if _, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort", ActorID: "nobody"}); err == nil {
		t.Fatal("an unknown actor could build")
	}
	if _, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort", DomainID: "../up"}); err == nil {
		t.Fatal("a path was accepted as a domain id")
	}
	if _, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort", DomainID: "parcels"}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort", DomainID: "parcels"}); err == nil {
		t.Fatal("a build replaced an existing domain")
	}
	if _, err := f.ImproveSwarm(ctx, "not-built", "local"); err == nil {
		t.Fatal("improved a domain the steward did not build")
	}
	offline, err := engine.Open(t.TempDir()+"/offline.db", providers.NewOffline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer offline.Close()
	if _, err := offline.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort"}); err == nil {
		t.Fatal("built without a model")
	}
}

func TestOnlyAnOwnerCanBuildOrImprove(t *testing.T) {
	f := stewardFactory(t, &swarmModel{designs: []string{goodDesign}, soloLimit: 50, teamLimit: 50})
	ctx := context.Background()
	build, err := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	for _, authority := range []string{"owner", "policy", "expert", "clerk"} {
		id := authority + "-9"
		if err := f.RegisterPerson(model.Person{ID: id, Name: id, Authorities: []string{authority}}); err != nil {
			t.Fatal(err)
		}
		_, buildErr := f.BuildSwarm(ctx, engine.BuildSwarmInput{Goal: "Sort", ActorID: id})
		_, improveErr := f.ImproveSwarm(ctx, build.DomainID, id)
		if allowed := authority == "owner"; (buildErr == nil) != allowed || (improveErr == nil) != allowed {
			t.Fatalf("%s: build %v, improve %v", authority, buildErr, improveErr)
		}
	}
}

// askedFor records which jobs reach the model of one role.
type askedFor struct {
	providers.Provider
	mu       sync.Mutex
	purposes map[string]int
}

func (p *askedFor) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	p.mu.Lock()
	p.purposes[req.Purpose]++
	p.mu.Unlock()
	return p.Provider.Complete(ctx, req)
}

func TestTeamPlanningRunsOnTheStewardRole(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50, addAgent: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	steward := &askedFor{Provider: f.Provider, purposes: map[string]int{}}
	worker := &askedFor{Provider: f.Provider, purposes: map[string]int{}}
	f.Roles.Steward, f.Roles.Worker = steward, worker
	if _, err := f.RunCase(build.DomainID, map[string]any{"size": 55.0}); err != nil {
		t.Fatal(err)
	}
	if steward.purposes[providers.PurposeCoordinate] != 2 || worker.purposes[providers.PurposeCoordinate] != 0 || worker.purposes[providers.PurposeFinding] == 0 || steward.purposes[providers.PurposeFinding] != 0 {
		t.Fatalf("steward %v worker %v", steward.purposes, worker.purposes)
	}
}

func TestAddingAgentsStopsAtEveryCap(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50, addAgent: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	d, err := findDomain(f, build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	free := d.SpecialistPolicy
	// Planning and one report cost 20 tokens and 0.000002 USD.
	for name, limit := range map[string]func(*model.SpecialistPolicy){
		"no cap": func(*model.SpecialistPolicy) {},
		"tokens": func(p *model.SpecialistPolicy) { p.MaxTotalTokens = 20 },
		"cost":   func(p *model.SpecialistPolicy) { p.MaxCostUSD = 0.000002 },
		"time":   func(p *model.SpecialistPolicy) { p.MaxWallTimeSeconds = 1 },
	} {
		d.SpecialistPolicy = free
		limit(&d.SpecialistPolicy)
		if err := f.Store.Put("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		m.reviews, m.slow = 0, 0
		if name == "time" {
			m.slow = 1100 * time.Millisecond
		}
		result, err := f.RunCase(d.ID, map[string]any{"size": 55.0})
		if err != nil {
			t.Fatal(err)
		}
		reports, reviews := 1, 0
		if name == "no cap" {
			reports, reviews = 2, 1
		}
		if len(result.Reports) != reports || m.reviews != reviews || result.Answer == nil {
			t.Fatalf("%s: %d reports, %d reviews, answer %v", name, len(result.Reports), m.reviews, result.Answer)
		}
	}
}

func TestCoordinatorAddsAnAgentDuringARun(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 50, addAgent: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.RunCase(build.DomainID, map[string]any{"size": 55.0})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Reports) != 2 || m.findings["second-look"] == 0 {
		t.Fatalf("reports %v findings %v", result.Reports, m.findings)
	}
	d, _ := findDomain(f, build.DomainID)
	d.SpecialistPolicy.MaxSpecialists = 1
	if err := f.Store.Put("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	if result, err = f.RunCase(build.DomainID, map[string]any{"size": 56.0}); err != nil || len(result.Reports) != 1 {
		t.Fatalf("the agent cap did not hold: %v err %v", result.Reports, err)
	}
}

func TestImproveChangesTheTeamOnlyWhenItGetsBetter(t *testing.T) {
	better := strings.Replace(goodDesign, `"id":"size-check","role":"size-check"`, `"id":"scale","role":"scale"`, 1)
	m := &swarmModel{designs: []string{goodDesign, goodDesign, goodDesign, better}, soloLimit: 95, teamLimit: 80}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	same, err := f.ImproveSwarm(context.Background(), build.DomainID, "local")
	if err != nil {
		t.Fatal(err)
	}
	d, _ := findDomain(f, build.DomainID)
	if !strings.Contains(same.Reason, "unchanged") || d.Specialists[0].ID != "size-check" {
		t.Fatalf("changed without getting better: %s", same.Reason)
	}
	if same.HeldOutCases != build.HeldOutCases {
		t.Fatal("held-back cases moved")
	}
}

func TestImproveLearnsFromSettledCases(t *testing.T) {
	improveLearnsFromSettledCases(t, t.TempDir()+"/swarm.db")
}

func TestPostgresKeepsBuildsAndDesigns(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	improveLearnsFromSettledCases(t, dsn)
}

func improveLearnsFromSettledCases(t *testing.T, database string) {
	t.Helper()
	early := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 80 up.", 1)
	fixed := strings.Replace(goodDesign, "Parcels of 50 or more are big.", "Parcels are big from 50 up.", 1)
	m := &swarmModel{designs: []string{early, early, early, fixed}}
	f := stewardFactoryAt(t, m, database)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	result, err := f.RunCase(build.DomainID, map[string]any{"size": 60.5})
	if err != nil || result.Answer != "small" {
		t.Fatalf("result %+v err %v", result, err)
	}
	if _, err := f.RecordFeedback("owner-1", "This parcel is big", nil, result.CaseID, result.ProposalID, "big"); err != nil {
		t.Fatal(err)
	}
	// A second factory reads the build and the design from the database alone.
	f = stewardFactoryAt(t, m, database)
	if saved, err := f.GetSwarmBuild(build.ID); err != nil || saved.Status != model.SwarmBuildReady || saved.DomainID != build.DomainID || saved.Single == nil {
		t.Fatalf("saved build %+v err %v", saved, err)
	}
	improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "owner-1")
	if err != nil {
		t.Fatal(err)
	}
	if improved.Previous == nil || improved.Single.Correct <= improved.Previous.Correct || improved.PracticeCases+improved.HeldOutCases != 51 {
		t.Fatalf("improved %+v", improved)
	}
	if result, err = f.RunCase(build.DomainID, map[string]any{"size": 61.0}); err != nil || result.Answer != "big" {
		t.Fatalf("result %+v err %v", result, err)
	}
	again, err := f.ImproveSwarm(context.Background(), build.DomainID, "owner-1")
	if err != nil || again.PracticeCases+again.HeldOutCases != 51 {
		t.Fatalf("the settled case was counted twice: %+v err %v", again, err)
	}
}

func TestImproveNeverHidesACaseTheStewardWasShown(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)[18:33]})
	if err != nil || build.PracticeCases >= 12 {
		t.Fatalf("build %+v err %v", build, err)
	}
	for i := range 12 {
		result, err := f.RunCase(build.DomainID, map[string]any{"size": 60.5 + float64(i)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.RecordFeedback("owner-1", "This parcel is big", nil, result.CaseID, result.ProposalID, "big"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.ImproveSwarm(context.Background(), build.DomainID, "owner-1"); err != nil {
		t.Fatal(err)
	}
	design, err := f.Store.Get("swarm_design", build.DomainID)
	if err != nil {
		t.Fatal(err)
	}
	unseen, _ := design["unseen"].([]any)
	if len(unseen) == 0 {
		t.Fatalf("no new case was hidden: %v", design["unseen"])
	}
	for _, at := range unseen {
		if at.(float64) < float64(build.PracticeCases) {
			t.Fatalf("the steward was shown case %v before it was hidden: %v", at, unseen)
		}
	}
}

func TestImproveTellsTheStewardAboutAgentsAddedDuringRuns(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 90, teamLimit: 70, addAgent: true}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunCase(build.DomainID, map[string]any{"size": 55.0}); err != nil {
		t.Fatal(err)
	}
	m.briefs = nil
	if _, err := f.ImproveSwarm(context.Background(), build.DomainID, "local"); err != nil {
		t.Fatal(err)
	}
	if len(m.briefs) == 0 || !strings.Contains(m.briefs[0], "agents_added_during_runs") || !strings.Contains(m.briefs[0], "second-look") {
		t.Fatal("the steward was not told which agent the team kept adding")
	}
}

func TestASettledCaseKeepsItsSideWhenNothingChanges(t *testing.T) {
	m := &swarmModel{designs: []string{goodDesign}, soloLimit: 80, teamLimit: 80}
	f := stewardFactory(t, m)
	build, err := f.BuildSwarm(context.Background(), engine.BuildSwarmInput{Goal: "Sort parcels", Cases: parcels(t)})
	if err != nil {
		t.Fatal(err)
	}
	sides := map[string]string{}
	for round := 0; round < 3; round++ {
		result, err := f.RunCase(build.DomainID, map[string]any{"size": 60.5 + float64(round)})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.RecordFeedback("owner-1", "This parcel is big", nil, result.CaseID, result.ProposalID, "big"); err != nil {
			t.Fatal(err)
		}
		improved, err := f.ImproveSwarm(context.Background(), build.DomainID, "owner-1")
		if err != nil || !strings.Contains(improved.Reason, "unchanged") {
			t.Fatalf("improved %+v err %v", improved, err)
		}
		design, err := f.Store.Get("swarm_design", build.DomainID)
		if err != nil {
			t.Fatal(err)
		}
		now := map[string]string{}
		for _, side := range []string{"practice", "held_out"} {
			for _, item := range design[side].([]any) {
				now[fmt.Sprint(item.(map[string]any)["id"])] = side
			}
		}
		if now[result.CaseID] == "" {
			t.Fatalf("round %d: the settled case was forgotten", round)
		}
		for id, side := range sides {
			if now[id] != side {
				t.Fatalf("round %d: case %s moved from %s to %q", round, id, side, now[id])
			}
		}
		sides = now
	}
}

func TestLoadPastCases(t *testing.T) {
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cases, err := engine.LoadPastCases(write("a.csv", "\ufeffcode,price,note,decision\n00123,4.5,,pay\n7,10,\"a, b\",hold\n"), "")
	if err != nil {
		t.Fatal(err)
	}
	if cases[0].Expected != "pay" || cases[0].Input["code"] != "00123" || cases[0].Input["price"] != 4.5 || cases[0].Evidence[1].Status != model.EvidenceAbsent {
		t.Fatalf("case %+v", cases[0])
	}
	if _, err := engine.LoadPastCases(write("b.csv", "code,verdict\n1,pay\n"), ""); err == nil || !strings.Contains(err.Error(), "code, verdict") {
		t.Fatalf("the error does not list the columns: %v", err)
	}
	if cases, err = engine.LoadPastCases(write("b.csv", "code,verdict\n1,pay\n"), "verdict"); err != nil || cases[0].Expected != "pay" {
		t.Fatalf("cases %v err %v", cases, err)
	}
	cases, err = engine.LoadPastCases(write("c.jsonl", `{"id":"x","expected":"pay","evidence":[{"name":"a","status":"present","value":1}]}`+"\n"), "")
	if err != nil || cases[0].ID != "x" || len(cases[0].Evidence) != 1 {
		t.Fatalf("cases %v err %v", cases, err)
	}
}

func findDomain(f *engine.Factory, id string) (model.Domain, error) {
	rows, err := f.ListDomains()
	for _, d := range rows {
		if d.ID == id {
			return d, nil
		}
	}
	return model.Domain{}, fmt.Errorf("no domain %s: %v", id, err)
}
