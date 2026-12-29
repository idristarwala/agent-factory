package engine

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

func normalizeCritic(cfg model.CriticConfig) model.CriticConfig {
	if len(cfg.IrreversibleVerbs) == 0 {
		cfg.IrreversibleVerbs = []string{"send", "pay", "delete", "publish", "overwrite"}
	}
	return cfg
}

func actionCriticEnabled(d model.Domain) bool {
	return d.Critic.Enabled || d.Critic.CostThresholdUSD > 0
}

func (f *Factory) classifyActionRisk(d model.Domain, action model.Action, content map[string]any, toolName string) (costly, irreversible bool, trigger string) {
	cfg := normalizeCritic(d.Critic)
	verbs := cfg.IrreversibleVerbs
	if len(d.Critic.IrreversibleVerbs) > 0 {
		verbs = d.Critic.IrreversibleVerbs
	}
	if action.Reversibility == model.Irreversible || actionLooksDestructive(d, action, content) || matchesDestructive(toolName, verbs) {
		irreversible = true
	}
	cost := actionCostUSD(action, content)
	if cfg.CostThresholdUSD > 0 && cost > cfg.CostThresholdUSD {
		costly = true
	}
	switch {
	case costly && irreversible:
		trigger = "costly_irreversible"
	case costly:
		trigger = "costly"
	case irreversible:
		trigger = "irreversible"
	}
	return costly, irreversible, trigger
}

func (f *Factory) criticContext(c model.Case, action model.Action, content map[string]any, toolName, plan string) model.CriticContext {
	refs := []string{}
	if c.SnapshotID != "" {
		if facts, err := f.snapshotFacts(liveContext(), c.SnapshotID); err == nil {
			for _, fact := range facts {
				refs = append(refs, "record:"+fact.ID)
			}
		}
	}
	if plan == "" {
		plan = "execute proposed action"
	}
	proposed := map[string]any{"target": action.Target, "content": content, "reversibility": action.Reversibility, "tool": toolName}
	return model.CriticContext{
		Plan: plan, ProposedAction: proposed, EvidenceRefs: refs, CaseID: c.ID, ActionID: action.ID, ToolName: toolName,
	}
}

// SetCriticFixture injects a deterministic critic for offline tests.
func (f *Factory) SetCriticFixture(fixture *model.CriticFixture) {
	if f.criticMu != nil {
		f.criticMu.Lock()
		defer f.criticMu.Unlock()
	}
	f.CriticFixture = fixture
}

// LastCriticContext returns the isolated context last given to the critic.
func (f *Factory) LastCriticInput() model.CriticContext {
	if f.criticMu != nil {
		f.criticMu.Lock()
		defer f.criticMu.Unlock()
	}
	return f.lastCriticContext
}

func (f *Factory) runCritic(ctx model.CriticContext) []model.CriticObjection {
	var fixture *model.CriticFixture
	if f.criticMu != nil {
		f.criticMu.Lock()
		f.lastCriticContext = ctx
		fixture = f.CriticFixture
		f.criticMu.Unlock()
	} else {
		f.lastCriticContext = ctx
		fixture = f.CriticFixture
	}
	if fixture != nil {
		return append([]model.CriticObjection{}, fixture.Objections...)
	}
	return f.defaultCriticObjections(ctx)
}

// defaultCriticObjections argues against the plan from evidence references only.
// It does not receive the planner conversation.
func (f *Factory) defaultCriticObjections(ctx model.CriticContext) []model.CriticObjection {
	out := []model.CriticObjection{{
		ID: "obj-guess", Label: model.CriticLabelGuess, Guess: true,
		Claim:  "The proposed action may be irreversible or more costly than the plan states.",
		Damage: 1,
	}}
	for _, ref := range ctx.EvidenceRefs {
		ref = strings.TrimSpace(strings.TrimPrefix(ref, "record:"))
		if ref == "" {
			continue
		}
		out = append(out, model.CriticObjection{
			ID: "obj-" + ref, Label: model.CriticLabelFact, Damage: 2,
			Claim:  "Evidence " + ref + " should be checked before this action proceeds.",
			Source: &model.CriticSource{Kind: "record", Ref: ref},
		})
		break
	}
	return out
}

func (f *Factory) normalizeObjections(c model.Case, objections []model.CriticObjection) []model.CriticObjection {
	out := make([]model.CriticObjection, 0, len(objections))
	for i, obj := range objections {
		if obj.ID == "" {
			obj.ID = fmt.Sprintf("obj-%d", i+1)
		}
		label := strings.ToLower(strings.TrimSpace(obj.Label))
		if label != model.CriticLabelFact {
			obj.Label = model.CriticLabelGuess
			obj.Guess = true
			obj.Source = nil
			out = append(out, obj)
			continue
		}
		if obj.Source == nil || strings.TrimSpace(obj.Source.Kind) == "" || strings.TrimSpace(obj.Source.Ref) == "" || !f.sourceResolves(c, *obj.Source) {
			obj.Label = model.CriticLabelGuess
			obj.Guess = true
			out = append(out, obj)
			continue
		}
		obj.Label = model.CriticLabelFact
		obj.Guess = false
		out = append(out, obj)
	}
	return out
}

func (f *Factory) sourceResolves(c model.Case, src model.CriticSource) bool {
	kind := strings.ToLower(strings.TrimSpace(src.Kind))
	ref := strings.TrimSpace(src.Ref)
	switch kind {
	case "record":
		if raw, err := f.Store.Get("evidence", ref); err == nil && raw != nil {
			return true
		}
		if raw, err := f.Store.Get("case", ref); err == nil && raw != nil {
			return true
		}
		if c.SnapshotID != "" {
			if facts, err := f.snapshotFacts(liveContext(), c.SnapshotID); err == nil {
				for _, fact := range facts {
					if fact.ID == ref || fact.Name == ref {
						return true
					}
				}
			}
		}
		return false
	case "document":
		if c.SnapshotID != "" {
			if facts, err := f.snapshotFacts(liveContext(), c.SnapshotID); err == nil {
				for _, fact := range facts {
					if fact.ID == ref || fact.Name == ref {
						return true
					}
				}
			}
		}
		return false
	case "event":
		events, err := f.Store.Events()
		if err != nil {
			return false
		}
		for _, ev := range events {
			if fmt.Sprint(ev.Seq) == ref || ev.Kind == ref {
				return true
			}
			if ev.Body != nil && fmt.Sprint(ev.Body["id"]) == ref {
				return true
			}
		}
		return false
	case "tool_result":
		for _, trace := range c.ToolTraces {
			if trace.ToolCallID == ref || trace.ToolName == ref {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func (f *Factory) mostDamagingFact(objections []model.CriticObjection) *model.CriticObjection {
	var best *model.CriticObjection
	for i := range objections {
		obj := objections[i]
		if obj.Label != model.CriticLabelFact {
			continue
		}
		if best == nil || obj.Damage > best.Damage {
			copy := obj
			best = &copy
		}
	}
	return best
}

func (f *Factory) verifyFact(c model.Case, fact model.CriticObjection) (bool, string) {
	if fact.Source == nil {
		return false, "fact has no source"
	}
	if !f.sourceResolves(c, *fact.Source) {
		return false, "cited source could not be resolved"
	}
	kind := strings.ToLower(fact.Source.Kind)
	ref := fact.Source.Ref
	claim := strings.ToLower(strings.TrimSpace(fact.Claim))
	switch kind {
	case "record", "document":
		if facts, err := f.caseFacts(c); err == nil {
			for _, item := range facts {
				if item.ID != ref && item.Name != ref {
					continue
				}
				blob := strings.ToLower(fmt.Sprint(item.Value) + " " + item.Name + " " + string(item.Status))
				if claim == "" || strings.Contains(blob, claim) || strings.Contains(claim, strings.ToLower(fmt.Sprint(item.Value))) {
					return true, "source supports the claim"
				}
				return false, "source contradicts the claim"
			}
		}
		return true, "source resolved"
	case "event":
		return true, "event source resolved"
	case "tool_result":
		for _, trace := range c.ToolTraces {
			if trace.ToolCallID == ref || trace.ToolName == ref {
				blob := strings.ToLower(fmt.Sprint(trace.Result))
				if claim == "" || strings.Contains(blob, claim) {
					return true, "tool result supports the claim"
				}
				return false, "tool result contradicts the claim"
			}
		}
	}
	return false, "verification failed"
}

func (f *Factory) caseFacts(c model.Case) ([]model.Evidence, error) {
	if c.SnapshotID == "" {
		return nil, nil
	}
	return f.snapshotFacts(liveContext(), c.SnapshotID)
}

// ReviewProposedAction runs the fresh-context critic when the action is costly or irreversible.
func (f *Factory) ReviewProposedAction(c model.Case, d model.Domain, action model.Action, content map[string]any, toolName, plan string) (model.CriticReview, error) {
	_, _, trigger := f.classifyActionRisk(d, action, content, toolName)
	review := model.CriticReview{
		ID: ids.New("crit"), CaseID: c.ID, DomainID: d.ID, ActionID: action.ID, ToolName: toolName,
		Trigger: trigger, GovernanceMode: domainGovernanceMode(d), CreatedAt: f.Clock.NowISO(),
		Decision: model.CriticDecisionAllow, VerificationOK: true,
	}
	if trigger == "" && !actionCriticEnabled(d) {
		return review, nil
	}
	if trigger == "" {
		return review, nil
	}
	ctx := f.criticContext(c, action, content, toolName, plan)
	review.Context = ctx
	raw := f.runCritic(ctx)
	review.Objections = f.normalizeObjections(c, raw)
	if fact := f.mostDamagingFact(review.Objections); fact != nil {
		supported, detail := f.verifyFact(c, *fact)
		resolved := f.sourceResolves(c, derefSource(fact.Source))
		verified := supported
		fact.Verified = &verified
		review.MostDamagingFact = fact
		review.VerificationDetail = detail
		if !resolved {
			review.VerificationOK = false
			review.StandingObjection = false
			review.Decision = f.criticFailureDecision(d)
		} else if supported {
			review.VerificationOK = true
			review.StandingObjection = true
			review.Decision = f.criticFailureDecision(d)
		} else {
			review.VerificationOK = true
			review.StandingObjection = false
			review.Decision = model.CriticDecisionAllow
		}
	}
	if err := f.Store.PutCriticReview(review); err != nil {
		return review, err
	}
	f.event("critic_review", map[string]any{
		"id": review.ID, "case_id": c.ID, "action_id": action.ID, "tool_name": toolName,
		"trigger": trigger, "decision": review.Decision, "verification_ok": review.VerificationOK,
		"standing_objection": review.StandingObjection, "objections": review.Objections,
		"governance_mode": review.GovernanceMode,
	})
	_ = f.postCriticChallenge(c, review)
	return review, nil
}

func derefSource(src *model.CriticSource) model.CriticSource {
	if src == nil {
		return model.CriticSource{}
	}
	return *src
}

func (f *Factory) criticFailureDecision(d model.Domain) string {
	switch domainGovernanceMode(d) {
	case model.GovernanceAutonomous:
		return model.CriticDecisionBlock
	default:
		return model.CriticDecisionApprove
	}
}

func (f *Factory) postCriticChallenge(c model.Case, review model.CriticReview) error {
	if len(review.Objections) == 0 {
		return nil
	}
	body := "fresh-context critic: "
	parts := make([]string, 0, len(review.Objections))
	for _, obj := range review.Objections {
		parts = append(parts, obj.Label+": "+obj.Claim)
	}
	body += strings.Join(parts, "; ")
	actor := f.criticBoardActor(c.DomainID)
	if actor == "" {
		return nil
	}
	_, err := f.PostBoardMessage(c.ID, BoardPostInput{ActorID: actor, AuthorRole: "critic", Kind: "challenge", Body: body})
	return err
}

func (f *Factory) criticBoardActor(domainID string) string {
	d, err := f.getDomain(domainID)
	if err != nil {
		return ""
	}
	for id, person := range f.People {
		if hasAuthority(person, d, "decide") || contains(person.Authorities, "owner") || contains(person.Authorities, "policy") {
			return id
		}
	}
	return ""
}

func (f *Factory) applyCriticReview(c model.Case, d model.Domain, review model.CriticReview) error {
	if review.Decision == model.CriticDecisionAllow || review.Approved {
		return nil
	}
	if review.Decision == model.CriticDecisionApprove {
		return errNeedsApproval
	}
	if domainGovernanceMode(d) == model.GovernanceAutonomous {
		f.event("arbiter_deferred_decision", map[string]any{
			"case_id": c.ID, "critic_id": review.ID, "approved": false, "governance_mode": model.GovernanceAutonomous, "actor_id": "arbiter",
		})
		return fmt.Errorf("fresh-context critic blocked the action")
	}
	return errNeedsApproval
}

// CaseForCritic loads a case for the critic HTTP surface.
func (f *Factory) CaseForCritic(id string) (model.Case, error) { return f.getCase(id) }

// DomainForCritic loads a domain for the critic HTTP surface.
func (f *Factory) DomainForCritic(id string) (model.Domain, error) { return f.getDomain(id) }

// ActionForCritic loads an action for the critic HTTP surface.
func (f *Factory) ActionForCritic(id string) (model.Action, error) { return f.getAction(id) }

// ListCriticReviews lists persisted critic reviews.
func (f *Factory) ListCriticReviews(caseID string) ([]model.CriticReview, error) {
	return f.Store.ListCriticReviews(caseID)
}

// GetCriticReview loads one critic review.
func (f *Factory) GetCriticReview(id string) (model.CriticReview, error) {
	got, err := f.Store.GetCriticReview(id)
	if err != nil {
		return model.CriticReview{}, err
	}
	if got == nil {
		return model.CriticReview{}, f.refuse("Critic", "unknown critic review "+id)
	}
	return *got, nil
}

// ApproveCriticReview records a reviewer approval so a routed action may proceed.
func (f *Factory) ApproveCriticReview(id, actorID string) (model.CriticReview, error) {
	if err := f.requireDecideAuthority(actorID, "Critic"); err != nil {
		return model.CriticReview{}, err
	}
	review, err := f.GetCriticReview(id)
	if err != nil {
		return review, err
	}
	review.Approved = true
	review.ApprovedBy = actorID
	review.Decision = model.CriticDecisionAllow
	if err := f.Store.PutCriticReview(review); err != nil {
		return review, err
	}
	f.event("critic_approved", map[string]any{"id": review.ID, "actor_id": actorID, "case_id": review.CaseID})
	return review, nil
}

func (f *Factory) latestApprovedCritic(caseID, actionID, toolName string) bool {
	rows, err := f.Store.ListCriticReviews(caseID)
	if err != nil {
		return false
	}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if actionID != "" && row.ActionID != actionID {
			continue
		}
		if toolName != "" && row.ToolName != toolName {
			continue
		}
		return row.Approved || row.Decision == model.CriticDecisionAllow
	}
	return false
}

func (f *Factory) gateCriticForExecute(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	if f.latestApprovedCritic(c.ID, action.ID, "") {
		return nil
	}
	review, err := f.ReviewProposedAction(c, d, action, content, "", "")
	if err != nil {
		return err
	}
	if review.Trigger == "" {
		return nil
	}
	if err := f.applyCriticReview(c, d, review); err != nil {
		if err == errNeedsApproval {
			if f.latestApprovedCritic(c.ID, action.ID, "") && review.Approved {
				return nil
			}
			if review.Approved {
				return nil
			}
			return f.refuse("Execute", "fresh-context critic routed this action for approval")
		}
		return f.refuse("Execute", err.Error())
	}
	return nil
}

func (f *Factory) gateCriticForTool(c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	if f.latestApprovedCritic(c.ID, "", toolName) {
		return nil, nil
	}
	action := model.Action{ID: "", CaseID: c.ID, DomainID: d.ID, Target: toolName, Content: args}
	if toolLooksDestructive(d, toolName, args) {
		action.Reversibility = model.Irreversible
	}
	review, err := f.ReviewProposedAction(c, d, action, args, toolName, "dispatch tool "+toolName)
	if err != nil {
		return nil, err
	}
	if review.Trigger == "" {
		return nil, nil
	}
	if err := f.applyCriticReview(c, d, review); err != nil {
		if err == errNeedsApproval {
			return map[string]any{
				"deferred": true, "kind": model.DeferredKindHumanApproval,
				"reason": "fresh-context critic requires approval", "prompt": "Approve action after critic review?",
				"critic_id": review.ID,
			}, nil
		}
		return nil, err
	}
	return nil, nil
}
