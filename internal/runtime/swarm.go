package runtime

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func (r *Runner) BeginSwarmCase(c model.Case, d model.Domain, specs []model.SpecialistTemplate, dryRun bool) {
	if dryRun {
		return
	}
	state, _ := r.LoadSwarmState(c)
	state.Roster = []model.SwarmRosterEntry{}
	for _, spec := range specs {
		state.Roster = append(state.Roster, r.RosterEntry(spec))
	}
	_ = r.SaveSwarmState(c, state, false)
	_, _ = r.AppendBoard(c, d, "coordinator", "coordinator", model.BoardKindHandoff,
		"case brief: "+d.Goal, nil, nil, model.TokenUsage{}, false)
}

func (r *Runner) RosterEntry(spec model.SpecialistTemplate) model.SwarmRosterEntry {
	return model.SwarmRosterEntry{
		ID: first(spec.ID, spec.Role), Role: first(spec.Role, spec.ID), Model: first(spec.ModelTier, providers.ModelOf(r.host.ProviderFor("worker"))),
		Owns: append([]string{}, spec.Owns...), MustNotTouch: append([]string{}, spec.MustNotTouch...),
		DoneCriteria: append([]string{}, spec.DoneCriteria...), Status: "idle", Parked: true, ToolStatus: "parked",
	}
}

// extendRoster records agents the coordinator added while the case was running.
func (r *Runner) ExtendRoster(c model.Case, added []model.SpecialistTemplate, dryRun bool) {
	if dryRun {
		return
	}
	state, _ := r.LoadSwarmState(c)
	for _, spec := range added {
		state.Roster = append(state.Roster, r.RosterEntry(spec))
	}
	_ = r.SaveSwarmState(c, state, false)
}

func (r *Runner) FinishProposeSwarm(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, prop model.Proposal) (model.Proposal, error) {
	fresh, err := r.host.GetCase(c.ID)
	if err == nil {
		c = fresh
	}
	if trigger := r.DetectEscalationTrigger(c, d, facts, prop, nil); trigger != "" && trigger != "verifier_rejection" {
		if escalated, escErr := r.MaybeEscalate(c, d, req, facts, lessons, prop, trigger); escErr == nil {
			prop = escalated
		}
	}
	verified, err := r.RunAdversarialVerifier(c, d, prop, facts, req)
	if err != nil {
		return prop, err
	}
	prop = verified
	cold, coldErr := r.RunColdVerifier(c, d, prop, facts, req, lessons)
	if coldErr != nil {
		return prop, coldErr
	}
	prop = cold
	return prop, nil
}

func (r *Runner) caseTrajectory(c model.Case, messages []model.CaseBoardMessage, state model.SwarmState) []model.TrajectoryStep {
	steps := []model.TrajectoryStep{{Seq: 0, Kind: "brief", Actor: "coordinator", Label: "Initial brief", At: c.CreatedAt}}
	seq := 1
	for _, msg := range messages {
		kind := msg.Kind
		label := msg.Body
		switch msg.Kind {
		case model.BoardKindFinding:
			kind = "finding"
		case model.BoardKindChallenge:
			kind = "verifier"
		case model.BoardKindVerdict:
			kind = "verifier"
		case model.BoardKindRevision:
			kind = "revision"
		case model.BoardKindHandoff:
			kind = "handoff"
		}
		steps = append(steps, model.TrajectoryStep{Seq: seq, Kind: kind, Actor: msg.AuthorRole, Label: label, At: msg.CreatedAt})
		seq++
	}
	if c.ProposalID != "" {
		steps = append(steps, model.TrajectoryStep{Seq: seq, Kind: "proposal", Actor: "worker", Label: "Proposal " + c.ProposalID, Detail: c.ProposalID})
		seq++
	}
	if c.DecisionID != "" {
		steps = append(steps, model.TrajectoryStep{Seq: seq, Kind: "decision", Actor: "operator", Label: "Decision " + c.DecisionID, Detail: c.DecisionID})
	}
	_ = state
	return steps
}

func (r *Runner) CaseRoster(caseID string) ([]model.SwarmRosterEntry, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return nil, err
	}
	state, err := r.LoadSwarmState(c)
	if err != nil {
		return nil, err
	}
	return state.Roster, nil
}

func (r *Runner) CaseTrajectory(caseID string) ([]model.TrajectoryStep, error) {
	view, err := r.CaseBoardView(caseID)
	if err != nil {
		return nil, err
	}
	return view.Trajectory, nil
}
