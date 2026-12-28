package engine

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func normalizeVerifier(cfg model.AdversarialVerifier) model.AdversarialVerifier {
	if cfg.MaxVerifierRounds <= 0 {
		cfg.MaxVerifierRounds = 2
	}
	if cfg.MaxVerifierRounds > 4 {
		cfg.MaxVerifierRounds = 4
	}
	return cfg
}

func (f *Factory) verifierShouldRun(d model.Domain, prop model.Proposal) bool {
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

func (f *Factory) verifierProvider(d model.Domain) providers.Provider {
	if f.VerifierProvider != nil {
		return f.VerifierProvider
	}
	cfg := d.AdversarialVerifier
	if cfg.Provider != "" || cfg.Model != "" {
		if p := providers.SelectNamed(cfg.Provider, cfg.Model, "", "", providers.RoleVerifier); p != nil {
			return p
		}
	}
	return f.ProviderFor(providers.RoleVerifier)
}

type verifierResult struct {
	Verdict string
	Defects []string
	Notes   string
	Usage   providers.Usage
}

func (f *Factory) runAdversarialVerifier(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request) (model.Proposal, error) {
	if !f.verifierShouldRun(d, prop) {
		return prop, nil
	}
	cfg := normalizeVerifier(d.AdversarialVerifier)
	author := f.ProviderFor("worker")
	for round := 1; round <= cfg.MaxVerifierRounds; round++ {
		result, err := f.inspectProposal(c, d, prop, facts, req, round)
		if err != nil {
			return prop, err
		}
		_, _ = f.appendBoard(c, d, "verifier", "verifier", model.BoardKindVerdict,
			fmt.Sprintf("round %d verdict %s %s", round, result.Verdict, strings.Join(result.Defects, "; ")),
			[]string{authorRoleName(c)}, prop.CitedEvidence, tokenUsageFrom(result.Usage), false)
		f.event("verifier_verdict", map[string]any{
			"case_id": c.ID, "proposal_id": prop.ID, "round": round, "verdict": result.Verdict,
			"defects": result.Defects, "provider": f.verifierProvider(d).Name(), "model": providers.ModelOf(f.verifierProvider(d)),
		})
		prop.VerifierRounds = round
		prop.VerifierVerdict = result.Verdict
		if result.Verdict == model.VerifierApprove {
			_ = f.save("proposal", prop.ID, prop)
			return prop, nil
		}
		_, _ = f.appendBoard(c, d, "verifier", "verifier", model.BoardKindChallenge,
			"verifier challenge: "+strings.Join(result.Defects, "; "), []string{authorRoleName(c)}, prop.CitedEvidence, model.TokenUsage{}, false)
		if round == cfg.MaxVerifierRounds {
			prop.VerifierVerdict = "escalated"
			_ = f.save("proposal", prop.ID, prop)
			_, _ = f.appendBoard(c, d, "verifier", "verifier", model.BoardKindHandoff,
				"max_verifier_rounds reached; escalate to human review", []string{"operator"}, nil, model.TokenUsage{}, false)
			f.event("verifier_escalation", map[string]any{"case_id": c.ID, "proposal_id": prop.ID, "rounds": round})
			if triggerEnabled(d.Escalation, "verifier_rejection") {
				if escalated, escErr := f.maybeEscalate(c, d, req, facts, nil, prop, "verifier_rejection"); escErr == nil {
					prop = escalated
				}
			}
			return prop, nil
		}
		revised, revErr := f.reviseAfterVerifier(c, d, prop, facts, req, result, author)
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

func (f *Factory) inspectProposal(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, round int) (verifierResult, error) {
	cfg := d.AdversarialVerifier
	provider := f.verifierProvider(d)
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
	verifyReq.Instructions = redact.Text(req.Instructions + "\nYou are an independent adversarial verifier. Inspect the proposal, cited evidence, and tool traces. Return JSON with keys verdict (approve or reject), defects (array of citations), notes. Verifiers report; authors fix. Do not rewrite the answer.")
	verifyReq.Snapshot = map[string]any{
		"proposal": prop, "facts": factDocs(facts), "tool_traces": c.ToolTraces, "cited_evidence": prop.CitedEvidence,
	}
	resp, err := provider.Complete(context.Background(), verifyReq)
	f.recordModelCall(d.ID, "verifier", provider, resp)
	if err != nil {
		return verifierResult{}, err
	}
	parsed := resp.Parsed
	if parsed == nil {
		parsed = providers.ExtractJSONObject(resp.Text)
	}
	result := verifierResult{Verdict: model.VerifierApprove, Usage: resp.Usage}
	if parsed != nil {
		if v := strings.ToLower(strings.TrimSpace(fmt.Sprint(parsed["verdict"]))); v == model.VerifierReject || v == "challenge" {
			result.Verdict = model.VerifierReject
		}
		result.Defects = stringSlice(parsed["defects"])
		result.Notes = fmt.Sprint(parsed["notes"])
	}
	if result.Verdict == model.VerifierReject && len(result.Defects) == 0 {
		result.Defects = []string{first(result.Notes, "verifier rejected the proposal")}
	}
	return result, nil
}

func (f *Factory) reviseAfterVerifier(c model.Case, d model.Domain, prop model.Proposal, facts []model.Evidence, req providers.Request, result verifierResult, author providers.Provider) (model.Proposal, error) {
	before := fmt.Sprint(prop.Answer)
	reviseReq := req
	reviseReq.Purpose = "revise"
	reviseReq.Instructions = redact.Text(req.Instructions + "\nThe verifier reported defects. Fix only those defects and return JSON with keys answer, reasons, doubt, cited_evidence. Defects: " + strings.Join(result.Defects, "; "))
	var resp providers.Response
	var err error
	if author.Name() == "offline" && (len(d.OfflineRules) > 0 || domainHasFields(d)) {
		resp, err = f.complete(d, reviseReq, facts, req.Lessons)
	} else {
		resp, err = author.Complete(context.Background(), reviseReq)
		f.recordModelCall(d.ID, "worker", author, resp)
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
	_, _ = f.appendBoard(c, d, "worker", authorRoleName(c), model.BoardKindRevision, diff, []string{"verifier"}, prop.CitedEvidence, tokenUsageFrom(resp.Usage), false)
	f.event("verifier_revision", map[string]any{"case_id": c.ID, "proposal_id": prop.ID, "before": before, "after": prop.Answer})
	_ = f.save("proposal", prop.ID, prop)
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
