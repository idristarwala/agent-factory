package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/discovery"
	"github.com/idristarwala/agent-factory/internal/investigate"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// swarmTeam is what the agents of one discovery swarm share: the tree of ideas and
// the three models that question the findings.
type swarmTeam struct {
	f         *Factory
	d         model.Domain
	req       InvestigationRequest
	records   []map[string]any
	snapHash  string
	tree      *discovery.HypothesisTree
	reviewers discovery.Reviewers
	// reviewing is false when there are not four different models. Findings then go
	// to the statistical checks without a debate, and say so.
	reviewing bool
	findings  map[string]detectedPattern
	direction string
}

func (f *Factory) newSwarmTeam(d model.Domain, run *model.InvestigationRun, req InvestigationRequest, records []map[string]any, snapHash string) *swarmTeam {
	t := &swarmTeam{
		f: f, d: d, req: req, records: records, snapHash: snapHash, findings: map[string]detectedPattern{},
		tree: &discovery.HypothesisTree{Nodes: append([]model.HypothesisNode{}, run.HypothesisTree...)},
	}
	worker := factoryDiscoveryHost{f: f}.WorkerProvider()
	arbiter, problem := f.gov().ArbiterFor(d)
	reviewers, clash := discovery.PickReviewers(worker, f.ProviderFor(providers.RoleSteward), f.ProviderFor(providers.RoleJudge), arbiter)
	problem = first(problem, clash)
	t.reviewers, t.reviewing = reviewers, problem == ""
	if !t.reviewing && worker != nil && worker.Name() != "offline" {
		note := "findings were not debated: " + problem
		if !strings.Contains(run.Warning, note) {
			run.Warning = strings.TrimSpace(run.Warning + " " + note)
		}
	}
	// After a restart the findings come back from the board.
	rows, _ := f.ListInvestigationFindings(run.ID)
	for _, row := range rows {
		hit, ok := patternFromRecord(row.Statistics["pattern"])
		if !ok || row.Kind != model.FindingKindFinding {
			continue
		}
		if id, joined := row.Statistics["hypothesis_id"].(string); joined {
			t.findings[id] = hit
		} else if node, ok := t.tree.NodeFor(hit); ok {
			t.findings[node.ID] = hit
		}
	}
	return t
}

// debateTimeShare is the part of the time limit that the search leaves for the debate
// and the last test.
const debateTimeShare = 0.3

// searchDeadline ends the search early enough for the debate to judge what it found.
func (t *swarmTeam) searchDeadline(ctx context.Context) time.Time {
	now := time.Now()
	deadline, limited := ctx.Deadline()
	switch {
	case !limited:
		return now.AddDate(1, 0, 0)
	case !t.reviewing:
		return deadline
	}
	return now.Add(time.Duration(float64(deadline.Sub(now)) * (1 - debateTimeShare)))
}

func (t *swarmTeam) store(run *model.InvestigationRun) {
	run.HypothesisTree = t.tree.Nodes
}

// scope names the rows an agent searched. A rejection on a narrow part says nothing
// about the rest.
func searchScope(partition string, slice map[string]any) string {
	if len(slice) == 0 {
		return partition
	}
	raw, _ := json.Marshal(slice)
	return partition + " " + string(raw)
}

// share returns what the next agent is told about the work of the others.
func (t *swarmTeam) share(findings string, scope string, round int) *discovery.TeamContext {
	team := &discovery.TeamContext{Settled: t.tree.Settled(scope), Reviewed: t.reviewing}
	if round > 1 {
		// The first round stays independent, so the agents start from different ideas.
		team.Findings, team.Tree = findings, t.tree
	}
	return team
}

// observe puts the result of one partition into the tree. It returns the settled
// ideas the agent came back with and that still stand.
func (t *swarmTeam) observe(partition, scope string, round int, plan DiscoveryQueryPlan, found []detectedPattern, rows []map[string]any) []detectedPattern {
	for _, hit := range found {
		id, _ := t.tree.Found(hit, partition, discovery.TablesOf(hit, rows), round)
		if _, known := t.findings[id]; !known {
			t.findings[id] = hit
		}
	}
	for _, rejected := range plan.Rejected {
		t.tree.Rejected(rejected.Hit, partition, scope, rejected.Reasons, round)
	}
	standing := []detectedPattern{}
	for _, repeat := range plan.Repeated {
		t.tree.Repeat(repeat.ID, partition, round)
		if node, ok := t.tree.Node(repeat.ID); ok && node.State != model.HypothesisNodeFalsified {
			standing = append(standing, repeat.Pattern)
		}
	}
	return standing
}

// leads drops the findings that the debate has ruled out.
func (t *swarmTeam) leads(found []detectedPattern) []detectedPattern {
	out := []detectedPattern{}
	for _, hit := range found {
		if node, ok := t.tree.NodeFor(hit); ok && node.State == model.HypothesisNodeFalsified {
			continue
		}
		out = append(out, hit)
	}
	return out
}

// debate lets the critic, the falsifier, and the arbiter work on every finding that
// still waits for a ruling.
func (t *swarmTeam) debate(ctx context.Context, run *model.InvestigationRun, round int, stalled string) {
	t.direction = ""
	if !t.reviewing {
		return
	}
	loop, done := t.f.discoveryLoopFrom(ctx)
	defer done()
	before := len(t.tree.Nodes)
	settled := map[string]string{}
	for _, node := range t.tree.Nodes {
		settled[node.ID] = node.State + node.Ruling
	}
	result, err := loop.Debate(ctx, discovery.DebateInput{
		Domain: t.d, Request: discoveryRequest(t.req), Reviewers: t.reviewers, Records: t.records, Tree: t.tree,
		Findings: t.findings, Round: round, Stalled: stalled, NoCritic: !criticEnabled(t.d.SwarmPolicy),
	})
	t.direction = result.Direction
	run.HypothesesTested += result.Compared
	for id, hit := range result.Joined {
		t.findings[id] = hit
		t.post(run, round, discovery.ActorCritic, model.FindingKindFinding, id, hit.Statement, map[string]any{"pattern": patternRecord(hit), "hypothesis_id": id})
	}
	for _, node := range t.tree.Nodes {
		if settled[node.ID] == node.State+node.Ruling {
			continue
		}
		t.announce(run, round, node)
	}
	t.transcribe(run, result.Calls)
	t.store(run)
	if len(result.Calls) == 0 && err == nil {
		return
	}
	// Saved at once, so a restart neither loses these rulings nor pays for them again.
	run.CostUSD, run.TokensUsed = t.req.Budget.SpentCost(), t.req.Budget.SpentTokens()
	// Saving over a cancel request would lose it.
	if cancelled, _ := t.f.investigationCancelled(run.ID); !cancelled {
		_ = t.f.save("investigation_run", run.ID, *run)
	}
	payload := map[string]any{
		"id": run.ID, "domain_id": run.DomainID, "round": round, "calls": len(result.Calls), "new_ideas": len(t.tree.Nodes) - before,
		"direction": result.Direction, "direction_reason": result.DirectionReason,
	}
	if err != nil {
		payload["error"] = err.Error()
	}
	t.f.event("discovery_debate", payload)
}

// announce writes a verdict where the other agents and the ledger can see it.
func (t *swarmTeam) announce(run *model.InvestigationRun, round int, node model.HypothesisNode) {
	last := node.Lineage[len(node.Lineage)-1]
	switch {
	case node.State == model.HypothesisNodeFalsified:
		id := t.post(run, round, last.Actor, model.FindingKindChallenge, node.ID, last.Reason, map[string]any{"hypothesis_id": node.ID})
		if hit, ok := t.findings[node.ID]; ok {
			t.mark(run, hit, model.HypothesisRejected, id)
		}
	case node.Ruling == model.RulingPromote:
		t.post(run, round, discovery.ActorArbiter, model.FindingKindSupport, node.ID, node.Evidence[len(node.Evidence)-1].Reason, map[string]any{"hypothesis_id": node.ID})
	}
}

func (t *swarmTeam) post(run *model.InvestigationRun, round int, actor, kind, nodeID, body string, stats map[string]any) string {
	node, _ := t.tree.Node(nodeID)
	posted, err := t.f.PostInvestigationFinding(model.InvestigationFinding{
		InvestigationID: run.ID, DomainID: run.DomainID, Round: round, AuthorID: actor, AuthorRole: actor, Kind: kind,
		Hypothesis: node.Statement, Slice: node.Slice, Mechanism: node.Mechanism, Statistics: stats, ExecutionStatus: model.ExecutionOK, Body: body,
	}, false)
	if err != nil {
		return ""
	}
	return posted.ID
}

func (t *swarmTeam) mark(run *model.InvestigationRun, hit detectedPattern, status, findingID string) {
	fp := HypothesisFingerprint(hit.Slice, hit.Mechanism, swarmHypothesisMeasure(t.req, hit), t.snapHash)
	if row, err := t.f.Store.GetHypothesisByFingerprint(run.DomainID, t.snapHash, fp); err == nil && row != nil {
		_ = t.f.markHypothesis(*row, status, hit.PValue, 0, []string{findingID})
	}
}

// transcribe keeps every call of the debate, and checks them for leaked answers as
// any other transcript.
func (t *swarmTeam) transcribe(run *model.InvestigationRun, calls []discovery.DebateCall) {
	audited := []investigate.Call{}
	for _, call := range calls {
		raw, _ := json.Marshal(call)
		row := map[string]any{}
		_ = json.Unmarshal(raw, &row)
		row["tool"] = "debate_" + call.Role
		run.Transcript = append(run.Transcript, row)
		audited = append(audited, investigate.Call{Tool: "debate_" + call.Role, Args: map[string]any{"ideas": call.Ideas, "checks": call.Checks}, Result: call.Answer, Error: call.Error})
	}
	if tree, err := json.Marshal(t.tree.Nodes); err == nil {
		audited = append(audited, investigate.Call{Tool: "hypothesis_tree", Result: string(tree)})
	}
	if err := investigate.AuditTranscript(audited, t.req.Canaries, t.req.HiddenColumns); err != nil {
		run.ObjectiveFlags = appendUnique(run.ObjectiveFlags, "debate transcript: "+err.Error())
	}
}

// promoted splits the candidates into those that go to the last test and those that
// do not, with the reason.
func (t *swarmTeam) promoted(candidates []detectedPattern) ([]detectedPattern, []map[string]any) {
	if !t.reviewing {
		return candidates, nil
	}
	pass, held := []detectedPattern{}, []map[string]any{}
	for _, hit := range candidates {
		node, ok := t.nodeOf(hit)
		if ok && node.State != model.HypothesisNodeFalsified && node.Ruling == model.RulingPromote {
			pass = append(pass, hit)
			continue
		}
		status, reason := "inconclusive", "the arbiter did not rule on it"
		switch {
		case ok && node.State == model.HypothesisNodeFalsified:
			last := node.Lineage[len(node.Lineage)-1]
			status, reason = "falsified", last.Actor+": "+last.Reason
		case ok && node.Ruling == model.RulingHold:
			reason = "arbiter: " + node.Evidence[len(node.Evidence)-1].Reason
		}
		held = append(held, map[string]any{
			"slice": hit.Slice, "mechanism": hit.Mechanism, "measure": hit.Measure, "statement": hit.Statement,
			"validation_status": status, "confirmed": false, "reason": reason, "hypothesis_id": node.ID,
		})
	}
	return pass, held
}

// nodeOf also finds a joined idea, which shares its slice with no other finding.
func (t *swarmTeam) nodeOf(hit detectedPattern) (model.HypothesisNode, bool) {
	if node, ok := t.tree.NodeFor(hit); ok {
		return node, true
	}
	fp := discovery.PatternFingerprint(hit)
	for id, known := range t.findings {
		if discovery.PatternFingerprint(known) == fp {
			return t.tree.Node(id)
		}
	}
	return model.HypothesisNode{}, false
}

// settle writes the result of the last test into the tree.
func (t *swarmTeam) settle(run *model.InvestigationRun, verdicts []map[string]any, tested []detectedPattern) {
	for i, hit := range tested {
		node, ok := t.nodeOf(hit)
		if !ok || i >= len(verdicts) {
			continue
		}
		verdicts[i]["hypothesis_id"], verdicts[i]["debated"] = node.ID, t.reviewing
		reason := fmt.Sprint(verdicts[i]["reason"])
		switch {
		case verdicts[i]["confirmed"] == true:
			t.tree.Confirm(node.ID, reason, run.CurrentRound)
		case verdicts[i]["validation_status"] == "failed":
			t.tree.Falsify(node.ID, model.HypothesisEvidence{Round: run.CurrentRound, Actor: discovery.ActorHoldout, Reason: reason})
		}
	}
	t.tree.ConfirmJoined(run.CurrentRound)
	t.store(run)
}
