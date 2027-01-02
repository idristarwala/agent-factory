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
	def, err := r.host.StewardDomain(r.in, draft, nil, nil)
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
	r.build.InvestigationID = run.ID
	r.build.Reason = strings.TrimSpace(r.build.Reason + fmt.Sprintf("; investigation %s finished as %s", run.ID, run.Status))
	if run.Status == model.InvestigationFailed || run.Status == model.InvestigationBudget || run.Status == model.InvestigationIncomplete {
		r.build.Status = model.SwarmBuildFailed
		r.build.Reason = strings.TrimSpace(r.build.Reason + "; the investigation did not finish cleanly")
	}
	return nil
}

func (r *run) adoptInvestigation() error {
	d, err := r.host.AdoptDefinition(r.in, r.best, r.build)
	if err != nil {
		return err
	}
	r.build.DomainID, r.build.Status = d.ID, model.SwarmBuildReady
	r.build.Reason = "investigation domain built from the goal and the datasets, with no labeled cases"
	return nil
}
