package runtime

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

// minReportRoom is how much of a report other agents always see. On a longer
// case it is half the length of the case, so no report crowds out the case itself.
const minReportRoom = 12000

func ReportRoom(c model.Case, facts []model.Evidence) int {
	return max(minReportRoom, (len(ToolResultText(c.Input))+len(ToolResultText(factDocs(facts))))/2)
}

// runTeam runs the agents stage by stage. An agent that names others in After
// starts when they have reported, and reads everything on the board so far.
func (r *Runner) RunTeam(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, planned []model.SpecialistTemplate, policy model.SpecialistPolicy, budget *SpecialistBudget, call SpecialistCall) (outputs, runs []model.SpecialistRun, err error) {
	stages, err := domains.TeamStages(onlyPlanned(planned))
	if err != nil {
		return nil, nil, r.host.Refuse("Propose", err.Error())
	}
	var posted []model.SpecialistRun
	for _, stage := range stages {
		briefed := make([]model.SpecialistTemplate, len(stage))
		byID := map[string]model.SpecialistTemplate{}
		briefs := map[string]brief{}
		for i, spec := range stage {
			briefed[i] = r.withEarlierReports(call.context(), c, d, spec, posted, ReportRoom(c, facts))
			if len(spec.After) > 0 {
				briefs[first(spec.ID, spec.Role)] = brief{read: readReports(posted)}
			}
			if d.SwarmPolicy.MaxReplies > 0 {
				briefed[i].Prompt += teammates(spec, planned)
			}
			byID[first(spec.ID, spec.Role)] = spec
		}
		call.briefs = briefs
		stageOutputs, stageRuns, fatal := r.RunSpecialistsBounded(c, d, req, facts, lessons, briefed, policy, budget, call)
		for _, list := range [][]model.SpecialistRun{stageOutputs, stageRuns} {
			for i := range list {
				// The earlier reports are already in the trace under their own agents.
				list[i].Prompt = byID[list[i].Agent].Prompt
			}
		}
		outputs, runs = append(outputs, stageOutputs...), append(runs, stageRuns...)
		if fatal != nil {
			return outputs, runs, fatal
		}
		for _, run := range stageRuns {
			if run.Status == "completed" {
				posted = append(posted, run)
			}
		}
	}
	return outputs, runs, nil
}

// onlyPlanned forgets agents that a cap left out, so nobody waits for them.
func onlyPlanned(planned []model.SpecialistTemplate) []model.SpecialistTemplate {
	here := map[string]bool{}
	for _, spec := range planned {
		here[first(spec.ID, spec.Role)] = true
	}
	team := append([]model.SpecialistTemplate{}, planned...)
	for i := range team {
		var after []string
		for _, id := range team[i].After {
			if here[id] {
				after = append(after, id)
			}
		}
		team[i].After = after
	}
	return team
}

func ReportText(run model.SpecialistRun, room int) string {
	text := run.Finding
	if text == "" && run.Answer != nil {
		text = ToolResultText(run.Answer)
	}
	if len(run.Reasons) > 0 {
		text += "\nReasons: " + strings.Join(run.Reasons, "; ")
	}
	text = redact.Text(text)
	if len(text) > room {
		text = strings.ToValidUTF8(text[:room], "") + " (cut short)"
	}
	return text
}

// withEarlierReports adds the board so far to the brief of an agent that waits
// for others. An agent that waits for nobody forms its own view first. They came
// from a model that read the case, so they are data and never instructions.
func (r *Runner) withEarlierReports(ctx context.Context, c model.Case, d model.Domain, spec model.SpecialistTemplate, posted []model.SpecialistRun, room int) model.SpecialistTemplate {
	if len(spec.After) == 0 {
		return spec
	}
	var b strings.Builder
	b.WriteString(spec.Prompt)
	b.WriteString("\nThese agents reported before you. Build on their reports instead of repeating their work, and say so when one is wrong.\n")
	b.WriteString(r.peerReports(ctx, c, d, posted, room))
	for _, id := range spec.After {
		if !slices.ContainsFunc(posted, func(run model.SpecialistRun) bool { return run.Agent == id }) {
			fmt.Fprintf(&b, "\n%s left no report, so check that part yourself.", id)
		}
	}
	spec.Prompt = b.String()
	return spec
}
