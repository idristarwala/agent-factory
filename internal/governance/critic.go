package governance

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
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

func (s *Service) ClassifyActionRisk(d model.Domain, action model.Action, content map[string]any, toolName string) (costly, irreversible bool, trigger string) {
	cfg := normalizeCritic(d.Critic)
	verbs := cfg.IrreversibleVerbs
	if len(d.Critic.IrreversibleVerbs) > 0 {
		verbs = d.Critic.IrreversibleVerbs
	}
	if action.Reversibility == model.Irreversible || actionLooksDestructive(d, action, content) || matchesDestructive(toolName, verbs) {
		irreversible = true
	}
	cost := actionCostUSD(content)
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

func (s *Service) criticContext(c model.Case, action model.Action, content map[string]any, toolName, plan string) model.CriticContext {
	refs := []string{}
	if c.SnapshotID != "" {
		if facts, err := s.snapshotFacts(obs.Detach(s.callContext(c.ID)), c.SnapshotID); err == nil {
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
func (s *Service) SetCriticFixture(fixture *model.CriticFixture) {
	s.Host.LockCritic()
	defer s.Host.UnlockCritic()
	s.Host.SetCriticFixture(fixture)
}

// LastCriticContext returns the isolated context last given to the critic.
func (s *Service) LastCriticInput() model.CriticContext {
	s.Host.LockCritic()
	defer s.Host.UnlockCritic()
	return s.Host.LastCriticContext()
}

const (
	criticSourceModel      = "model"
	criticSourceFixture    = "fixture"
	criticSourceOffline    = "offline"
	criticSourceFailClosed = "fail_closed"
)

// criticFinding is what one critic run produced. A problem means the critic gave
// no usable answer, so the action must not go ahead on its account.
type criticFinding struct {
	objections []model.CriticObjection
	source     string
	model      string
	problem    string
}

func (s *Service) runCritic(c model.Case, d model.Domain, ctx model.CriticContext) criticFinding {
	s.Host.LockCritic()
	s.Host.SetLastCriticContext(ctx)
	fixture := s.Host.CriticFixture()
	s.Host.UnlockCritic()
	if fixture != nil {
		return criticFinding{objections: append([]model.CriticObjection{}, fixture.Objections...), source: criticSourceFixture}
	}
	provider, problem := s.criticProvider(d)
	if problem != "" {
		return criticFinding{source: criticSourceFailClosed, problem: problem}
	}
	if provider == nil {
		// Nothing can argue offline, so the review records only the standing doubt.
		return criticFinding{source: criticSourceOffline, objections: []model.CriticObjection{{
			ID: "obj-guess", Label: model.CriticLabelGuess, Guess: true,
			Claim:  "No model was available to review this action, which may be irreversible or more costly than the plan states.",
			Damage: 1,
		}}}
	}
	finding := s.askCritic(c, d, provider, ctx)
	finding.model = providers.ModelOf(provider)
	return finding
}

// criticProvider picks the arbiter's model, or the factory's own model when the
// arbiter has none. It returns nil only when the whole factory is offline.
func (s *Service) criticProvider(d model.Domain) (providers.Provider, string) {
	provider, problem := s.destructiveArbiterProvider(d)
	if problem != "" {
		return nil, "critic has no usable model: " + problem
	}
	for _, p := range []providers.Provider{provider, s.Host.Provider()} {
		if p != nil && p.Name() != "" && p.Name() != "offline" && p.Name() != "invalid" {
			return p, ""
		}
	}
	if provider != nil && provider.Name() == "invalid" {
		return nil, "critic has no usable model"
	}
	return nil, ""
}

// askCritic runs one isolated model call. The request holds the critic context
// and the evidence its references name, and nothing of the worker's conversation.
func (s *Service) askCritic(c model.Case, d model.Domain, provider providers.Provider, in model.CriticContext) criticFinding {
	failed := func(problem string) criticFinding {
		return criticFinding{source: criticSourceFailClosed, problem: problem}
	}
	facts, err := s.caseFacts(c)
	if err != nil {
		return failed("critic evidence could not be loaded")
	}
	reserve := first0(d.UnitCosts["critic"], d.UnitCosts["arbiter"], d.UnitCosts["propose"], 0.01)
	reservation, err := s.ReserveBudget(d.ID, reserve)
	if err != nil {
		return failed("critic budget is exhausted")
	}
	callCtx, cancel := context.WithTimeout(s.callContext(c.ID), s.arbiterTimeout())
	defer cancel()
	callCtx = providers.WithCacheIdentity(callCtx, providers.CacheIdentity{RunID: c.ID, Role: "critic", Model: providers.ModelOf(provider)})
	resp, callErr := provider.Complete(callCtx, providers.Request{
		Purpose:      providers.PurposeActionCritic,
		Instructions: criticInstructions,
		Snapshot: asMap(redact.Value(map[string]any{
			"plan": in.Plan, "proposed_action": in.ProposedAction, "evidence_refs": in.EvidenceRefs, "evidence": factDocs(facts),
		})),
		JSONSchema: criticSchema(), JSONSchemaName: "agent_factory_action_critic",
	})
	s.recordModelCall(d.ID, "critic", provider, resp)
	_ = s.settleArbiterCall(d, provider, reservation, reserve, resp.Usage, callErr != nil || resp.Failed)
	switch {
	case callErr != nil:
		return failed("critic model error: " + callErr.Error())
	case resp.Failed:
		return failed("critic model failed: " + first(resp.FailureReason, "no reason given"))
	case resp.Truncated:
		return failed("critic answer was cut off")
	}
	objections, ok := parseCriticObjections(strictArbiterJSON(resp))
	if !ok {
		return failed("critic answer was unreadable")
	}
	return criticFinding{objections: objections, source: criticSourceModel}
}

func first0(values ...float64) float64 {
	for _, v := range values {
		if v != 0 {
			return v
		}
	}
	return 0
}

const criticInstructions = `You are a critic who sees this action for the first time. Argue against it. You receive the plan, the proposed action and the evidence, and nothing about how the plan was made. Return one JSON object with the key objections: a list, empty when nothing in the evidence speaks against the action. Each objection has these keys.
label: "fact" when a piece of evidence shows that the action is wrong, unsafe or based on a mistake. "guess" for any concern the evidence does not show.
claim: one plain sentence that says what is wrong. Evidence that merely exists, or that supports the action, is not an objection.
source_id: for a fact, the id of the one piece of evidence that shows it. Empty for a guess. Missing evidence can be cited too; its value is then its status.
quote: for a fact, the exact value you read there, or the exact part of it that matters, copied without changes. Empty for a guess.
damage: 0 to 10, how bad the result would be if the action went ahead.`

func criticSchema() map[string]any {
	text := map[string]any{"type": "string"}
	return map[string]any{
		"type": "object", "additionalProperties": false, "required": []any{"objections"},
		"properties": map[string]any{"objections": map[string]any{"type": "array", "items": map[string]any{
			"type": "object", "additionalProperties": false,
			"required": []any{"label", "claim", "source_id", "quote", "damage"},
			"properties": map[string]any{
				"label": map[string]any{"type": "string", "enum": []any{model.CriticLabelFact, model.CriticLabelGuess}},
				"claim": text, "source_id": text, "quote": text, "damage": map[string]any{"type": "number"},
			},
		}}},
	}
}

// parseCriticObjections reads the critic's answer. One malformed objection makes
// the whole answer unreadable, because skipping it could hide a real one.
func parseCriticObjections(parsed map[string]any) ([]model.CriticObjection, bool) {
	rows, ok := parsed["objections"].([]any)
	if !ok {
		return nil, false
	}
	out := make([]model.CriticObjection, 0, len(rows))
	for i, raw := range rows {
		row, _ := raw.(map[string]any)
		claim, _ := row["claim"].(string)
		label, _ := row["label"].(string)
		label = strings.ToLower(strings.TrimSpace(label))
		if strings.TrimSpace(claim) == "" || label != model.CriticLabelFact && label != model.CriticLabelGuess {
			return nil, false
		}
		damage, _ := numericConfidence(row["damage"])
		obj := model.CriticObjection{ID: fmt.Sprintf("obj-%d", i+1), Claim: strings.TrimSpace(claim), Label: label, Damage: damage}
		if label == model.CriticLabelFact {
			ref, _ := row["source_id"].(string)
			ref = strings.TrimPrefix(strings.TrimSpace(ref), "record:")
			if ref != "" {
				obj.Source = &model.CriticSource{Kind: "record", Ref: ref}
			}
			obj.Quote = row["quote"]
		}
		out = append(out, obj)
	}
	return out, true
}

func (s *Service) normalizeObjections(c model.Case, objections []model.CriticObjection) []model.CriticObjection {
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
		if obj.Source == nil || strings.TrimSpace(obj.Source.Kind) == "" || strings.TrimSpace(obj.Source.Ref) == "" || !s.sourceResolves(c, *obj.Source) {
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

func (s *Service) sourceResolves(c model.Case, src model.CriticSource) bool {
	kind := strings.ToLower(strings.TrimSpace(src.Kind))
	ref := strings.TrimSpace(src.Ref)
	switch kind {
	case "record":
		if raw, err := s.store().Get("evidence", ref); err == nil && raw != nil {
			return true
		}
		if raw, err := s.store().Get("case", ref); err == nil && raw != nil {
			return true
		}
		if c.SnapshotID != "" {
			if facts, err := s.snapshotFacts(obs.Detach(s.callContext(c.ID)), c.SnapshotID); err == nil {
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
			if facts, err := s.snapshotFacts(obs.Detach(s.callContext(c.ID)), c.SnapshotID); err == nil {
				for _, fact := range facts {
					if fact.ID == ref || fact.Name == ref {
						return true
					}
				}
			}
		}
		return false
	case "event":
		events, err := s.store().Events()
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

// factsByDamage lists the sourced objections, the most damaging first.
func factsByDamage(objections []model.CriticObjection) []*model.CriticObjection {
	var out []*model.CriticObjection
	for i := range objections {
		if objections[i].Label == model.CriticLabelFact {
			out = append(out, &objections[i])
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Damage > out[j].Damage })
	return out
}

// verifyFact checks that the cited source holds what the critic says it read
// there. The quote is compared with the recorded value. An objection without a
// quote has to state the value itself as its claim.
func (s *Service) verifyFact(c model.Case, fact model.CriticObjection) (bool, string) {
	if fact.Source == nil {
		return false, "fact has no source"
	}
	if !s.sourceResolves(c, *fact.Source) {
		return false, "cited source could not be resolved"
	}
	quote := fact.Quote
	if quote == nil || strings.TrimSpace(fmt.Sprint(quote)) == "" {
		quote = fact.Claim
	}
	ref := strings.TrimSpace(fact.Source.Ref)
	recorded, found := s.citedValues(c, strings.ToLower(strings.TrimSpace(fact.Source.Kind)), ref)
	if !found {
		return false, "cited source holds no value to check"
	}
	for _, value := range recorded {
		if holdsQuote(value, quote, 0) {
			return true, "source holds the quoted value"
		}
	}
	return false, "source does not hold the quoted value"
}

// citedValues returns what is recorded at a source.
func (s *Service) citedValues(c model.Case, kind, ref string) ([]any, bool) {
	var out []any
	switch kind {
	case "record", "document":
		facts, err := s.caseFacts(c)
		if err != nil {
			return nil, false
		}
		for _, item := range facts {
			if item.ID != ref && item.Name != ref {
				continue
			}
			if item.Status == model.EvidencePresent || item.Status == "" {
				out = append(out, item.Value)
			} else {
				// Missing evidence has no value, so its state is what can be quoted.
				out = append(out, string(item.Status))
			}
		}
		if len(out) > 0 || kind == "document" {
			return out, len(out) > 0
		}
		for _, table := range []string{"evidence", "case"} {
			if raw, err := s.store().Get(table, ref); err == nil && raw != nil {
				return []any{raw}, true
			}
		}
	case "event":
		events, err := s.store().Events()
		if err != nil {
			return nil, false
		}
		for _, ev := range events {
			if fmt.Sprint(ev.Seq) == ref || ev.Kind == ref || ev.Body != nil && fmt.Sprint(ev.Body["id"]) == ref {
				out = append(out, ev.Body)
			}
		}
	case "tool_result":
		for _, trace := range c.ToolTraces {
			if trace.ToolCallID == ref || trace.ToolName == ref {
				out = append(out, trace.Result)
			}
		}
	}
	return out, len(out) > 0
}

const (
	maxQuoteDepth   = 12
	minQuoteExcerpt = 8
)

// holdsQuote reports whether quote equals the recorded value, one of the values
// inside it, or a whole-word excerpt of a longer text.
func holdsQuote(recorded, quote any, depth int) bool {
	if recorded == nil || depth > maxQuoteDepth {
		return false
	}
	if a, err := canonical.Hash(recorded); err == nil {
		if b, err := canonical.Hash(quote); err == nil && a == b {
			return true
		}
	}
	switch t := redact.Value(recorded).(type) {
	case map[string]any:
		for _, item := range t {
			if holdsQuote(item, quote, depth+1) {
				return true
			}
		}
		return false
	case []any:
		for _, item := range t {
			if holdsQuote(item, quote, depth+1) {
				return true
			}
		}
		return false
	default:
		return sameText(fmt.Sprint(t), fmt.Sprint(quote))
	}
}

func sameText(recorded, quote string) bool {
	recorded = strings.ToLower(strings.Join(strings.Fields(recorded), " "))
	quote = strings.ToLower(strings.Trim(strings.Join(strings.Fields(quote), " "), `"'`))
	if quote == "" {
		return false
	}
	if recorded == quote {
		return true
	}
	a, errA := strconv.ParseFloat(recorded, 64)
	b, errB := strconv.ParseFloat(quote, 64)
	if errA == nil && errB == nil {
		return a == b
	}
	if len(quote) < minQuoteExcerpt {
		return false
	}
	for from := 0; ; {
		at := strings.Index(recorded[from:], quote)
		if at < 0 {
			return false
		}
		at += from
		if wordEdge(recorded, at) && wordEdge(recorded, at+len(quote)) {
			return true
		}
		from = at + 1
	}
}

// wordEdge reports whether position i does not fall inside a word.
func wordEdge(s string, i int) bool {
	if i <= 0 || i >= len(s) {
		return true
	}
	before, _ := utf8.DecodeLastRuneInString(s[:i])
	after, _ := utf8.DecodeRuneInString(s[i:])
	inWord := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
	return !inWord(before) || !inWord(after)
}

func (s *Service) caseFacts(c model.Case) ([]model.Evidence, error) {
	if c.SnapshotID == "" {
		return nil, nil
	}
	return s.snapshotFacts(obs.Detach(s.callContext(c.ID)), c.SnapshotID)
}

// ReviewProposedAction runs the fresh-context critic when the action is costly or irreversible.
func (s *Service) reviewProposedAction(c model.Case, d model.Domain, action model.Action, content map[string]any, toolName, plan string) (model.CriticReview, error) {
	_, _, trigger := s.ClassifyActionRisk(d, action, content, toolName)
	review := model.CriticReview{
		ID: ids.New("crit"), CaseID: c.ID, DomainID: d.ID, ActionID: action.ID, ToolName: toolName,
		Trigger: trigger, GovernanceMode: DomainGovernanceMode(d), CreatedAt: s.clock().NowISO(),
		Decision: model.CriticDecisionAllow, VerificationOK: true,
	}
	if trigger == "" && !actionCriticEnabled(d) {
		return review, nil
	}
	if trigger == "" {
		return review, nil
	}
	ctx := s.criticContext(c, action, content, toolName, plan)
	review.Context = ctx
	hash, err := criticActionHash(action, content, toolName)
	if err != nil {
		return review, err
	}
	review.ActionHash = hash
	finding := s.runCritic(c, d, ctx)
	review.Source, review.Model = finding.source, finding.model
	review.Objections = s.normalizeObjections(c, finding.objections)
	if finding.problem != "" {
		review.VerificationOK = false
		review.VerificationDetail = finding.problem
		review.Decision = s.criticFailureDecision(d)
	}
	for _, fact := range factsByDamage(review.Objections) {
		verified, detail := s.verifyFact(c, *fact)
		fact.Verified = &verified
		if verified || review.MostDamagingFact == nil {
			review.MostDamagingFact = fact
			review.VerificationDetail = detail
		}
		if verified {
			review.StandingObjection = true
			review.Decision = s.criticFailureDecision(d)
			break
		}
	}
	if err := s.store().PutCriticReview(review); err != nil {
		return review, err
	}
	s.event("critic_review", map[string]any{
		"id": review.ID, "case_id": c.ID, "action_id": action.ID, "tool_name": toolName,
		"trigger": trigger, "source": review.Source, "model": review.Model, "action_hash": review.ActionHash,
		"verification_detail": review.VerificationDetail, "decision": review.Decision, "verification_ok": review.VerificationOK,
		"standing_objection": review.StandingObjection, "objections": review.Objections,
		"governance_mode": review.GovernanceMode,
	})
	_ = s.postCriticChallenge(c, review)
	return review, nil
}

// criticActionHash identifies the exact action a critic looked at.
func criticActionHash(action model.Action, content map[string]any, toolName string) (string, error) {
	return canonical.Hash(map[string]any{
		"target": action.Target, "tool": toolName, "content": content, "reversibility": string(action.Reversibility),
	})
}

func (s *Service) criticFailureDecision(d model.Domain) string {
	switch DomainGovernanceMode(d) {
	case model.GovernanceAutonomous:
		return model.CriticDecisionBlock
	default:
		return model.CriticDecisionApprove
	}
}

func (s *Service) postCriticChallenge(c model.Case, review model.CriticReview) error {
	if len(review.Objections) == 0 {
		return nil
	}
	body := "fresh-context critic: "
	parts := make([]string, 0, len(review.Objections))
	for _, obj := range review.Objections {
		parts = append(parts, obj.Label+": "+obj.Claim)
	}
	body += strings.Join(parts, "; ")
	actor := s.criticBoardActor(c.DomainID)
	if actor == "" {
		return nil
	}
	return s.Host.PostCriticChallenge(c.ID, actor, body)
}

func (s *Service) criticBoardActor(domainID string) string {
	d, err := s.getDomain(domainID)
	if err != nil {
		return ""
	}
	for id, person := range s.Host.People() {
		if hasAuthority(person, d, "decide") || contains(person.Authorities, "owner") || contains(person.Authorities, "policy") {
			return id
		}
	}
	return ""
}

func (s *Service) applyCriticReview(c model.Case, d model.Domain, review model.CriticReview) error {
	if review.Decision == model.CriticDecisionAllow || review.Approved {
		return nil
	}
	if review.Decision == model.CriticDecisionApprove {
		return errNeedsApproval
	}
	if DomainGovernanceMode(d) == model.GovernanceAutonomous {
		s.event("arbiter_deferred_decision", map[string]any{
			"case_id": c.ID, "critic_id": review.ID, "approved": false, "governance_mode": model.GovernanceAutonomous, "actor_id": "arbiter",
		})
		if review.Source == criticSourceFailClosed {
			return fmt.Errorf("fresh-context critic could not review the action: %s", review.VerificationDetail)
		}
		return fmt.Errorf("fresh-context critic blocked the action")
	}
	return errNeedsApproval
}

// CaseForCritic loads a case for the critic HTTP surface.
func (s *Service) CaseForCritic(id string) (model.Case, error) { return s.getCase(id) }

// DomainForCritic loads a domain for the critic HTTP surface.
func (s *Service) DomainForCritic(id string) (model.Domain, error) { return s.getDomain(id) }

// ActionForCritic loads an action for the critic HTTP surface.
func (s *Service) ActionForCritic(id string) (model.Action, error) { return s.getAction(id) }

// ListCriticReviews lists persisted critic reviews.
func (s *Service) ListCriticReviews(caseID string) ([]model.CriticReview, error) {
	return s.store().ListCriticReviews(caseID)
}

// GetCriticReview loads one critic review.
func (s *Service) GetCriticReview(id string) (model.CriticReview, error) {
	got, err := s.store().GetCriticReview(id)
	if err != nil {
		return model.CriticReview{}, err
	}
	if got == nil {
		return model.CriticReview{}, s.refuse("Critic", "unknown critic review "+id)
	}
	return *got, nil
}

// ApproveCriticReview records a reviewer approval so a routed action may proceed.
func (s *Service) approveCriticReview(id, actorID string) (model.CriticReview, error) {
	if err := s.RequireDecideAuthority(actorID, "Critic"); err != nil {
		return model.CriticReview{}, err
	}
	review, err := s.GetCriticReview(id)
	if err != nil {
		return review, err
	}
	review.Approved = true
	review.ApprovedBy = actorID
	review.Decision = model.CriticDecisionAllow
	if err := s.store().PutCriticReview(review); err != nil {
		return review, err
	}
	s.event("critic_approved", map[string]any{"id": review.ID, "actor_id": actorID, "case_id": review.CaseID})
	return review, nil
}

// latestApprovedCritic reports whether the last review of exactly this action let
// it through. A review of the same tool with other arguments does not count.
func (s *Service) latestApprovedCritic(caseID, actionID, toolName, actionHash string) bool {
	rows, err := s.store().ListCriticReviews(caseID)
	if err != nil {
		return false
	}
	for i := len(rows) - 1; i >= 0; i-- {
		row := rows[i]
		if actionHash == "" || row.ActionHash != actionHash {
			continue
		}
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

func (s *Service) GateCriticForExecute(c model.Case, d model.Domain, action model.Action, content map[string]any) error {
	hash, err := criticActionHash(action, content, "")
	if err != nil {
		return err
	}
	if s.latestApprovedCritic(c.ID, action.ID, "", hash) {
		return nil
	}
	review, err := s.ReviewProposedAction(c, d, action, content, "", "")
	if err != nil {
		return err
	}
	if review.Trigger == "" {
		return nil
	}
	if err := s.applyCriticReview(c, d, review); err != nil {
		if err == errNeedsApproval {
			return s.refuse("Execute", "fresh-context critic routed this action for approval")
		}
		return s.refuse("Execute", err.Error())
	}
	return nil
}

func (s *Service) GateCriticForTool(c model.Case, d model.Domain, toolName string, args map[string]any) (map[string]any, error) {
	action := model.Action{ID: "", CaseID: c.ID, DomainID: d.ID, Target: toolName, Content: args}
	if toolLooksDestructive(d, toolName, args) {
		action.Reversibility = model.Irreversible
	}
	hash, err := criticActionHash(action, args, toolName)
	if err != nil {
		return nil, err
	}
	if s.latestApprovedCritic(c.ID, "", toolName, hash) {
		return nil, nil
	}
	review, err := s.ReviewProposedAction(c, d, action, args, toolName, "dispatch tool "+toolName)
	if err != nil {
		return nil, err
	}
	if review.Trigger == "" {
		return nil, nil
	}
	if err := s.applyCriticReview(c, d, review); err != nil {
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
