package runtime

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func NormalizeArbiter(cfg model.ArbiterConfig) model.ArbiterConfig {
	if cfg.MaxContestRounds <= 0 {
		cfg.MaxContestRounds = 2
	}
	if cfg.MaxContestRounds > 4 {
		cfg.MaxContestRounds = 4
	}
	return cfg
}

func (r *Runner) ColdVerifierProvider(d model.Domain) providers.Provider {
	if r.host.ArbiterProvider() != nil {
		return r.host.ArbiterProvider()
	}
	cfg := d.Arbiter
	if cfg.Provider != "" || cfg.Model != "" {
		if p := providers.SelectNamed(cfg.Provider, cfg.Model, "", "", "arbiter"); p != nil {
			return p
		}
	}
	return r.host.ProviderFor(providers.RoleVerifier)
}

type coldVerifierResult struct {
	// Unreadable is true when the reply held no verdict and the default was used.
	Unreadable bool
	Verdict    string
	Claims     []model.ColdClaim
	Answer     any
	Notes      string
	Usage      providers.Usage
}

func (r *Runner) RunColdVerifier(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, lessons []string) (model.Proposal, error) {
	if !d.Arbiter.ColdVerifier {
		return prop, nil
	}
	cfg := NormalizeArbiter(d.Arbiter)
	for round := 1; round <= cfg.MaxContestRounds; round++ {
		result, err := r.InspectCold(c, d, prop, facts, req, round, lessons)
		if err != nil {
			return prop, err
		}
		prop.ColdVerifierRounds = round
		prop.ColdVerifierVerdict = result.Verdict
		prop.ColdVerifierClaims = result.Claims
		r.host.Event("cold_verifier_verdict", map[string]any{
			"case_id": c.ID, "proposal_id": prop.ID, "round": round, "verdict": result.Verdict,
			"claims": result.Claims, "provider": r.ColdVerifierProvider(d).Name(),
		})
		if result.Verdict == "confirm" {
			if prop.ID != "" {
				_ = r.host.Save("proposal", prop.ID, prop)
			}
			return prop, nil
		}
		if result.Verdict == "correct" && result.Answer != nil {
			prop.Answer = result.Answer
			if prop.ID != "" {
				_ = r.host.Save("proposal", prop.ID, prop)
			}
			return prop, nil
		}
		if round == cfg.MaxContestRounds {
			prop.ColdVerifierVerdict = "reject"
			prop.Flagged = true
			prop.FlagReason = first(result.Notes, "cold verifier rejected cited claims")
			if prop.ID != "" {
				_ = r.host.Save("proposal", prop.ID, prop)
			}
			return prop, nil
		}
		contested, contestErr := r.ContestColdVerifier(c, d, prop, facts, req, result)
		if contestErr != nil {
			return prop, contestErr
		}
		prop = contested
	}
	return prop, nil
}

func (r *Runner) inspectCold(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, round int, lessons []string) (coldVerifierResult, error) {
	provider := r.ColdVerifierProvider(d)
	if provider.Name() == "offline" {
		verdict := "confirm"
		if strings.EqualFold(d.Arbiter.OfflineVerdict, "reject") && round == 1 {
			verdict = "reject"
		} else if strings.EqualFold(d.Arbiter.OfflineVerdict, "correct") && round == 1 {
			verdict = "correct"
		}
		claims := make([]model.ColdClaim, 0, len(prop.CitedEvidence))
		for _, id := range prop.CitedEvidence {
			status := "confirmed"
			if verdict == "reject" {
				status = "rejected"
			}
			claims = append(claims, model.ColdClaim{ID: id, Status: status})
		}
		answer := prop.Answer
		if verdict == "correct" && len(d.AllowedAnswers) > 0 {
			answer = d.AllowedAnswers[0]
		}
		return coldVerifierResult{Verdict: verdict, Claims: claims, Answer: answer, Notes: "offline cold verifier", Usage: providers.Usage{TotalTokens: 4}}, nil
	}
	// Cold pass: raw evidence, active policy, and the proposed decision only.
	// Worker chain-of-thought, reasons, and tool-loop scratchpads stay out.
	coldReq := providers.Request{
		Purpose: "cold_verify",
		Instructions: r.host.WithRolePrompt(d.ID, "arbiter",
			"You are an independent cold skeptical verifier. You receive raw case evidence, active policy, and the proposed decision. You do not receive the worker chain-of-thought. Confirm, correct, or reject every cited claim. Return JSON with keys verdict (confirm, correct, or reject), claims (array of {id, status, note} covering every cited evidence id), corrected_answer, notes."),
		Snapshot: r.host.WithWebSources(c.ID, prop.CitedEvidence, map[string]any{
			"facts":           factDocs(facts),
			"policy":          d.Skill,
			"goal":            d.Goal,
			"allowed_answers": d.AllowedAnswers,
			"answer_fields":   answerFieldDocs(d),
			"proposed_answer": prop.Answer,
			"cited_evidence":  prop.CitedEvidence,
			"fields":          prop.Fields,
			"lessons":         append([]string{}, lessons...),
			"round":           round,
		}),
		Lessons:        append([]string{}, lessons...),
		AllowedAnswers: append([]string{}, d.AllowedAnswers...),
		AnswerFields:   answerFieldDocs(d),
	}
	_ = req
	resp, err := r.CompleteProvider(r.host.CallContext(c.ID), d, c.ID, provider, coldReq)
	r.host.RecordModelCall(d.ID, "arbiter", provider, resp)
	if err != nil {
		return coldVerifierResult{}, err
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	result := coldVerifierResult{Verdict: "confirm", Unreadable: true, Usage: resp.Usage, Answer: prop.Answer}
	if parsed != nil {
		if v := strings.ToLower(strings.TrimSpace(fmt.Sprint(parsed["verdict"]))); v == "reject" || v == "correct" || v == "confirm" {
			result.Verdict, result.Unreadable = v, false
		}
		result.Notes = fmt.Sprint(parsed["notes"])
		if parsed["corrected_answer"] != nil {
			result.Answer = parsed["corrected_answer"]
		}
		result.Claims = parseColdClaims(parsed["claims"])
	}
	if missing := missingColdClaims(prop.CitedEvidence, result.Claims); len(missing) > 0 {
		result.Verdict = "reject"
		result.Notes = first(result.Notes, "cold verifier did not judge every cited claim")
		for _, id := range missing {
			result.Claims = append(result.Claims, model.ColdClaim{ID: id, Status: "rejected", Note: "missing from verifier output"})
		}
	}
	return result, nil
}

func parseColdClaims(raw any) []model.ColdClaim {
	items, _ := raw.([]any)
	out := make([]model.ColdClaim, 0, len(items))
	for _, item := range items {
		m, _ := item.(map[string]any)
		if m == nil {
			continue
		}
		out = append(out, model.ColdClaim{
			ID: strings.TrimSpace(fmt.Sprint(m["id"])), Status: strings.ToLower(strings.TrimSpace(fmt.Sprint(m["status"]))),
			Note: strings.TrimSpace(fmt.Sprint(m["note"])),
		})
	}
	return out
}

func missingColdClaims(cited []string, claims []model.ColdClaim) []string {
	seen := map[string]bool{}
	for _, claim := range claims {
		seen[claim.ID] = true
	}
	var missing []string
	for _, id := range cited {
		if !seen[id] {
			missing = append(missing, id)
		}
	}
	return missing
}

func (r *Runner) ContestColdVerifier(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, result coldVerifierResult) (model.Proposal, error) {
	author := r.host.ProviderFor("worker")
	contestReq := req
	contestReq.Purpose = "contest"
	contestReq.Instructions = redact.Text(r.host.WithRolePrompt(d.ID, "worker", req.Instructions+"\nThe cold verifier rejected or questioned cited claims. Contest only with fresh evidence already in the snapshot. Return JSON with keys answer, reasons, doubt, cited_evidence. Notes: "+result.Notes))
	resp, err := r.CompleteProvider(r.host.CallContext(c.ID), d, c.ID, author, contestReq)
	r.host.RecordModelCall(d.ID, "worker", author, resp)
	if err != nil {
		return prop, err
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if parsed != nil && parsed["answer"] != nil {
		prop.Answer = parsed["answer"]
		if cited := stringSlice(parsed["cited_evidence"]); len(cited) > 0 {
			prop.CitedEvidence = cited
		}
		if reasons := stringSlice(parsed["reasons"]); len(reasons) > 0 {
			prop.Reasons = reasons
		}
	}
	r.host.Event("cold_verifier_contest", map[string]any{"case_id": c.ID, "proposal_id": prop.ID, "answer": prop.Answer})
	if prop.ID != "" {
		_ = r.host.Save("proposal", prop.ID, prop)
	}
	return prop, nil
}

func (r *Runner) ColdVerifierBlocksAction(d model.Domain, prop model.Proposal, standing bool) error {
	if !d.Arbiter.ColdVerifier || !standing {
		return nil
	}
	switch prop.ColdVerifierVerdict {
	case "confirm", "correct":
		return nil
	default:
		return r.host.Refuse("Execute", "cold verifier has not confirmed every cited claim")
	}
}

func (r *Runner) LatestProposal(caseID string) (model.Proposal, error) {
	raws, err := r.host.Store().Find("proposal", "case_id", caseID)
	if err != nil {
		return model.Proposal{}, err
	}
	var latest model.Proposal
	for _, raw := range raws {
		prop, decErr := decode[model.Proposal](raw)
		if decErr != nil {
			continue
		}
		if latest.ID == "" || prop.CreatedAt >= latest.CreatedAt {
			latest = prop
		}
	}
	if latest.ID == "" {
		return model.Proposal{}, r.host.Refuse("Execute", "no proposal for cold verifier")
	}
	return latest, nil
}

func NormalizeVerifier(cfg model.AdversarialVerifier) model.AdversarialVerifier {
	if cfg.MaxVerifierRounds <= 0 {
		cfg.MaxVerifierRounds = 2
	}
	if cfg.MaxVerifierRounds > 4 {
		cfg.MaxVerifierRounds = 4
	}
	return cfg
}

func (r *Runner) VerifierShouldRun(d model.Domain, prop model.Proposal) bool {
	cfg := d.AdversarialVerifier
	if cfg.Enabled {
		return true
	}
	if len(cfg.RiskTiers) > 0 && contains(cfg.RiskTiers, d.Risk) {
		return true
	}
	if cfg.ConfidenceThreshold > 0 && prop.Doubt >= cfg.ConfidenceThreshold {
		return true
	}
	return false
}

func (r *Runner) VerifierProvider(d model.Domain) providers.Provider {
	if r.host.VerifierProvider() != nil {
		return r.host.VerifierProvider()
	}
	cfg := d.AdversarialVerifier
	if cfg.Provider != "" || cfg.Model != "" {
		if p := providers.SelectNamed(cfg.Provider, cfg.Model, "", "", providers.RoleVerifier); p != nil {
			return p
		}
	}
	return r.host.ProviderFor(providers.RoleVerifier)
}

type verifierResult struct {
	// Unreadable is true when the reply held no verdict and the default was used.
	Unreadable bool
	Verdict    string
	Defects    []string
	Notes      string
	Usage      providers.Usage
}

func (r *Runner) RunAdversarialVerifier(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request) (model.Proposal, error) {
	if !r.VerifierShouldRun(d, prop) {
		return prop, nil
	}
	cfg := NormalizeVerifier(d.AdversarialVerifier)
	author := r.host.ProviderFor("worker")
	for round := 1; round <= cfg.MaxVerifierRounds; round++ {
		result, err := r.InspectProposal(c, d, prop, facts, req, round)
		if err != nil {
			return prop, err
		}
		_, _ = r.AppendBoard(c, d, "verifier", "verifier", model.BoardKindVerdict,
			fmt.Sprintf("round %d verdict %s %s", round, result.Verdict, strings.Join(result.Defects, "; ")),
			[]string{authorRoleName(c)}, prop.CitedEvidence, tokenUsageFrom(result.Usage), false)
		r.host.Event("verifier_verdict", map[string]any{
			"case_id": c.ID, "proposal_id": prop.ID, "round": round, "verdict": result.Verdict,
			"defects": result.Defects, "provider": r.VerifierProvider(d).Name(), "model": providers.ModelOf(r.VerifierProvider(d)),
		})
		prop.VerifierRounds = round
		prop.VerifierVerdict = result.Verdict
		if result.Verdict == model.VerifierApprove {
			if prop.ID != "" {
				_ = r.host.Save("proposal", prop.ID, prop)
			}
			return prop, nil
		}
		_, _ = r.AppendBoard(c, d, "verifier", "verifier", model.BoardKindChallenge,
			"verifier challenge: "+strings.Join(result.Defects, "; "), []string{authorRoleName(c)}, prop.CitedEvidence, model.TokenUsage{}, false)
		if round == cfg.MaxVerifierRounds {
			prop.VerifierVerdict = "escalated"
			if prop.ID != "" {
				_ = r.host.Save("proposal", prop.ID, prop)
			}
			_, _ = r.AppendBoard(c, d, "verifier", "verifier", model.BoardKindHandoff,
				"max_verifier_rounds reached; escalate to human review", []string{"operator"}, nil, model.TokenUsage{}, false)
			r.host.Event("verifier_escalation", map[string]any{"case_id": c.ID, "proposal_id": prop.ID, "rounds": round})
			if triggerEnabled(d.Escalation, "verifier_rejection") {
				if escalated, escErr := r.MaybeEscalate(c, d, req, facts, nil, prop, "verifier_rejection"); escErr == nil {
					prop = escalated
				}
			}
			return prop, nil
		}
		revised, revErr := r.ReviseAfterVerifier(c, d, prop, facts, req, result, author)
		if revErr != nil {
			return prop, revErr
		}
		prop = revised
	}
	return prop, nil
}

func authorRoleName(c model.Case) string {
	if c.TeamMode == model.TeamSpecialists {
		return "coordinator"
	}
	return "worker"
}

// ReviewProposal asks the configured proposal reviewer to approve or reject one
// stored proposal. It does not revise the answer. Used by the planted-error
// reviewer benchmark.
func (r *Runner) ReviewProposal(caseID string) (map[string]any, error) {
	c, err := r.host.GetCase(caseID)
	if err != nil {
		return nil, err
	}
	if c.ProposalID == "" {
		return nil, r.host.Refuse("review", "case has no proposal to review")
	}
	d, err := r.host.GetDomain(c.DomainID)
	if err != nil {
		return nil, err
	}
	prop, err := r.host.GetProposal(c.ProposalID)
	if err != nil {
		return nil, err
	}
	facts, err := r.host.SnapshotFacts(r.live(c.ID), c.SnapshotID)
	if err != nil {
		return nil, err
	}
	cfg, _ := r.host.GetConfig(c.ConfigurationID)
	req := providers.Request{
		Instructions:   cfg.Instructions,
		AllowedAnswers: append([]string{}, d.AllowedAnswers...),
		AnswerFields:   answerFieldDocs(d),
	}
	result, err := r.InspectProposal(c, d, prop, facts, req, 1)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"verdict": result.Verdict, "defects": result.Defects, "notes": result.Notes,
		"provider": r.VerifierProvider(d).Name(),
	}, nil
}

func (r *Runner) inspectProposal(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, round int) (verifierResult, error) {
	cfg := d.AdversarialVerifier
	provider := r.VerifierProvider(d)
	if provider.Name() == "offline" {
		verdict := model.VerifierApprove
		defects := append([]string{}, cfg.OfflineDefects...)
		if strings.EqualFold(cfg.OfflineVerdict, model.VerifierReject) || strings.EqualFold(cfg.OfflineVerdict, "challenge") {
			if round == 1 || cfg.MaxVerifierRounds <= 1 {
				verdict = model.VerifierReject
				if len(defects) == 0 {
					defects = []string{"offline verifier requested a revision"}
				}
			}
		}
		return verifierResult{Verdict: verdict, Defects: defects, Notes: "offline verifier", Usage: providers.Usage{TotalTokens: 4}}, nil
	}
	verifyReq := req
	verifyReq.Purpose = "verify"
	verifyReq.Instructions = redact.Text(r.host.WithRolePrompt(d.ID, "verifier", req.Instructions+"\nYou are an independent adversarial verifier. Inspect the proposal, cited evidence, and tool traces. Return JSON with keys verdict (approve or reject), defects (array of citations), notes. Verifiers report; authors fix. Do not rewrite the answer."))
	verifyReq.Snapshot = r.host.WithWebSources(c.ID, prop.CitedEvidence, map[string]any{
		"proposal": prop, "facts": factDocs(facts), "tool_traces": c.ToolTraces, "cited_evidence": prop.CitedEvidence,
	})
	resp, err := r.CompleteProvider(r.host.CallContext(c.ID), d, c.ID, provider, verifyReq)
	r.host.RecordModelCall(d.ID, "verifier", provider, resp)
	if err != nil {
		return verifierResult{}, err
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	result := verifierResult{Verdict: model.VerifierApprove, Unreadable: true, Usage: resp.Usage}
	if parsed != nil {
		v := strings.ToLower(strings.TrimSpace(fmt.Sprint(parsed["verdict"])))
		if v == model.VerifierReject || v == "challenge" {
			result.Verdict = model.VerifierReject
		}
		result.Unreadable = parsed["verdict"] == nil || v == ""
		result.Defects = stringSlice(parsed["defects"])
		result.Notes = fmt.Sprint(parsed["notes"])
	}
	if result.Verdict == model.VerifierReject && len(result.Defects) == 0 {
		result.Defects = []string{first(result.Notes, "verifier rejected the proposal")}
	}
	return result, nil
}

func (r *Runner) ReviseAfterVerifier(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, result verifierResult, author providers.Provider) (model.Proposal, error) {
	before := fmt.Sprint(prop.Answer)
	reviseReq := req
	reviseReq.Purpose = "revise"
	reviseReq.Instructions = redact.Text(req.Instructions + "\nThe verifier reported defects. Fix only those defects and return JSON with keys answer, reasons, doubt, cited_evidence. Defects: " + strings.Join(result.Defects, "; "))
	var resp providers.Response
	var err error
	if author.Name() == "offline" && (len(d.OfflineRules) > 0 || domainHasFields(d)) {
		resp, err = r.host.Complete(d, reviseReq, facts, req.Lessons)
	} else {
		resp, err = author.Complete(r.live(c.ID), reviseReq)
		r.host.RecordModelCall(d.ID, "worker", author, resp)
	}
	if err != nil {
		return prop, err
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	if parsed != nil && parsed["answer"] != nil {
		prop.Answer = parsed["answer"]
		if reasons := stringSlice(parsed["reasons"]); len(reasons) > 0 {
			prop.Reasons = reasons
		}
		if cited := stringSlice(parsed["cited_evidence"]); len(cited) > 0 {
			prop.CitedEvidence = cited
		}
		prop.Doubt = asFloat(parsed["doubt"])
	}
	diff := fmt.Sprintf("revision diff: before=%s after=%s defects=%s", before, fmt.Sprint(prop.Answer), strings.Join(result.Defects, "; "))
	_, _ = r.AppendBoard(c, d, "worker", authorRoleName(c), model.BoardKindRevision, diff, []string{"verifier"}, prop.CitedEvidence, tokenUsageFrom(resp.Usage), false)
	r.host.Event("verifier_revision", map[string]any{"case_id": c.ID, "proposal_id": prop.ID, "before": before, "after": prop.Answer})
	if prop.ID != "" {
		_ = r.host.Save("proposal", prop.ID, prop)
	}
	return prop, nil
}

func tokenUsageFrom(usage providers.Usage) model.TokenUsage {
	total := usage.TotalTokens
	if total == 0 {
		total = usage.PromptTokens + usage.CompletionTokens
	}
	calls := 0
	if total > 0 {
		calls = 1
	}
	return model.TokenUsage{PromptTokens: usage.PromptTokens, CompletionTokens: usage.CompletionTokens, ReasoningTokens: usage.ReasoningTokens, TotalTokens: total, Calls: calls}
}
