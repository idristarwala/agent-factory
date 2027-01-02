package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// debater is one scripted model of a debate.
type debater struct {
	model string
	seen  []providers.Request
	reply func(req providers.Request) (map[string]any, error)
}

func (p *debater) Name() string  { return "debater" }
func (p *debater) Model() string { return p.model }

func (p *debater) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	p.seen = append(p.seen, req)
	if p.reply == nil {
		return providers.Response{Parsed: map[string]any{}}, nil
	}
	got, err := p.reply(req)
	return providers.Response{Parsed: got, Usage: providers.Usage{PromptTokens: 10, CompletionTokens: 10, TotalTokens: 20}}, err
}

func rows(items ...map[string]any) []any {
	out := []any{}
	for _, item := range items {
		out = append(out, item)
	}
	return out
}

// findingIDs reads which findings a prompt is about.
func findingIDs(req providers.Request) []string {
	out := []string{}
	for _, row := range findingsFromAny(dataIn(req)["findings"]) {
		out = append(out, asString(row["id"]))
	}
	return out
}

func ruleAll(ruling string) func(providers.Request) (map[string]any, error) {
	return func(req providers.Request) (map[string]any, error) {
		out := []any{}
		for _, id := range findingIDs(req) {
			out = append(out, map[string]any{"id": id, "ruling": ruling, "reason": "because"})
		}
		return map[string]any{"rulings": out, "direction": map[string]any{"choice": "keep_lead", "reason": "strong"}}, nil
	}
}

func debateInput(tree *HypothesisTree, findings map[string]Pattern) (DebateInput, *debater, *debater, *debater) {
	critic, falsifier, arbiter := &debater{model: "a"}, &debater{model: "b"}, &debater{model: "c", reply: ruleAll("promote")}
	return DebateInput{
		Domain: clinicDetectors(), Request: Request{Question: "what is slow?"}, Tree: tree, Findings: findings, Round: 1,
		Records:   []map[string]any{{"id": "1", "supplier": "s1", "delay": 9.0}, {"id": "2", "supplier": "s2", "delay": 1.0}},
		Reviewers: Reviewers{Critic: critic, Falsifier: falsifier, Arbiter: arbiter},
	}, critic, falsifier, arbiter
}

func twoFindings() (*HypothesisTree, map[string]Pattern, string, string) {
	tree, findings := &HypothesisTree{}, map[string]Pattern{}
	one, two := slow(map[string]any{"supplier": "s1"}), slow(map[string]any{"supplier": "s2"})
	a, _ := tree.Found(one, "west", nil, 1)
	b, _ := tree.Found(two, "west", nil, 1)
	findings[a], findings[b] = one, two
	return tree, findings, a, b
}

func TestOnlyAQueryThatRanCanFalsifyAFinding(t *testing.T) {
	tree, findings, a, b := twoFindings()
	in, critic, falsifier, arbiter := debateInput(tree, findings)
	critic.reply = func(providers.Request) (map[string]any, error) {
		return map[string]any{"challenges": rows(map[string]any{"id": b, "reason": "two rows only"}, map[string]any{"id": "T77", "reason": "no such finding"})}, nil
	}
	falsifier.reply = func(req providers.Request) (map[string]any, error) {
		if req.Purpose == PurposeDebateFalsifier {
			return map[string]any{"checks": rows(
				map[string]any{"id": a, "why": "is it one row", "sql": "SELECT supplier, COUNT(*) AS n FROM records GROUP BY supplier"},
				map[string]any{"id": b, "why": "bad column", "sql": "DELETE FROM records"},
			)}, nil
		}
		return map[string]any{"verdicts": rows(
			map[string]any{"id": a, "verdict": "falsified", "checks": []any{"C1"}, "reason": "one row causes it"},
			map[string]any{"id": b, "verdict": "falsified", "checks": []any{"C2"}, "reason": "I doubt it"},
		)}, nil
	}
	result, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in)
	if err != nil {
		t.Fatal(err)
	}
	gone, _ := tree.Node(a)
	last := gone.Evidence[len(gone.Evidence)-1]
	if gone.State != model.HypothesisNodeFalsified || last.Actor != ActorFalsifier || last.Model != "b" || !strings.Contains(last.Query, "GROUP BY supplier") || !strings.Contains(last.Result, "2 rows") {
		t.Fatalf("the rejection is not recorded with its evidence: %#v", gone)
	}
	kept, _ := tree.Node(b)
	if kept.State != model.HypothesisNodeTested || kept.Ruling != model.RulingPromote {
		t.Fatalf("a check that failed is no proof: %#v", kept)
	}
	if ids := findingIDs(arbiter.seen[0]); len(ids) != 1 || ids[0] != b {
		t.Fatalf("the arbiter rules on what survived: %v", ids)
	}
	raw, _ := json.Marshal(arbiter.seen[0].Snapshot)
	if !strings.Contains(string(raw), "two rows only") || !strings.Contains(string(raw), "I doubt it") {
		t.Fatal("the arbiter did not see the objections")
	}
	if result.Direction != DirectionKeepLead || len(result.Calls) != 4 {
		t.Fatalf("%#v", result)
	}
	for _, p := range []*debater{critic, falsifier, arbiter} {
		for _, req := range p.seen {
			raw, _ := json.Marshal(req.Snapshot)
			if text := req.Instructions + string(raw); strings.Contains(text, "closed_clinic") || strings.Contains(text, "detector") {
				t.Fatal("a debater was told about the built-in detectors")
			}
		}
	}
}

func TestTheArbitersWordDecidesAndAMissingOnePromotesNothing(t *testing.T) {
	for ruling, want := range map[string]string{
		"promote": model.HypothesisNodeTested, "reject": model.HypothesisNodeFalsified, "hold": model.HypothesisNodeTested, "maybe": model.HypothesisNodeTested,
	} {
		tree, findings, a, _ := twoFindings()
		in, _, _, arbiter := debateInput(tree, findings)
		arbiter.reply = ruleAll(ruling)
		if _, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in); err != nil {
			t.Fatal(err)
		}
		node, _ := tree.Node(a)
		if node.State != want || (node.Ruling == model.RulingPromote) != (ruling == "promote") {
			t.Fatalf("%s: %#v", ruling, node)
		}
	}
	// Without the falsifier nothing reaches the arbiter, and the findings wait.
	tree, findings, a, _ := twoFindings()
	in, _, falsifier, arbiter := debateInput(tree, findings)
	falsifier.reply = func(providers.Request) (map[string]any, error) { return nil, errors.New("down") }
	_, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in)
	node, _ := tree.Node(a)
	if err == nil || len(arbiter.seen) != 0 || node.Ruling != "" || node.State != model.HypothesisNodeTested {
		t.Fatalf("%v %#v", err, node)
	}
	// The next debate takes them up again.
	falsifier.reply = nil
	if _, err = (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if node, _ = tree.Node(a); node.Ruling != model.RulingPromote {
		t.Fatalf("%#v", node)
	}
}

func TestDebatePromptsStayWithinTheirLimitOverManyRounds(t *testing.T) {
	const limit = 5000
	tree, findings := &HypothesisTree{}, map[string]Pattern{}
	in, critic, falsifier, arbiter := debateInput(tree, findings)
	in.Request.MaxPromptTokens = limit
	words := strings.Repeat("a long reason with many words ", 60)
	critic.reply = func(req providers.Request) (map[string]any, error) {
		out := []any{}
		for _, id := range findingIDs(req) {
			out = append(out, map[string]any{"id": id, "reason": words})
		}
		return map[string]any{"challenges": out, "ideas": rows(map[string]any{"statement": words + fmt.Sprint(len(critic.seen))})}, nil
	}
	falsifier.reply = func(req providers.Request) (map[string]any, error) {
		out := []any{}
		for _, id := range findingIDs(req) {
			row := map[string]any{"id": id, "why": words, "starlark": `result = [{"text": "x" * 200, "i": i} for i in range(200)]`, "verdict": "survives", "reason": words}
			out = append(out, row, row)
		}
		return map[string]any{"checks": out, "verdicts": out}, nil
	}
	arbiter.reply = ruleAll("hold")
	for round := 1; round <= 12; round++ {
		in.Round = round
		for i := 0; i < 10; i++ {
			hit := slow(map[string]any{"supplier": fmt.Sprintf("s%d-%d", round, i)})
			hit.Statement, hit.Query, hit.QueryKind = words, strings.Repeat("SELECT 1 ", 300), "sql"
			id, _ := tree.Found(hit, "west", nil, round)
			findings[id] = hit
		}
		if _, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []*debater{critic, falsifier, arbiter} {
		if len(p.seen) < 12 {
			t.Fatalf("%s was asked %d times", p.model, len(p.seen))
		}
		for i, req := range p.seen {
			if got := EstimatePromptTokens(req); got > limit {
				t.Fatalf("call %d of %s sends %d tokens, the limit is %d", i, p.model, got, limit)
			}
		}
	}
}

func TestDebateCallsGoThroughTheBudget(t *testing.T) {
	tree, findings, a, _ := twoFindings()
	in, critic, falsifier, arbiter := debateInput(tree, findings)
	in.Request.Budget = NewBudget(0, 9000, nil)
	_, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in)
	node, _ := tree.Node(a)
	if !errors.Is(err, ErrBudgetExhausted) || len(critic.seen)+len(falsifier.seen)+len(arbiter.seen) != 0 && in.Request.Budget.SpentTokens() > 9000 || node.Ruling != "" {
		t.Fatalf("%v %#v", err, node)
	}
	in.Request.Budget = NewBudget(0, 100000, nil)
	if _, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	if got, calls := in.Request.Budget.SpentTokens(), len(critic.seen)+len(falsifier.seen)+len(arbiter.seen); got == 0 || calls < 3 {
		t.Fatalf("%d calls recorded %d tokens", calls, got)
	}
}

func TestTheSearchCannotSpendWhatTheDebateNeeds(t *testing.T) {
	budget := NewBudget(0, 1000, nil)
	budget.HoldBack(0.3)
	if _, err := budget.Reserve("m", 0, 701); err == nil {
		t.Fatal("the search reached the share held back")
	}
	if stopped, _ := budget.Stopped(); !stopped || budget.MaxTokens() != 700 {
		t.Fatal("the search should stop")
	}
	if reason := budget.ReleaseHoldBack(); reason != "max_tokens" {
		t.Fatalf("reason %q", reason)
	}
	hold, err := budget.Reserve("m", 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	budget.Settle(hold, 0, 1000)
	budget.HoldBack(0.3)
	if _, err := budget.Reserve("m", 0, 1); err == nil {
		t.Fatal("over the cap")
	}
	if reason := budget.ReleaseHoldBack(); reason != "" {
		t.Fatal("a cap that is used up stays used up")
	}
}

func TestAFindingOnHoldGetsOneSecondLook(t *testing.T) {
	tree, findings, a, _ := twoFindings()
	in, _, falsifier, arbiter := debateInput(tree, findings)
	loop := &Loop{Host: &fakeHost{}}
	debate := func(round int) {
		t.Helper()
		in.Round = round
		if _, err := loop.Debate(context.Background(), in); err != nil {
			t.Fatal(err)
		}
	}
	arbiter.reply = ruleAll("hold")
	debate(1)
	debate(1)
	if len(arbiter.seen) != 1 {
		t.Fatalf("the same round asked %d times", len(arbiter.seen))
	}
	debate(2)
	if got := falsifier.seen[len(falsifier.seen)-1]; len(arbiter.seen) != 2 || !strings.Contains(fmt.Sprint(dataIn(got)["findings"]), "because") {
		t.Fatal("the falsifier did not see why the finding is on hold")
	}
	debate(3)
	if node, _ := tree.Node(a); len(arbiter.seen) != 2 || node.Ruling != model.RulingHold {
		t.Fatalf("arbiter calls %d, ruling %s", len(arbiter.seen), node.Ruling)
	}
}

func TestDebatersAreToldWhatTheEngineMeasured(t *testing.T) {
	past := measuredByEngine(Pattern{LevelShift: true, Basis: &Basis{Past: true}, Support: 84, Effect: 2.1, BeforeLevel: 3, AfterLevel: 5.1})
	if past["points_in_time"] != 84 || past["before"] != 3.0 || past["after"] != 5.1 {
		t.Fatalf("%v", past)
	}
	if plain := measuredByEngine(Pattern{Support: 12}); plain["rows_in_slice"] != 12 || plain["before"] != nil {
		t.Fatalf("%v", plain)
	}
}

func TestADebateIsInTheTraceWithoutItsReasons(t *testing.T) {
	recorder := obstest.Record(t)
	tree, findings, _, _ := twoFindings()
	in, _, _, arbiter := debateInput(tree, findings)
	arbiter.reply = ruleAll("hold")
	if _, err := (&Loop{Host: &fakeHost{}}).Debate(context.Background(), in); err != nil {
		t.Fatal(err)
	}
	debates := recorder.Named("discovery.debate")
	if len(debates) != 1 || obstest.Attr(debates[0], "agent_factory.debate.rulings") != int64(2) || len(debates[0].Events) != 2 {
		t.Fatalf("debate spans %v", debates)
	}
	if text := fmt.Sprint(debates[0].Events, debates[0].Attributes); strings.Contains(text, "because") || !strings.Contains(text, "hold") {
		t.Fatalf("events %s", text)
	}
	for _, role := range []string{ActorCritic, ActorFalsifier, ActorArbiter} {
		calls := recorder.Named("invoke_agent " + role)
		if len(calls) != 1 || calls[0].Parent.SpanID() != debates[0].SpanContext.SpanID() {
			t.Fatalf("%s spans %v", role, calls)
		}
	}
}
