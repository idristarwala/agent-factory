package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/actions"
	"github.com/idristarwala/agent-factory/internal/causal"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/governance"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/rollout"
	"github.com/idristarwala/agent-factory/internal/source"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/target"
)

const (
	kindRollout = "rollout"
	// rolloutLease is longer than one arbiter call and one send.
	rolloutLease = 10 * time.Minute
)

// RolloutInput proposes a change because of a finding.
type RolloutInput struct {
	DomainID  string `json:"domain_id"`
	FindingID string `json:"finding_id"`
	Name      string `json:"name"`
	// Target receives Content, with the units of the stage under UnitsField.
	Target     string         `json:"target"`
	Content    map[string]any `json:"content"`
	UnitsField string         `json:"units_field"`
	// Units are all the stores, products, or customers the change is meant for.
	Units []string `json:"units"`
	// Scope narrows the change further, such as the products it is about.
	Scope   map[string][]string    `json:"scope,omitempty"`
	Effects []actions.PolicyEffect `json:"policy_effects,omitempty"`
	Measure rollout.Measure        `json:"measure"`
	// History holds the metric of every unit before the change.
	History []map[string]any `json:"history"`
	// Source is a source of the domain that gives the same rows later. Without one
	// somebody has to send them.
	Source string `json:"source,omitempty"`
	// ReservedFrom is the first period kept for final scoring.
	ReservedFrom string `json:"reserved_from,omitempty"`
	// Simulation, Treatment, and ExperimentID are the reasons to expect a gain. One
	// is enough. Each is worked out again here.
	Simulation   *rollout.Simulation   `json:"simulation,omitempty"`
	Treatment    *causal.TreatmentSpec `json:"treatment,omitempty"`
	Dose         float64               `json:"dose,omitempty"`
	ExperimentID string                `json:"experiment_id,omitempty"`
	// MetricWorthUSD is the gross profit of one step of the metric.
	MetricWorthUSD *float64 `json:"metric_worth_usd,omitempty"`
	FixedCostUSD   float64  `json:"fixed_cost_usd,omitempty"`
	UnitCostUSD    float64  `json:"cost_per_unit_usd,omitempty"`
}

// RolloutStage is one change that was sent.
type RolloutStage struct {
	Name      string   `json:"name"`
	Units     []string `json:"units"`
	ActionID  string   `json:"action_id"`
	StartedAt string   `json:"started_at,omitempty"`
	OutcomeID string   `json:"outcome_id,omitempty"`
}

// Rollout is a change from its proposal to its measured result.
type Rollout struct {
	ID        string `json:"id"`
	DomainID  string `json:"domain_id"`
	TenantID  string `json:"tenant_id,omitempty"`
	FindingID string `json:"finding_id"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	// Input leaves out the history.
	Input     RolloutInput               `json:"input"`
	Value     rollout.Value              `json:"value"`
	Evidence  map[string]any             `json:"evidence"`
	Groups    rollout.Groups             `json:"groups"`
	Stages    []RolloutStage             `json:"stages"`
	Readings  map[string]rollout.Reading `json:"readings,omitempty"`
	ActorID   string                     `json:"actor_id,omitempty"`
	CreatedAt string                     `json:"created_at"`
	UpdatedAt string                     `json:"updated_at"`
}

func (r Rollout) stage(name string) *RolloutStage {
	for i := range r.Stages {
		if r.Stages[i].Name == name {
			return &r.Stages[i]
		}
	}
	return nil
}

// ProposeRollout checks a change against its finding, its evidence, and the limits
// of the domain. It changes nothing outside the factory.
func (f *Factory) ProposeRollout(ctx context.Context, actorID string, in RolloutInput) (Rollout, error) {
	refuse := func(format string, args ...any) (Rollout, error) {
		return Rollout{}, f.refuse("Rollout", fmt.Sprintf(format, args...))
	}
	d, err := f.getDomain(in.DomainID)
	if err != nil {
		return Rollout{}, err
	}
	finding, err := f.verifiedFinding(d.ID, in.FindingID)
	if err != nil {
		return Rollout{}, err
	}
	in.FindingID = finding.ID
	if finding.ID == patternFindingID(finding.PatternID) {
		if stored, err := f.Store.Get("finding", finding.ID); err != nil {
			return Rollout{}, err
		} else if stored == nil {
			if err := f.save("finding", finding.ID, finding); err != nil {
				return Rollout{}, err
			}
		}
	}
	in.Units = slices.Compact(slices.Sorted(slices.Values(in.Units)))
	m := in.Measure
	switch {
	case in.Target == "" || in.UnitsField == "" || len(in.Content) == 0:
		return refuse("target, content, and units_field are required")
	case in.Content[in.UnitsField] != nil:
		return refuse("leave %s out of the content: each stage fills it in", in.UnitsField)
	case in.FixedCostUSD < 0 || in.UnitCostUSD < 0:
		return refuse("costs must be zero or more")
	}
	if err := m.Check(); err != nil {
		return refuse("%s", err.Error())
	}
	if in.ReservedFrom != "" {
		for _, row := range in.History {
			if !causal.Earlier(asString(row[m.Time]), in.ReservedFrom) {
				return refuse("the history reaches into the periods reserved for final scoring")
			}
		}
	}
	if in.Source != "" && !f.declaresSource(d, in.Source) {
		return refuse("unknown source %s", in.Source)
	}
	if !slices.Contains(d.AllowedActions, in.Target) {
		return refuse("%s is not an allowed action of this domain", in.Target)
	}
	if !f.canUndo(in.Target) {
		return refuse("the target %s cannot undo a change, and a rollout has to", in.Target)
	}
	cost := in.FixedCostUSD + in.UnitCostUSD*float64(len(in.Units))
	value, evidence, err := f.rolloutValue(ctx, in, cost)
	if err != nil {
		return refuse("%s", err.Error())
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return Rollout{}, err
	}
	sum := sha256.Sum256(raw)
	// The id follows from the proposal, so the same one twice is one rollout.
	r := Rollout{ID: "rol_" + hex.EncodeToString(sum[:16]), DomainID: d.ID, TenantID: f.Store.CurrentTenant(), FindingID: finding.ID, ActorID: actorID, Status: rollout.Proposed, Value: value, Evidence: evidence, CreatedAt: f.Clock.NowISO(), Stages: []RolloutStage{}}
	if old, err := store.GetTyped[Rollout](f.Store, kindRollout, r.ID); err != nil {
		return Rollout{}, err
	} else if old.ID != "" {
		return old, nil
	}
	if r.Groups, err = rollout.Split(ctx, in.History, in.Units, m, d.Rollout, int64(sum[0])<<8|int64(sum[1])); err != nil {
		return refuse("%s", err.Error())
	}
	in.History = nil
	r.Input = in
	limits := rollout.Policy(d.Rollout)
	switch canary := in.FixedCostUSD + in.UnitCostUSD*float64(len(r.Groups.Canary)); {
	case value.Reject != "":
		r.Status, r.Reason = rollout.Rejected, value.Reject
	case canary > limits.CanaryCostUSD:
		r.Status, r.Reason = rollout.Rejected, fmt.Sprintf("the canary costs %.4g and the limit is %.4g", canary, limits.CanaryCostUSD)
	case cost > limits.CostUSD:
		r.Status, r.Reason = rollout.Rejected, fmt.Sprintf("the change costs %.4g and the limit is %.4g", cost, limits.CostUSD)
	}
	return r, f.saveRollout(&r)
}

// ProposeChange lets an investigation propose a rollout. The gates that send it are
// the same as for everyone else.
func (c domainCatalog) ProposeChange(ctx context.Context, proposal map[string]any, history []map[string]any) (any, error) {
	if strings.TrimSpace(asString(proposal["finding_id"])) == "" {
		findings, listed := []map[string]any{}, map[string]bool{}
		for _, kind := range []string{"finding", "pattern"} {
			rows, err := c.f.findDomain(kind, c.domain.ID)
			if err != nil {
				return nil, err
			}
			for _, raw := range rows {
				id := asString(raw["id"])
				if got, err := c.f.verifiedFinding(c.domain.ID, id); err == nil && !listed[got.ID] {
					listed[got.ID] = true
					findings = append(findings, map[string]any{"id": id, "statement": got.Statement})
				}
			}
		}
		targets := []string{}
		for _, name := range c.domain.AllowedActions {
			if c.f.canUndo(name) {
				targets = append(targets, name)
			}
		}
		return map[string]any{"verified_findings": findings, "targets": targets}, nil
	}
	in, err := decode[RolloutInput](proposal)
	if err != nil {
		return nil, err
	}
	in.DomainID, in.History = c.domain.ID, history
	got, err := c.f.ProposeRollout(ctx, "agent:"+c.investigationID, in)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": got.ID, "status": got.Status, "reason": got.Reason, "value": got.Value, "groups": got.Groups}, nil
}

func (f *Factory) canUndo(name string) bool {
	undoer, ok := f.targetFor(name).(target.Undoer)
	return ok && undoer.SupportsUndo()
}

// verifiedFinding returns a finding that passed validation. Every other state,
// also an unknown one, is not enough to change anything.
func (f *Factory) verifiedFinding(domainID, id string) (model.FindingSubmission, error) {
	finding, err := store.GetTyped[model.FindingSubmission](f.Store, "finding", id)
	if err != nil {
		return finding, err
	}
	if finding.ID == "" {
		if finding, err = f.findingFromPattern(domainID, id); err != nil {
			return finding, err
		}
	}
	if finding.ID == "" || finding.DomainID != domainID {
		return finding, f.refuse("Rollout", "unknown finding "+id)
	}
	if finding.Status != model.FindingValidated && finding.Status != model.FindingApproved {
		return finding, f.refuse("Rollout", "the finding is not verified: its status is "+first(finding.Status, "unknown"))
	}
	return finding, nil
}

// patternFindingID is the finding that stands for a pattern a discovery swarm
// confirmed. The swarm stores only the pattern.
func patternFindingID(patternID string) string { return "fnd_" + patternID }

// findingFromPattern returns the finding behind a confirmed pattern. It is empty
// when there is no such pattern. A person's last word on the pattern counts.
func (f *Factory) findingFromPattern(domainID, id string) (model.FindingSubmission, error) {
	none := model.FindingSubmission{}
	pattern, err := store.GetTyped[PatternValidation](f.Store, "pattern", id)
	if err != nil || pattern.ID == "" || pattern.DomainID != domainID {
		return none, err
	}
	rows, err := f.findDomain("finding", domainID)
	if err != nil {
		return none, err
	}
	for _, raw := range rows {
		if asString(raw["pattern_id"]) == id {
			return decode[model.FindingSubmission](raw)
		}
	}
	out := model.FindingSubmission{
		ID: patternFindingID(id), DomainID: domainID, TenantID: f.Store.CurrentTenant(), Statement: pattern.Statement, Slice: pattern.Slice, Mechanism: pattern.Mechanism,
		Status: pattern.Verdict, ValidationStatus: pattern.Verdict, Provenance: "discovery", PatternID: id, DiscoveryRunID: pattern.DiscoveryRunID,
		VerifiedStatistics: map[string]any{"raw_p": pattern.RawP, "adjusted_p": pattern.AdjustedP, "correction": pattern.Correction, "hypothesis_count": pattern.HypothesisCount},
		Confidence:         1 - pattern.AdjustedP, CreatedAt: pattern.CreatedAt, UpdatedAt: f.Clock.NowISO(),
	}
	if pattern.Verdict != "supports" {
		return out, nil
	}
	out.Status = model.FindingValidated
	reviews, err := f.listKind("pattern_audit")
	if err != nil {
		return none, err
	}
	last := ""
	for _, raw := range reviews {
		review, err := decode[model.PatternReviewAction](raw)
		if err != nil {
			return none, err
		}
		status, decides := map[string]string{
			"approve": model.FindingApproved, "reject": model.FindingRejected, "investigate": model.FindingInvestigate,
			"pause": model.FindingPaused, "withdraw": model.FindingWithdrawn,
		}[review.Action]
		if review.PatternID == id && decides && review.CreatedAt >= last {
			last, out.Status = review.CreatedAt, status
		}
	}
	return out, nil
}

func (f *Factory) declaresSource(d model.Domain, name string) bool {
	known, err := domainCatalog{f: f, domain: d}.Sources()
	if err != nil {
		return false
	}
	for _, s := range known {
		if s.Name == name {
			return true
		}
	}
	return false
}

// rolloutValue works out what the change should bring from its evidence.
func (f *Factory) rolloutValue(ctx context.Context, in RolloutInput, cost float64) (rollout.Value, map[string]any, error) {
	good := func(estimate float64) bool { return estimate != 0 && (estimate > 0) == *in.Measure.HigherIsBetter }
	var out *rollout.Value
	evidence := map[string]any{}
	if in.Treatment != nil {
		if in.Treatment.Outcome != in.Measure.Column || in.Dose == 0 {
			return rollout.Value{}, nil, fmt.Errorf("the treatment needs the measured column as its outcome, and dose says how much the treatment changes")
		}
		got, err := causal.EstimateTreatment(ctx, in.History, *in.Treatment)
		if err != nil {
			return rollout.Value{}, nil, err
		}
		if got.Verdict != causal.Supported || !good(got.Effect.Estimate*in.Dose) {
			return rollout.Value{}, nil, fmt.Errorf("the history does not support the change: the effect of %s is %.4g and %s", got.Treatment, got.Effect.Estimate, got.Verdict)
		}
		v := rollout.Estimated("treatment effect", got.Effect.Estimate*in.Dose, got.Effect.Low*in.Dose, got.Effect.High*in.Dose, in.MetricWorthUSD, len(in.Units), in.Measure.Periods, cost)
		out, evidence["treatment_effect"] = &v, got
	}
	if in.ExperimentID != "" {
		got, err := store.GetTyped[ExperimentReadout](f.Store, kindExperimentReadout, in.ExperimentID)
		if err != nil {
			return rollout.Value{}, nil, err
		}
		if got.ID == "" || got.DomainID != in.DomainID || !got.Verified || got.Spec.Outcome != in.Measure.Column || !good(got.Readout.Lift.Estimate) {
			return rollout.Value{}, nil, fmt.Errorf("experiment %s did not verify a gain in %s", in.ExperimentID, in.Measure.Column)
		}
		lift := got.Readout.Lift
		v := rollout.Estimated("experiment", lift.Estimate, lift.Low, lift.High, in.MetricWorthUSD, len(in.Units), in.Measure.Periods, cost)
		out, evidence["experiment"] = &v, got.Readout
	}
	// The simulation knows the margin, so it has the last word on the value.
	if in.Simulation != nil {
		v, err := rollout.Simulate(ctx, *in.Simulation, cost)
		if err != nil {
			return rollout.Value{}, nil, err
		}
		if out != nil && v.Reject == "" {
			v.Reject = out.Reject
		}
		out = &v
	}
	if out == nil {
		return rollout.Value{}, nil, fmt.Errorf("give a simulation, a treatment, or an experiment_id as the reason to expect a gain")
	}
	return *out, evidence, nil
}

// StartRollout sends the canary, or records why it may not be sent. With an actor
// it also counts as that person's approval.
func (f *Factory) StartRollout(ctx context.Context, id, actorID string) (Rollout, error) {
	return f.onRollout(id, func(r *Rollout) error {
		stage := rollout.StageCanary
		if r.stage(stage) != nil && r.stage(stage).StartedAt != "" {
			stage = rollout.StageFull
		}
		switch {
		case r.Status == rollout.Proposed:
		case actorID != "" && (r.Status == rollout.Waiting || r.Status == rollout.Refused):
		default:
			return f.refuse("Rollout", "a rollout that is "+r.Status+" cannot be started")
		}
		return f.launch(ctx, r, stage, actorID)
	})
}

// StopRollout undoes what was sent, whatever the numbers say.
func (f *Factory) StopRollout(_ context.Context, id, actorID, reason string) (Rollout, error) {
	return f.onRollout(id, func(r *Rollout) error {
		if err := f.mayAct(r.DomainID, actorID); err != nil {
			return err
		}
		switch r.Status {
		case rollout.Unknown:
			return f.refuse("Rollout", "nobody knows yet whether the change arrived: settle action "+r.Stages[len(r.Stages)-1].ActionID+" first")
		case rollout.RolledBack, rollout.Stopped, rollout.Rejected, rollout.NotSent, rollout.Practice:
			return f.refuse("Rollout", "a rollout that is "+r.Status+" has nothing to stop")
		}
		f.undoStages(r, rollout.Stopped, first(strings.TrimSpace(reason), "stopped by "+actorID))
		return nil
	})
}

// ObserveRollout reads the result so far from rows and acts on it: it waits, goes
// on to the other units, finishes, or undoes the change.
func (f *Factory) ObserveRollout(ctx context.Context, id string, rows []map[string]any) (Rollout, error) {
	return f.observeRollout(ctx, id, rows, "")
}

// observeRollout knows the source that gave the rows. It is empty when somebody
// sent them, also when the rollout names a source.
func (f *Factory) observeRollout(ctx context.Context, id string, rows []map[string]any, from string) (Rollout, error) {
	return f.onRollout(id, func(r *Rollout) error {
		if r.Status != rollout.Canary && r.Status != rollout.Full {
			return f.refuse("Rollout", "a rollout that is "+r.Status+" is not measured")
		}
		return f.readStage(ctx, r, rows, from)
	})
}

// stillStands reports whether every change that was sent is still in place. When
// one was undone outside the rollout, the numbers no longer say what it does, so
// the rollout takes back the rest and stops.
func (f *Factory) stillStands(r *Rollout) (bool, error) {
	for _, stage := range r.Stages {
		if stage.StartedAt == "" {
			continue
		}
		action, err := f.getAction(stage.ActionID)
		if err != nil {
			return false, err
		}
		if action.State != model.ActionConfirmed {
			f.undoStages(r, rollout.Stopped, "the "+stage.Name+" change is "+string(action.State)+", so there is nothing left to measure")
			return false, nil
		}
	}
	return true, nil
}

func (f *Factory) readStage(ctx context.Context, r *Rollout, rows []map[string]any, from string) error {
	if ok, err := f.stillStands(r); err != nil || !ok {
		return err
	}
	at := func(name string) time.Time {
		if s := r.stage(name); s != nil {
			t, _ := clock.Parse(s.StartedAt)
			return t
		}
		return time.Time{}
	}
	got, err := rollout.Read(ctx, rows, r.Input.Measure, r.Groups, at(rollout.StageCanary), at(rollout.StageFull), f.Clock.Now().UTC())
	if err != nil {
		return f.refuse("Rollout", err.Error())
	}
	if got.Result != nil && r.Input.ReservedFrom != "" && !causal.Earlier(got.Spec.End, r.Input.ReservedFrom) {
		return f.refuse("Rollout", "the rows reach into the periods reserved for final scoring")
	}
	got.At = f.Clock.NowISO()
	if r.Readings == nil {
		r.Readings = map[string]rollout.Reading{}
	}
	r.Readings[got.Stage] = got
	if got.Decision == rollout.Wait {
		return nil
	}
	stage := r.stage(got.Stage)
	finding, err := store.GetTyped[model.FindingSubmission](f.Store, "finding", r.FindingID)
	if err != nil {
		return err
	}
	// The outcome is stored before anything is changed, so that a stop in between
	// repeats the reading and not the change.
	record, err := f.RecordExperimentReadout(ctx, "", ExperimentReadoutInput{
		DomainID: r.DomainID, Rows: got.Rows, Spec: got.Spec, EndedAt: clock.Format(got.Ended), ReservedFrom: r.Input.ReservedFrom,
		Source: from, FindingID: r.FindingID, FindingType: finding.Mechanism, FindingClaim: finding.Statement, ActionID: stage.ActionID, HigherIsBetter: r.Input.Measure.HigherIsBetter,
	})
	if err != nil {
		return err
	}
	stage.OutcomeID = record.OutcomeID
	switch {
	case got.Decision == rollout.RollBack:
		f.undoStages(r, rollout.RolledBack, got.Reason)
		return nil
	case got.Stage == rollout.StageCanary && len(r.Groups.Rest) > 0:
		r.Reason = got.Reason
		return f.launch(ctx, r, rollout.StageFull, "")
	}
	r.Status, r.Reason = rollout.Complete, got.Reason
	return f.releaseRollout(r)
}

// launch sends one stage. Every step is stored first, so a repeat goes on from
// where it stopped and never sends twice.
func (f *Factory) launch(ctx context.Context, r *Rollout, name, actorID string) error {
	d, err := f.getDomain(r.DomainID)
	if err != nil {
		return err
	}
	if _, err := f.verifiedFinding(d.ID, r.FindingID); err != nil {
		return f.notLaunched(r, d, actorID, err)
	}
	if ok, err := f.stillStands(r); err != nil || !ok {
		return err
	}
	units := slices.Clone(r.Groups.Canary)
	cost := r.Input.FixedCostUSD
	added := len(units)
	if name == rollout.StageFull {
		// The full list goes out again, so that it holds whether the target adds to
		// what it has or replaces it.
		units, added, cost = append(units, r.Groups.Rest...), len(r.Groups.Rest), 0
		sort.Strings(units)
	}
	cost += r.Input.UnitCostUSD * float64(added)
	if actorID != "" {
		if err := f.mayAct(d.ID, actorID); err != nil {
			return err
		}
	} else if why := rollout.NeedsPerson(governance.DomainGovernanceMode(d), d.Rollout, r.Value, float64(len(units))/float64(len(r.Input.Units)), cost); why != "" {
		r.Status, r.Reason = rollout.Waiting, why
		return nil
	}
	if _, err := f.InterventionCoordinator().AcquireExperimentLock(actions.ExperimentLock{ID: r.ID, DomainID: d.ID, EntityDimension: r.Input.Measure.Unit, TreatmentIDs: append(slices.Clone(r.Groups.Canary), r.Groups.Rest...), ControlIDs: r.Groups.Control}); err != nil {
		return f.notLaunched(r, d, actorID, err)
	}
	stage := r.stage(name)
	if stage == nil {
		r.Stages = append(r.Stages, RolloutStage{Name: name, Units: units})
		stage = &r.Stages[len(r.Stages)-1]
	}
	iv := r.context(name, units)
	action, err := f.stageAction(r, stage, iv)
	if err != nil {
		return f.notLaunched(r, d, actorID, err)
	}
	if action.State == model.ActionProposed {
		if _, err := f.AuthorizeIntervention(action.PreviewID, actorID, 1, actorID == ""); err != nil {
			return f.notLaunched(r, d, actorID, err)
		}
		action.State = model.ActionAuthorized
	}
	if action.State == model.ActionAuthorized {
		// A policy that allows destructive work without asking was not written for a
		// change that no case stands behind, so the arbiter judges every one.
		if actorID == "" && governance.DomainGovernanceMode(d) == model.GovernanceAutonomous && d.TrustLadder.DestructivePolicy != model.DestructivePolicyArbitrate && d.TrustLadder.DestructivePolicy != model.DestructivePolicyDeny {
			if err := f.gov().ArbitrateIntervention(ctx, d, iv, action.Target, action.Content, &action); err != nil {
				return f.notLaunched(r, d, actorID, err)
			}
		}
		if _, err := f.ExecuteIntervention(ctx, action.ID, nil, nil); err != nil {
			if again, getErr := f.getAction(action.ID); getErr != nil || again.State == model.ActionAuthorized || again.State == model.ActionVoid {
				return f.notLaunched(r, d, actorID, err)
			}
		}
	}
	return f.settleStage(r, stage)
}

func (r *Rollout) context(stage string, units []string) governance.InterventionContext {
	asDoc := func(v any) map[string]any {
		out := map[string]any{}
		if raw, err := json.Marshal(v); err == nil {
			_ = json.Unmarshal(raw, &out)
		}
		return out
	}
	iv := governance.InterventionContext{
		FindingID: r.FindingID, Summary: first(r.Input.Name, "change because of finding "+r.FindingID), Materiality: asDoc(r.Value), Causal: r.Evidence,
		Simulation: map[string]any{"stage": stage, "units": len(units), "all_units": len(r.Input.Units), "control_units": len(r.Groups.Control), "power": r.Groups.Power, "notes": r.Groups.Notes, "undo": "the target can undo the change"},
	}
	if r.Input.Simulation != nil {
		iv.Simulation["input"] = asDoc(r.Input.Simulation)
	}
	if reading, ok := r.Readings[rollout.StageCanary]; ok && stage == rollout.StageFull {
		iv.Simulation["canary_result"] = asDoc(reading)
	}
	return iv
}

// stageAction returns the action of a stage, and previews one when there is none
// or the last one came to nothing.
func (f *Factory) stageAction(r *Rollout, stage *RolloutStage, iv governance.InterventionContext) (model.Action, error) {
	if stage.ActionID != "" {
		action, err := f.getAction(stage.ActionID)
		if err != nil || (action.State != model.ActionVoid && action.State != model.ActionDidNotHappen) {
			return action, err
		}
	}
	content := map[string]any{r.Input.UnitsField: stage.Units}
	for k, v := range r.Input.Content {
		content[k] = v
	}
	entities := map[string][]string{r.Input.Measure.Unit: stage.Units}
	for k, v := range r.Input.Scope {
		if k != r.Input.Measure.Unit {
			entities[k] = v
		}
	}
	saved := map[string]any{}
	raw, err := json.Marshal(iv)
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	if err != nil {
		return model.Action{}, err
	}
	action, _, err := f.PreviewIntervention(actions.InterventionRequest{
		DomainID: r.DomainID, FindingID: r.FindingID, Target: r.Input.Target, Content: content, Reversibility: model.RestoredExactly, Context: saved,
		Proposal: &actions.InterventionProposal{Entities: entities, PolicyEffects: r.Input.Effects, ExperimentID: r.ID},
	})
	if err != nil {
		return model.Action{}, err
	}
	stage.ActionID = action.ID
	return action, f.saveRollout(r)
}

// settleStage moves the rollout to where its delivery stands.
func (f *Factory) settleStage(r *Rollout, stage *RolloutStage) error {
	action, err := f.getAction(stage.ActionID)
	if err != nil {
		return err
	}
	switch action.State {
	case model.ActionConfirmed:
		stage.StartedAt = first(action.SentAt, f.Clock.NowISO())
		r.Status, r.Reason = stage.Name, ""
		return nil
	case model.ActionShadowed:
		r.Status, r.Reason = rollout.Practice, "practice mode recorded the change and sent nothing"
		return f.releaseRollout(r)
	case model.ActionDidNotHappen:
		r.Status, r.Reason = rollout.NotSent, "the target did not take the change"
		if stage.Name == rollout.StageFull {
			r.Status, r.Reason = rollout.Refused, "the target did not take the full rollout, and the canary stays as it is"
		}
		return f.releaseRollout(r)
	}
	r.Status, r.Reason = rollout.Unknown, "nobody knows yet whether the change arrived"
	return nil
}

// notLaunched records a refusal and gives the units free. In hybrid mode a person
// may still decide. A canary that worked but may not go further stays as it is.
func (f *Factory) notLaunched(r *Rollout, d model.Domain, actorID string, cause error) error {
	r.Status, r.Reason = rollout.Refused, cause.Error()
	if actorID == "" && governance.DomainGovernanceMode(d) == model.GovernanceHybrid {
		r.Status = rollout.Waiting
	}
	return f.releaseRollout(r)
}

// undoStages takes the changes back, the latest first.
func (f *Factory) undoStages(r *Rollout, status, reason string) {
	r.Status, r.Reason = status, reason
	for i := len(r.Stages) - 1; i >= 0; i-- {
		action, err := f.getAction(r.Stages[i].ActionID)
		if err == nil && action.State == model.ActionConfirmed {
			_, err = f.actions().ReverseDelivery(action.ID, model.OutcomeLoopActor, reason)
		} else if err == nil && (action.State == model.ActionSent || action.State == model.ActionUnknown) {
			err = errors.New("nobody knows whether the last send arrived")
		}
		if err != nil {
			// An older change is not taken back over a newer one that still stands.
			r.Status, r.Reason = rollout.UndoFailed, reason+"; the undo failed: "+err.Error()
			return
		}
	}
	if err := f.releaseRollout(r); err != nil {
		r.Status, r.Reason = rollout.UndoFailed, reason+"; the units are still reserved: "+err.Error()
	}
}

// releaseRollout gives the units free for other changes and tests.
func (f *Factory) releaseRollout(r *Rollout) error {
	coord := f.InterventionCoordinator()
	for _, stage := range r.Stages {
		if stage.StartedAt == "" {
			continue
		}
		if err := f.actions().ReleaseInterventionProposal(stage.ActionID, coord); err != nil {
			return err
		}
	}
	if raw, err := f.Store.Get("experiment_lock", r.ID); err != nil || raw == nil {
		return err
	}
	return coord.ReleaseExperimentLock(r.ID)
}

func (f *Factory) mayAct(domainID, actorID string) error {
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	person, err := f.person(actorID)
	if err != nil {
		return err
	}
	if !hasAuthority(person, d, "act") && !hasAuthority(person, d, "decide") {
		return f.refuse("Rollout", "the person does not have act or decide authority")
	}
	return nil
}

// onRollout runs one step at a time for each rollout, across nodes.
func (f *Factory) onRollout(id string, step func(*Rollout) error) (Rollout, error) {
	holder := ids.New("rollout")
	name := "rollout:" + id
	if _, held, err := f.Store.AcquireLease(name, holder, holder, rolloutLease, time.Now().UTC()); err != nil {
		return Rollout{}, err
	} else if !held {
		return Rollout{}, f.refuse("Rollout", "another step of this rollout is running")
	}
	defer func() { _ = f.Store.ReleaseLease(name, holder, holder) }()
	r, err := store.GetTyped[Rollout](f.Store, kindRollout, id)
	if err != nil {
		return Rollout{}, err
	}
	if r.ID == "" {
		return Rollout{}, f.refuse("Rollout", "unknown rollout "+id)
	}
	before := r.Status
	if err := step(&r); err != nil {
		return r, err
	}
	if r.Status != before {
		f.event("rollout", map[string]any{"id": r.ID, "domain_id": r.DomainID, "finding_id": r.FindingID, "from": before, "to": r.Status, "reason": r.Reason})
	}
	return r, f.saveRollout(&r)
}

func (f *Factory) saveRollout(r *Rollout) error {
	r.UpdatedAt = f.Clock.NowISO()
	return f.save(kindRollout, r.ID, *r)
}

// ListRollouts returns the rollouts of a domain, oldest first.
func (f *Factory) ListRollouts(domainID string) ([]Rollout, error) {
	rows, err := f.findDomain(kindRollout, domainID)
	if err != nil {
		return nil, err
	}
	out := []Rollout{}
	for _, raw := range rows {
		r, err := decode[Rollout](raw)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

// AdvanceRollouts moves every rollout on as far as it can go without a person.
func (f *Factory) AdvanceRollouts(ctx context.Context) error {
	all, err := f.ListRollouts("")
	if err != nil {
		return err
	}
	var failed []error
	for _, r := range all {
		scoped := f
		if r.TenantID != "" {
			scoped = f.WithTenant(store.WithTenant(ctx, r.TenantID))
		}
		if err := scoped.advanceRollout(ctx, r); err != nil {
			slog.Warn("rollout did not advance", "rollout", r.ID, "err", err)
			failed = append(failed, err)
		}
	}
	return errors.Join(failed...)
}

func (f *Factory) advanceRollout(ctx context.Context, r Rollout) error {
	var err error
	switch r.Status {
	case rollout.Proposed:
		_, err = f.StartRollout(ctx, r.ID, "")
	case rollout.Canary, rollout.Full:
		if r.Input.Source == "" {
			return nil
		}
		got := sourceLookup(f.sourceFor(r.DomainID), source.Request{Fact: r.Input.Source})
		if got.Status != model.EvidencePresent || got.Truncated {
			return fmt.Errorf("the source %s did not give all its rows: %s", r.Input.Source, got.Status)
		}
		_, err = f.observeRollout(ctx, r.ID, rowsFromValue(got.Value), r.Input.Source)
	case rollout.Unknown:
		_, err = f.onRollout(r.ID, func(r *Rollout) error {
			stage := &r.Stages[len(r.Stages)-1]
			if _, err := f.Settle(stage.ActionID, nil); err != nil {
				return err
			}
			return f.settleStage(r, stage)
		})
	case rollout.UndoFailed:
		_, err = f.onRollout(r.ID, func(r *Rollout) error {
			reason, _, _ := strings.Cut(r.Reason, "; the undo failed")
			f.undoStages(r, rollout.RolledBack, reason)
			return nil
		})
	}
	return err
}
