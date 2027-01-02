package steward

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// createInvestigation drafts a discovery domain from a goal and datasets,
// adopts it, and starts an investigation. It does not need labeled cases.
func (r *run) createInvestigation(ctx context.Context) error {
	r.step("Designing an investigation from the goal and the datasets")
	draft, tokens, err := r.askSteward(ctx, r.steward, r.in, nil, nil, nil, map[string]any{})
	r.build.TotalTokens += tokens
	record := model.SwarmBuildRound{Round: 1, Change: draft.Change, Agents: []string{}}
	if err != nil {
		record.Error = err.Error()
		r.build.Rounds = append(r.build.Rounds, record)
		r.build.Status = model.SwarmBuildFailed
		r.build.Reason = err.Error()
		return nil
	}
	for _, agent := range draft.Agents {
		record.Agents = append(record.Agents, agent.ID)
	}
	def, rejectedDetectors, err := r.host.StewardDomain(ctx, r.in, draft, nil, nil)
	if err == nil && len(rejectedDetectors) > 0 && r.in.MaxRounds > 1 {
		// Give the steward one retry round with detector rejection reasons.
		if retryDraft, retryTokens, retryErr := r.askSteward(ctx, r.steward, r.in, nil, nil, nil, map[string]any{
			"previous_design":    draftDoc(draft),
			"rejected_detectors": rejectedDetectors,
		}); retryErr == nil {
			r.build.TotalTokens += retryTokens
			if retryDef, _, domErr := r.host.StewardDomain(ctx, r.in, retryDraft, nil, nil); domErr == nil {
				draft, def = retryDraft, retryDef
			}
		}
	}
	if err == nil {
		err = r.host.TryDefinition(ctx, def)
	}
	if err != nil {
		record.Error = err.Error()
		r.build.Rounds = append(r.build.Rounds, record)
		r.build.Status = model.SwarmBuildFailed
		r.build.Reason = err.Error()
		return nil
	}
	r.build.Rounds = append(r.build.Rounds, record)
	r.best, r.bestDraft = def, draft
	r.build.Agents = draft.Agents
	if err := r.adoptInvestigation(); err != nil {
		return err
	}
	datasets := r.in.Datasets
	if len(datasets) == 0 && len(r.in.Records) > 0 {
		datasets = map[string][]map[string]any{"records": r.in.Records}
	}
	run, err := r.host.StartDatasetInvestigation(ctx, r.build.DomainID, r.in.Goal, datasets)
	if err != nil {
		r.build.Status = model.SwarmBuildFailed
		r.build.Reason = strings.TrimSpace(r.build.Reason + "; the investigation could not start: " + err.Error())
		return nil
	}
	r.build.Reason = strings.TrimSpace(r.build.Reason + fmt.Sprintf("; investigation %s finished as %s", run.ID, run.Status))
	if run.Status == model.InvestigationFailed || run.Status == model.InvestigationBudget || run.Status == model.InvestigationIncomplete {
		r.build.Status = model.SwarmBuildFailed
		r.build.Reason = strings.TrimSpace(r.build.Reason + "; the investigation did not finish cleanly")
	}
	return nil
}

// cannotStaff says why a build may not design agents for a domain that exists. It
// returns nothing when it may.
func cannotStaff(d model.Domain, in BuildSwarmInput) string {
	investigation := false
	for _, task := range d.PatternVocab.Tasks {
		investigation = investigation || strings.EqualFold(strings.TrimSpace(task), "investigation") || strings.EqualFold(strings.TrimSpace(task), "discovery")
	}
	if !in.Investigation() || !investigation {
		return "domain " + d.ID + " already exists"
	}
	for _, agent := range d.Specialists {
		if agent.CreatedBy != "steward" {
			return "domain " + d.ID + " already exists and names its own agents"
		}
	}
	if in.Governance != "" || in.UnlimitedSpending {
		return "domain " + d.ID + " already exists and keeps its own governance and limits; change them on the domain"
	}
	return ""
}

func (r *run) adoptInvestigation() error {
	d, err := r.host.AdoptDefinition(r.in, r.best, r.build)
	if err != nil {
		return err
	}
	r.build.DomainID, r.build.Status = d.ID, model.SwarmBuildReady
	if r.pack != nil {
		r.build.Reason = "agents designed for the investigation pack from the goal and the datasets, with no labeled cases"
		return nil
	}
	r.build.Reason = "investigation domain built from the goal and the datasets, with no labeled cases"
	return nil
}
