package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// swarmModel is one scripted model of a swarm.
type swarmModel struct {
	id    string
	mu    sync.Mutex
	seen  []providers.Request
	reply func(req providers.Request) map[string]any
}

func (p *swarmModel) Name() string  { return "swarm-model" }
func (p *swarmModel) Model() string { return p.id }

func (p *swarmModel) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	if err := ctx.Err(); err != nil {
		return providers.Response{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.seen = append(p.seen, req)
	parsed := map[string]any{}
	if p.reply != nil {
		parsed = p.reply(req)
	}
	return providers.Response{Parsed: parsed, Usage: providers.Usage{PromptTokens: 100, CompletionTokens: 50, TotalTokens: 150}}, nil
}

// promptText is everything one request sent.
func promptText(req providers.Request) string {
	raw, _ := json.Marshal(req.Snapshot)
	return req.Instructions + string(raw)
}

// reviewed reads the findings a debate prompt is about: their ids and slices.
func reviewed(req providers.Request) map[string]string {
	var body map[string]any
	raw, _ := json.Marshal(req.Snapshot)
	_ = json.Unmarshal(raw, &body)
	out := map[string]string{}
	block, _ := body["untrusted_data"].([]any)
	if len(block) != 3 {
		return out
	}
	list, _ := block[1].(map[string]any)["findings"].([]any)
	for _, item := range list {
		row := item.(map[string]any)
		out[fmt.Sprint(row["id"])] = fmt.Sprint(row["slice"])
	}
	return out
}

// ruleOn gives each finding the ruling the function picks for its slice.
func ruleOn(pick func(slice string) string) func(providers.Request) map[string]any {
	return func(req providers.Request) map[string]any {
		rulings := []any{}
		for id, slice := range reviewed(req) {
			rulings = append(rulings, map[string]any{"id": id, "ruling": pick(slice), "reason": "ruling on " + slice})
		}
		return map[string]any{"rulings": rulings, "direction": map[string]any{"choice": "widen_search", "reason": "look wider"}}
	}
}

func promoteAll(string) string { return "promote" }

type debateSwarm struct {
	path                               string
	f                                  *Factory
	d                                  model.Domain
	explorer, critic, falsifier, judge *swarmModel
	req                                InvestigationRequest
}

// lateSupplier finds the late supplier of the region it was given.
func lateSupplier(req providers.Request) map[string]any {
	if req.Purpose != "discovery_specialist" {
		return map[string]any{"answer": "complete"}
	}
	region := strings.TrimPrefix(fmt.Sprint(req.Snapshot["partition"]), "region=")
	return map[string]any{"findings": []any{map[string]any{
		"mechanism": "late_supplier", "slice": map[string]any{"region": region, "supplier": "s2"}, "measure": "delay_days", "statement": "supplier s2 is late in " + region,
	}}}
}

func newDebateSwarm(t *testing.T) *debateSwarm {
	t.Helper()
	s := &debateSwarm{
		explorer: &swarmModel{id: "explorer-model", reply: lateSupplier}, critic: &swarmModel{id: "critic-model"},
		falsifier: &swarmModel{id: "falsifier-model"}, judge: &swarmModel{id: "arbiter-model", reply: ruleOn(promoteAll)},
	}
	s.path = filepath.Join(t.TempDir(), "debate.db")
	f, err := Open(s.path, s.explorer, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = s.roles()
	s.f, s.d = f, swarmSealDomain(t, f)
	make := func(prefix, note string) []map[string]any {
		out := []map[string]any{}
		for _, region := range []string{"west", "east"} {
			for _, supplier := range []string{"s1", "s2", "s3", "s4", "s5"} {
				for i := 0; i < 12; i++ {
					delay := 2 + float64(i%3)*0.5
					if supplier == "s2" {
						delay += 9
					}
					out = append(out, map[string]any{"id": fmt.Sprint(prefix, len(out)), "region": region, "supplier": supplier, "delay_days": delay, "note": note})
				}
			}
		}
		return out
	}
	zero := 0.0
	s.req = InvestigationRequest{
		DomainID: s.d.ID, Question: "why are orders late?", Records: make("d", "early"), HoldoutRecords: make("h", "SEALED-ROW"),
		Measures: []string{"delay_days"}, GroupBy: []string{"region", "supplier"}, PartitionBy: []string{"region"},
		Swarm: true, Wait: true, MaxRounds: 2, Temperature: &zero,
	}
	return s
}

func (s *debateSwarm) roles() providers.RoleSet {
	return providers.RoleSet{Default: s.explorer, Worker: s.explorer, Steward: s.critic, Judge: s.falsifier, Arbiter: s.judge}
}

func (s *debateSwarm) run(t *testing.T) model.InvestigationRun {
	t.Helper()
	run, err := s.f.StartInvestigation(s.req)
	if err != nil {
		t.Fatal(err)
	}
	run, err = s.f.GetInvestigation(run.ID)
	if err != nil {
		t.Fatal(err)
	}
	return run
}

func nodesIn(run model.InvestigationRun, state string) []model.HypothesisNode {
	out := []model.HypothesisNode{}
	for _, node := range run.HypothesisTree {
		if node.State == state {
			out = append(out, node)
		}
	}
	return out
}

func TestSwarmAgentsReadWhatTheOthersFound(t *testing.T) {
	s := newDebateSwarm(t)
	run := s.run(t)
	first, later := 0, 0
	for _, req := range s.explorer.seen {
		if req.Purpose != "discovery_specialist" {
			continue
		}
		text := promptText(req)
		switch {
		case !strings.Contains(text, `"team"`):
			first++
		case strings.Contains(text, `"board"`) && strings.Contains(text, "specialist finding") && strings.Contains(text, "supplier s2 is late in"):
			later++
		default:
			t.Fatalf("a later round got no findings: %s", text)
		}
	}
	// The first round stays independent. Every prompt after it carries the board.
	if first == 0 || later == 0 {
		t.Fatalf("%d prompts without the team and %d with it, run %#v", first, later, run.StopReason)
	}
}

func TestSwarmVerdictsComeFromTheModels(t *testing.T) {
	s := newDebateSwarm(t)
	s.critic.reply = func(req providers.Request) map[string]any {
		out := []any{}
		for id := range reviewed(req) {
			out = append(out, map[string]any{"id": id, "reason": "CRITIC-SAYS the depot could be the cause"})
		}
		return map[string]any{"challenges": out}
	}
	s.judge.reply = ruleOn(func(slice string) string {
		if strings.Contains(slice, "east") {
			return "reject"
		}
		return "promote"
	})
	run := s.run(t)
	if len(s.critic.seen) == 0 || len(s.falsifier.seen) == 0 || len(s.judge.seen) == 0 {
		t.Fatalf("calls: critic %d falsifier %d arbiter %d", len(s.critic.seen), len(s.falsifier.seen), len(s.judge.seen))
	}
	if !strings.Contains(promptText(s.judge.seen[0]), "CRITIC-SAYS") {
		t.Fatal("the arbiter did not see the critic's objection")
	}
	if len(run.ConfirmedPatterns) != 1 || !strings.Contains(fmt.Sprint(run.ConfirmedPatterns[0]["slice"]), "west") || run.ConfirmedPatterns[0]["debated"] != true {
		t.Fatalf("only the promoted finding goes on: %#v", run.ConfirmedPatterns)
	}
	confirmed, rejected := nodesIn(run, model.HypothesisNodeConfirmed), nodesIn(run, model.HypothesisNodeFalsified)
	if len(confirmed) != 1 || len(rejected) != 1 {
		t.Fatalf("%#v", run.HypothesisTree)
	}
	last := rejected[0].Lineage[len(rejected[0].Lineage)-1]
	if last.Actor != "arbiter" || last.Model != "arbiter-model" || !strings.Contains(last.Reason, "ruling on") {
		t.Fatalf("%#v", last)
	}
	rounds, err := s.f.ListInvestigationRounds(run.ID)
	if err != nil || len(rounds) == 0 || rounds[0].ArbiterVerdict != "widen_search" || len(rounds[0].FollowUps) != 0 {
		t.Fatalf("the round does not carry the arbiter's direction: %#v %v", rounds, err)
	}
	if len(run.Transcript) < 3 || run.CostUSD <= 0 || run.TokensUsed < 150*(len(s.critic.seen)+len(s.falsifier.seen)+len(s.judge.seen)) {
		t.Fatalf("transcript %d, cost %f, tokens %d", len(run.Transcript), run.CostUSD, run.TokensUsed)
	}
	for _, p := range []*swarmModel{s.critic, s.falsifier, s.judge} {
		for _, req := range p.seen {
			if text := promptText(req); strings.Contains(text, "SEALED-ROW") || strings.Contains(text, "detector") {
				t.Fatalf("%s saw the later rows or the detectors", p.id)
			}
		}
	}
}

func TestSwarmFalsifierRejectionIsRecorded(t *testing.T) {
	s := newDebateSwarm(t)
	s.falsifier.reply = func(req providers.Request) map[string]any {
		checks, verdicts := []any{}, []any{}
		for id, slice := range reviewed(req) {
			if strings.Contains(slice, "east") {
				checks = append(checks, map[string]any{"id": id, "why": "compare the means", "sql": "SELECT supplier, AVG(delay_days) AS days FROM records WHERE region = 'east' GROUP BY supplier"})
				verdicts = append(verdicts, map[string]any{"id": id, "verdict": "falsified", "checks": []any{"C1"}, "reason": "FALSIFIED by the means"})
			}
		}
		if strings.HasSuffix(req.Purpose, "verdict") {
			return map[string]any{"verdicts": verdicts}
		}
		return map[string]any{"checks": checks}
	}
	run := s.run(t)
	gone := nodesIn(run, model.HypothesisNodeFalsified)
	if len(gone) != 1 || gone[0].Proposer != "explorer" {
		t.Fatalf("%#v", run.HypothesisTree)
	}
	proof := gone[0].Evidence[len(gone[0].Evidence)-1]
	if proof.Actor != "falsifier" || proof.Model != "falsifier-model" || !strings.Contains(proof.Query, "AVG(delay_days)") || !strings.Contains(proof.Result, "5 rows") {
		t.Fatalf("%#v", proof)
	}
	for _, pattern := range run.ConfirmedPatterns {
		if strings.Contains(fmt.Sprint(pattern["slice"]), "east") {
			t.Fatal("a falsified finding was confirmed")
		}
	}
	board, _ := s.f.ListInvestigationFindings(run.ID)
	posted := false
	for _, row := range board {
		posted = posted || row.AuthorRole == "falsifier" && row.Kind == model.FindingKindChallenge && strings.Contains(row.Body, "FALSIFIED")
	}
	ledger, _ := s.f.ListHypotheses(s.d.ID, run.ID)
	rejected := 0
	for _, row := range ledger {
		if row.Status == model.HypothesisRejected && len(row.EvidenceRefs) == 1 && row.EvidenceRefs[0] != "" {
			rejected++
		}
	}
	if !posted || rejected != 1 {
		t.Fatalf("on the board %v, in the ledger %d", posted, rejected)
	}
}

func TestSwarmDoesNotInvestigateAnIdeaTwice(t *testing.T) {
	s := newDebateSwarm(t)
	// Both agents name the same supplier, in both rounds.
	s.explorer.reply = func(req providers.Request) map[string]any {
		if req.Purpose != "discovery_specialist" {
			return map[string]any{"answer": "complete"}
		}
		return map[string]any{"findings": []any{map[string]any{"mechanism": "late_supplier", "slice": map[string]any{"supplier": "s2"}, "measure": "delay_days"}}}
	}
	run := s.run(t)
	if len(run.HypothesisTree) != 1 {
		t.Fatalf("one idea, %d nodes", len(run.HypothesisTree))
	}
	seen := map[string]bool{}
	for _, repeat := range run.HypothesisTree[0].Repeats {
		seen[fmt.Sprint(repeat.Round, repeat.Partition)] = true
	}
	if len(seen) != 3 {
		t.Fatalf("the other agent and the second round repeat it: %#v", run.HypothesisTree[0].Repeats)
	}
	traces, err := s.f.Store.ListDiscoveryTraces(run.ID)
	if err != nil || len(traces) != 1 {
		t.Fatalf("the engine tested it %d times: %v", len(traces), err)
	}
	asked := 0
	for _, req := range s.judge.seen {
		asked += len(reviewed(req))
	}
	if asked != 1 || len(run.ConfirmedPatterns) != 1 {
		t.Fatalf("ruled on %d times, confirmed %d", asked, len(run.ConfirmedPatterns))
	}
}

func TestSwarmJoinsFindingsFromTwoPartitions(t *testing.T) {
	s := newDebateSwarm(t)
	s.critic.reply = func(req providers.Request) map[string]any {
		ids := []any{}
		for id := range reviewed(req) {
			ids = append(ids, id)
		}
		return map[string]any{"joins": []any{map[string]any{"ids": ids, "statement": "supplier s2 is late everywhere"}}}
	}
	run := s.run(t)
	var joined *model.HypothesisNode
	for i := range run.HypothesisTree {
		if run.HypothesisTree[i].Joined {
			joined = &run.HypothesisTree[i]
		}
	}
	if joined == nil || len(joined.ChildIDs) != 2 || len(joined.Partitions) != 2 || fmt.Sprint(joined.Slice) != "map[supplier:s2]" {
		t.Fatalf("%#v", run.HypothesisTree)
	}
	if joined.State != model.HypothesisNodeConfirmed {
		t.Fatalf("the joined idea is %s: %#v", joined.State, joined)
	}
	whole := false
	for _, pattern := range run.ConfirmedPatterns {
		whole = whole || pattern["hypothesis_id"] == joined.ID
	}
	if !whole {
		t.Fatalf("the engine did not test what the findings share: %#v %#v", joined.Evidence, run.ConfirmedPatterns)
	}
}

func TestSwarmPromotesNothingWithoutTheArbiter(t *testing.T) {
	s := newDebateSwarm(t)
	s.judge.reply = func(providers.Request) map[string]any { return map[string]any{"rulings": []any{}} }
	if run := s.run(t); len(run.ConfirmedPatterns) != 0 || len(nodesIn(run, model.HypothesisNodeTested)) != 2 {
		t.Fatalf("%#v", run.ConfirmedPatterns)
	}

	// With one model for two jobs there is no debate. The run says so.
	s = newDebateSwarm(t)
	s.f.Roles.Arbiter = s.falsifier
	run := s.run(t)
	if len(s.falsifier.seen) != 0 || len(run.ConfirmedPatterns) == 0 || run.ConfirmedPatterns[0]["debated"] != false || !strings.Contains(run.Warning, "the arbiter and the judge use the same model") {
		t.Fatalf("calls %d warning %q patterns %#v", len(s.falsifier.seen), run.Warning, run.ConfirmedPatterns)
	}
	rounds, _ := s.f.ListInvestigationRounds(run.ID)
	for _, round := range rounds {
		if round.ArbiterVerdict != "" {
			t.Fatalf("a verdict without an arbiter: %#v", round)
		}
	}
}

func TestSwarmDebateSurvivesARestart(t *testing.T) {
	s := newDebateSwarm(t)
	run := s.run(t)
	calls := len(s.judge.seen)
	all := append(append([]map[string]any{}, s.req.Records...), s.req.HoldoutRecords...)
	resumed := resumeAfterLastRound(t, s.f, run, s.req, all, s.req.Records, s.req.HoldoutRecords)
	if !sameConfirmed(resumed.ConfirmedPatterns, run.ConfirmedPatterns) || len(resumed.ConfirmedPatterns) != 2 {
		t.Fatalf("before %#v\nafter %#v", run.ConfirmedPatterns, resumed.ConfirmedPatterns)
	}
	if len(s.judge.seen) != calls {
		t.Fatal("the arbiter was asked again about findings it had ruled on")
	}
}

func TestSwarmSearchLeavesRoomForTheDebate(t *testing.T) {
	s := newDebateSwarm(t)
	// The explorers use more than the run has.
	s.req.MaxTokens, s.req.MaxRounds = 200000, 5
	n := 0
	s.explorer.reply = func(req providers.Request) map[string]any {
		n++
		out := lateSupplier(req)
		out["explore"] = []any{map[string]any{"sql": fmt.Sprintf("SELECT COUNT(*) AS n%d FROM records", n)}}
		return out
	}
	big := &greedyModel{swarmModel: s.explorer}
	s.f.Provider, s.f.Roles.Worker = big, big
	run := s.run(t)
	if run.StopReason != "max_tokens" || run.Status != model.InvestigationBudget || run.TokensUsed > 200000 {
		t.Fatalf("stop %s status %s tokens %d", run.StopReason, run.Status, run.TokensUsed)
	}
	if len(s.judge.seen) == 0 || len(run.ConfirmedPatterns) == 0 {
		t.Fatalf("the findings got no ruling: arbiter calls %d", len(s.judge.seen))
	}
}

// greedyModel bills 20,000 tokens for each answer.
type greedyModel struct{ *swarmModel }

func (p *greedyModel) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	resp, err := p.swarmModel.Complete(ctx, req)
	resp.Usage = providers.Usage{PromptTokens: 15000, CompletionTokens: 5000, TotalTokens: 20000}
	return resp, err
}

func TestSwarmSearchLeavesTimeForTheDebate(t *testing.T) {
	s := newDebateSwarm(t)
	s.req.MaxWallMS, s.req.MaxRounds = 10000, 5
	slow := &hangingModel{swarmModel: s.explorer}
	s.f.Provider, s.f.Roles.Worker = slow, slow
	run := s.run(t)
	if run.StopReason != "max_wall_time" || run.Status != model.InvestigationBudget {
		t.Fatalf("stop %s status %s", run.StopReason, run.Status)
	}
	if len(s.judge.seen) == 0 || len(run.ConfirmedPatterns) != 1 {
		t.Fatalf("the finding made in time got no ruling: arbiter calls %d, confirmed %d", len(s.judge.seen), len(run.ConfirmedPatterns))
	}
}

// hangingModel answers for the first region it sees and never for another.
type hangingModel struct {
	*swarmModel
	region any
}

func (p *hangingModel) Complete(ctx context.Context, req providers.Request) (providers.Response, error) {
	if p.region == nil {
		p.region = req.Snapshot["partition"]
	}
	if req.Snapshot["partition"] != p.region {
		<-ctx.Done()
		return providers.Response{}, ctx.Err()
	}
	return p.swarmModel.Complete(ctx, req)
}

func TestSwarmKeepsTheRulingsWhenItStopsRightAfterTheDebate(t *testing.T) {
	s := newDebateSwarm(t)
	s.req.MaxRounds = 1
	saves := 0
	s.f.SaveHook = func(kind, _ string) error {
		if kind == "investigation_run" && len(s.judge.seen) > 0 {
			if saves++; saves > 1 {
				return errors.New("the process stopped")
			}
		}
		return nil
	}
	_, _ = s.f.StartInvestigation(s.req)
	s.f.SaveHook = nil
	runs, err := s.f.ListInvestigations(s.d.ID)
	if err != nil || len(runs) != 1 {
		t.Fatalf("runs %d %v", len(runs), err)
	}
	run := runs[0]
	if run.FinishedAt != "" || len(run.HypothesisTree) != 2 || run.HypothesisTree[0].Ruling != model.RulingPromote || run.TokensUsed == 0 {
		t.Fatalf("finished %q tokens %d tree %#v", run.FinishedAt, run.TokensUsed, run.HypothesisTree)
	}
}

// waitingArbiter reaches its call and then answers only when the run stops.
type waitingArbiter struct {
	*swarmModel
	entered chan struct{}
}

func (p *waitingArbiter) Complete(ctx context.Context, _ providers.Request) (providers.Response, error) {
	p.entered <- struct{}{}
	<-ctx.Done()
	return providers.Response{}, ctx.Err()
}

func (s *debateSwarm) stopInTheDebate(t *testing.T) model.InvestigationRun {
	t.Helper()
	s.req.Wait, s.req.MaxRounds = false, 1
	arbiter := &waitingArbiter{swarmModel: s.judge, entered: make(chan struct{}, 10)}
	s.f.Roles.Arbiter = arbiter
	run := startRun(t, s.f, s.req)
	select {
	case <-arbiter.entered:
	case <-time.After(20 * time.Second):
		t.Fatal("no debate started")
	}
	return run
}

func TestCancellingDuringTheDebateSticks(t *testing.T) {
	s := newDebateSwarm(t)
	run := s.stopInTheDebate(t)
	if _, err := s.f.CancelInvestigation(run.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the cancelled run kept its worker", func() bool {
		raw, _ := s.f.Store.Get("work", investigationWorkID(run.ID))
		return raw["status"] == "done"
	})
	if got, _ := s.f.getInvestigation(run.ID); got.Status != model.InvestigationCancelled {
		t.Fatalf("cancelled run is %s", got.Status)
	}
}

func TestAShutdownDuringTheDebateContinuesIt(t *testing.T) {
	s := newDebateSwarm(t)
	run := s.stopInTheDebate(t)
	if err := s.f.Close(); err != nil {
		t.Fatal(err)
	}
	searched, criticized := len(s.explorer.seen), len(s.critic.seen)
	f, err := Open(s.path, s.explorer, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = s.roles()
	parked, err := f.getInvestigation(run.ID)
	if err != nil || parked.Status != model.InvestigationQueued || len(parked.HypothesisTree) != 2 {
		t.Fatalf("after shutdown: %s, %d ideas, %v", parked.Status, len(parked.HypothesisTree), err)
	}
	f.ResumeInvestigations()
	eventually(t, "the investigation did not continue", func() bool {
		got, _ := f.getInvestigation(run.ID)
		return investigationEnded(got)
	})
	got, _ := f.getInvestigation(run.ID)
	if got.Status != model.InvestigationCompleted || len(got.ConfirmedPatterns) != 2 || len(s.critic.seen) == criticized {
		t.Fatalf("resumed run ended as %s with %d patterns: %s", got.Status, len(got.ConfirmedPatterns), got.Error)
	}
	if len(s.explorer.seen) != searched {
		t.Fatal("the partitions were searched again")
	}
}
