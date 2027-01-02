package engine

import (
	"sort"

	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/model"
)

// InvestigationTree joins the stored ideas, arguments, and costs of a run.
func (f *Factory) InvestigationTree(id string) (model.InvestigationTree, error) {
	run, err := f.getInvestigation(id)
	if err != nil {
		return model.InvestigationTree{}, err
	}
	d, err := f.getDomain(run.DomainID)
	if err != nil {
		return model.InvestigationTree{}, err
	}
	traces, err := f.ListDiscoveryTraces(id)
	if err != nil {
		return model.InvestigationTree{}, err
	}
	ideas, err := f.debatedIdeas(id)
	if err == nil && ideas == nil {
		ideas, err = f.ledgerIdeas(run)
	}
	if err != nil {
		return model.InvestigationTree{}, err
	}
	type spent struct {
		cost   float64
		tokens int
	}
	costs := map[string]*spent{}
	for _, trace := range traces {
		key := ideaKey(trace.Slice, trace.Mechanism, trace.Measure)
		if costs[key] == nil {
			costs[key] = &spent{}
		}
		costs[key].cost += trace.CostUSD
		costs[key].tokens += trace.Tokens
	}
	for i := range ideas {
		if s := costs[ideaKey(ideas[i].Slice, ideas[i].Mechanism, ideas[i].Measure)]; s != nil {
			ideas[i].CostUSD, ideas[i].Tokens = &s.cost, &s.tokens
		}
	}
	place := map[string]int{model.HypothesisSupported: 1, model.HypothesisTesting: 2, model.HypothesisProposed: 2, model.HypothesisInconclusive: 3}
	rank := func(idea model.TreeIdea) int {
		if at := place[idea.Status]; at > 0 {
			return at
		}
		return len(place)
	}
	sort.SliceStable(ideas, func(i, j int) bool { return rank(ideas[i]) < rank(ideas[j]) })
	return model.InvestigationTree{
		InvestigationID: id, DomainID: run.DomainID, Status: run.Status, GovernanceMode: governance.DomainGovernanceMode(d), Ideas: ideas,
		Spending: model.TreeSpending{
			CostUSD: run.CostUSD, MaxCostUSD: asFloat(run.Budget["max_cost_usd"]), Tokens: run.TokensUsed, MaxTokens: int(asFloat(run.Budget["max_tokens"])),
			Exhausted: run.Status == model.InvestigationBudget || run.StopReason == model.InvestigationBudget,
		},
	}, nil
}

// ideaKey is the same for one idea in the ledger, the findings, and the traces.
func ideaKey(slice map[string]any, mechanism, measure string) string {
	return HypothesisFingerprint(slice, mechanism, measure, "")
}

// debatedIdeas reads the tree that a debate stores with the run. It returns nil for
// a run without one.
func (f *Factory) debatedIdeas(id string) ([]model.TreeIdea, error) {
	raw, err := f.Store.Get("investigation_run", id)
	if err != nil {
		return nil, err
	}
	rows := rowsFromValue(raw["hypothesis_tree"])
	if raw["hypothesis_tree"] == nil || len(rows) == 0 {
		return nil, nil
	}
	type node struct {
		model.TreeIdea
		State    string           `json:"state"`
		PValue   float64          `json:"p_value"`
		Repeated []map[string]any `json:"repeats"`
		Evidence []struct {
			Kind, Actor, Model, Reason, Error string
			Round                             int
		} `json:"evidence"`
	}
	status := map[string]string{"confirmed": model.HypothesisSupported, "falsified": model.HypothesisRejected, "tested": model.HypothesisInconclusive, "proposed": model.HypothesisProposed}
	out := []model.TreeIdea{}
	for _, row := range rows {
		n, err := decode[node](row)
		if err != nil {
			return nil, err
		}
		idea := n.TreeIdea
		idea.Status, idea.RawP, idea.Repeats = first(status[n.State], n.State), n.PValue, len(n.Repeated)
		idea.ParentIDs, idea.Debate = append([]string{}, idea.ParentIDs...), []model.TreeArgument{}
		for _, e := range n.Evidence {
			idea.Debate = append(idea.Debate, model.TreeArgument{Kind: e.Kind, By: e.Actor, Model: e.Model, Round: e.Round, Body: e.Reason, Error: e.Error})
		}
		out = append(out, idea)
	}
	return out, nil
}

// ledgerIdeas builds the ideas of a run that had no debate from its ledger and its
// shared board.
func (f *Factory) ledgerIdeas(run model.InvestigationRun) ([]model.TreeIdea, error) {
	ledger, err := f.ListHypotheses(run.DomainID, run.ID)
	if err != nil {
		return nil, err
	}
	posts, err := f.ListInvestigationFindings(run.ID)
	if err != nil {
		return nil, err
	}
	about := map[string]string{}
	for _, post := range posts {
		if post.Kind == model.FindingKindFinding {
			about[post.ID] = ideaKey(post.Slice, post.Mechanism, asString(post.Statistics["measure"]))
		}
	}
	debate := map[string][]model.TreeArgument{}
	for _, post := range posts {
		key, ok := about[post.TargetFindingID]
		if ok && (post.Kind == model.FindingKindChallenge || post.Kind == model.FindingKindSupport) {
			debate[key] = append(debate[key], model.TreeArgument{Kind: post.Kind, By: first(post.AuthorRole, post.AuthorID), Round: post.Round, Body: post.Body})
		}
	}
	out, at := []model.TreeIdea{}, map[string]int{}
	for _, idea := range ledger {
		if _, known := at[idea.NearDuplicateOf]; known {
			// A repeat was not tested again, so it is a count on the first idea.
			at[idea.ID] = at[idea.NearDuplicateOf]
			out[at[idea.ID]].Repeats++
			continue
		}
		at[idea.ID] = len(out)
		out = append(out, model.TreeIdea{
			ID: idea.ID, ParentIDs: []string{}, Statement: idea.Statement, Slice: idea.Slice, Mechanism: idea.Mechanism, Measure: idea.Measure, Status: idea.Status,
			Proposer: idea.Proposer, Round: idea.Round, RawP: idea.RawP, AdjustedP: idea.AdjustedP,
			Debate: append([]model.TreeArgument{}, debate[ideaKey(idea.Slice, idea.Mechanism, idea.Measure)]...),
		})
	}
	return out, nil
}
