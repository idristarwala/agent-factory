package runtime

import (
	"context"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func withProposeCall(ctx context.Context, req providers.Request) context.Context {
	return WithProposeCall(ctx, req)
}

func proposeCallFrom(ctx context.Context) (providers.Request, bool) {
	return ProposeCallFrom(ctx)
}

func (r *Runner) CompleteProposal(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, reservation string, cost float64) (providers.Response, string, error) {
	resp, err := r.RunProposeModel(c, d, req, facts, lessons)
	if err != nil {
		_ = r.host.SettleModelCall(d, "worker", reservation, cost, resp.Usage, true)
		return resp, "", r.host.FailModelCallErr(c, d, first(err.Error(), "model service failed"), err)
	}
	if !truncatedAnswer(resp) {
		return resp, reservation, nil
	}
	nextTokens := providers.EscalateMaxTokens(req.MaxTokens, reasoningObserved(r.host.ProviderFor("worker"), resp))
	if nextTokens > req.MaxTokens {
		if err := r.host.SettleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
			return resp, "", err
		}
		if !r.CanAffordRetry(d, c, cost, resp.Usage) {
			return resp, "", r.host.Refuse("Propose", "the answer is incomplete: model output was truncated")
		}
		nextReservation, err := r.host.ReserveBudget(d.ID, cost)
		if err != nil {
			return resp, "", r.host.Refuse("Propose", "the answer is incomplete: model output was truncated")
		}
		req.MaxTokens = nextTokens
		r.host.Event("truncation_retry", map[string]any{"case_id": c.ID, "max_tokens": nextTokens, "finish_reason": resp.FinishReason})
		retried, retryErr := r.RunProposeModel(c, d, req, facts, lessons)
		if retryErr != nil {
			_ = r.host.SettleModelCall(d, "worker", nextReservation, cost, retried.Usage, true)
			return retried, "", r.host.FailModelCallErr(c, d, first(retryErr.Error(), "model service failed"), retryErr)
		}
		resp = retried
		reservation = nextReservation
		if !truncatedAnswer(resp) {
			return resp, reservation, nil
		}
	}
	return r.RecoverTruncatedProposal(c, d, req, facts, lessons, reservation, cost, resp)
}

// recoverTruncatedProposal gives the model one compact chance to emit a complete
// answer after token escalation still truncated, or when the budget is already
// at the escalation cap. The truncated output is never treated as a proposal.
func (r *Runner) RecoverTruncatedProposal(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, reservation string, cost float64, resp providers.Response) (providers.Response, string, error) {
	if err := r.host.SettleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
		return resp, "", err
	}
	if !r.CanAffordRetry(d, c, cost, resp.Usage) {
		return resp, "", r.host.Refuse("Propose", "the answer is incomplete: model output was truncated")
	}
	nextReservation, err := r.host.ReserveBudget(d.ID, cost)
	if err != nil {
		return resp, "", r.host.Refuse("Propose", "the answer is incomplete: model output was truncated")
	}
	req.Instructions = strings.TrimSpace(req.Instructions + "\n" + truncationRecoveryPrompt())
	req.ReasoningEffort = "none"
	req.SkipTruncationRetry = true
	r.host.Event("truncation_recovery", map[string]any{
		"case_id": c.ID, "max_tokens": req.MaxTokens, "finish_reason": resp.FinishReason,
		"reasoning_tokens": resp.Usage.ReasoningTokens, "completion_tokens": resp.Usage.CompletionTokens,
	})
	recovered, recoverErr := r.RunProposeModel(c, d, req, facts, lessons)
	if recoverErr != nil {
		_ = r.host.SettleModelCall(d, "worker", nextReservation, cost, recovered.Usage, true)
		return recovered, "", r.host.FailModelCallErr(c, d, first(recoverErr.Error(), "model service failed"), recoverErr)
	}
	return recovered, nextReservation, nil
}

func truncationRecoveryPrompt() string {
	return TruncationRecoveryPrompt()
}

func (r *Runner) RunProposeModel(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	if r.SpecialistTeamActive(d) {
		return r.ProposeWithSpecialists(c, d, req, facts, lessons)
	}
	return r.ProposeWithTools(c, d, req, facts, lessons)
}

func (r *Runner) RepairCitations(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, reservation string, cost float64, resp providers.Response, missing []string, known map[string]bool) (providers.Response, string, error) {
	if err := r.host.SettleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
		return resp, "", err
	}
	if !r.CanAffordRetry(d, c, cost, resp.Usage) {
		return resp, "", r.host.Refuse("Propose", "the answer cites evidence that does not exist")
	}
	nextReservation, err := r.host.ReserveBudget(d.ID, cost)
	if err != nil {
		return resp, "", r.host.Refuse("Propose", "the answer cites evidence that does not exist")
	}
	req.Instructions = strings.TrimSpace(req.Instructions + "\n" + citationRepairPrompt(missing, known))
	r.host.Event("citation_repair", map[string]any{"case_id": c.ID, "missing": missing, "valid": validEvidenceIDs(known)})
	repaired, repairErr := r.RunProposeModel(c, d, req, facts, lessons)
	if repairErr != nil {
		_ = r.host.SettleModelCall(d, "worker", nextReservation, cost, repaired.Usage, true)
		return repaired, "", r.host.FailModelCallErr(c, d, first(repairErr.Error(), "model service failed"), repairErr)
	}
	if repaired.Failed {
		_ = r.host.SettleModelCall(d, "worker", nextReservation, cost, repaired.Usage, true)
		return repaired, "", r.host.FailModelCall(c, d, first(repaired.FailureReason, "model service failed"))
	}
	return repaired, nextReservation, nil
}

func (r *Runner) CompletionTokenBudget(d model.Domain, usage providers.Usage) int {
	if d.MaxTokens > 0 {
		return d.MaxTokens
	}
	worker := r.host.ProviderFor("worker")
	if usage.ReasoningTokens > 0 || providers.IsReasoningModel(providers.ModelOf(worker)) {
		return providers.ReasoningMaxTokens
	}
	return providers.DefaultMaxTokens
}

func (r *Runner) CanAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool {
	snap, err := r.host.BudgetSnapshot(d.ID)
	if err != nil {
		return false
	}
	remaining := snap["limit"] - snap["committed"] - snap["reserved"]
	if remaining+1e-12 < cost {
		return false
	}
	if d.SpecialistPolicy.MaxTotalTokens > 0 {
		used := c.TokenUsage.TotalTokens + usage.TotalTokens
		if used == 0 {
			used = c.TokenUsage.PromptTokens + c.TokenUsage.CompletionTokens + usage.PromptTokens + usage.CompletionTokens
		}
		if used >= d.SpecialistPolicy.MaxTotalTokens {
			return false
		}
	}
	return true
}

func truncatedAnswer(resp providers.Response) bool {
	return TruncatedAnswer(resp)
}

func reasoningObserved(provider providers.Provider, resp providers.Response) bool {
	return ReasoningObserved(provider, resp)
}

func knownEvidenceIDs(facts []model.Evidence) map[string]bool {
	return KnownEvidenceIDs(facts)
}

func missingCitations(cited []string, known map[string]bool) []string {
	return MissingCitations(cited, known)
}

func validEvidenceIDs(known map[string]bool) []string {
	return ValidEvidenceIDs(known)
}

func citationRepairPrompt(missing []string, known map[string]bool) string {
	return CitationRepairPrompt(missing, known)
}
