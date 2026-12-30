package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type proposeCallKey struct{}

func withProposeCall(ctx context.Context, req providers.Request) context.Context {
	if ctx == nil {
		ctx = liveContext()
	}
	return context.WithValue(ctx, proposeCallKey{}, req)
}

func proposeCallFrom(ctx context.Context) (providers.Request, bool) {
	if ctx == nil {
		return providers.Request{}, false
	}
	req, ok := ctx.Value(proposeCallKey{}).(providers.Request)
	return req, ok
}

func (f *Factory) completeProposal(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, reservation string, cost float64) (providers.Response, string, error) {
	resp, err := f.runProposeModel(c, d, req, facts, lessons)
	if err != nil {
		_ = f.settleModelCall(d, "worker", reservation, cost, resp.Usage, true)
		return resp, "", f.failModelCallErr(c, d, first(err.Error(), "model service failed"), err)
	}
	if !truncatedAnswer(resp) {
		return resp, reservation, nil
	}
	nextTokens := providers.EscalateMaxTokens(req.MaxTokens, reasoningObserved(f.ProviderFor("worker"), resp))
	if nextTokens > req.MaxTokens {
		if err := f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
			return resp, "", err
		}
		if !f.canAffordRetry(d, c, cost, resp.Usage) {
			return resp, "", f.refuse("Propose", "the answer is incomplete: model output was truncated")
		}
		nextReservation, err := f.ReserveBudget(d.ID, cost)
		if err != nil {
			return resp, "", f.refuse("Propose", "the answer is incomplete: model output was truncated")
		}
		req.MaxTokens = nextTokens
		f.event("truncation_retry", map[string]any{"case_id": c.ID, "max_tokens": nextTokens, "finish_reason": resp.FinishReason})
		retried, retryErr := f.runProposeModel(c, d, req, facts, lessons)
		if retryErr != nil {
			_ = f.settleModelCall(d, "worker", nextReservation, cost, retried.Usage, true)
			return retried, "", f.failModelCallErr(c, d, first(retryErr.Error(), "model service failed"), retryErr)
		}
		resp = retried
		reservation = nextReservation
		if !truncatedAnswer(resp) {
			return resp, reservation, nil
		}
	}
	return f.recoverTruncatedProposal(c, d, req, facts, lessons, reservation, cost, resp)
}

// recoverTruncatedProposal gives the model one compact chance to emit a complete
// answer after token escalation still truncated, or when the budget is already
// at the escalation cap. The truncated output is never treated as a proposal.
func (f *Factory) recoverTruncatedProposal(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, reservation string, cost float64, resp providers.Response) (providers.Response, string, error) {
	if err := f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
		return resp, "", err
	}
	if !f.canAffordRetry(d, c, cost, resp.Usage) {
		return resp, "", f.refuse("Propose", "the answer is incomplete: model output was truncated")
	}
	nextReservation, err := f.ReserveBudget(d.ID, cost)
	if err != nil {
		return resp, "", f.refuse("Propose", "the answer is incomplete: model output was truncated")
	}
	req.Instructions = strings.TrimSpace(req.Instructions + "\n" + truncationRecoveryPrompt())
	req.ReasoningEffort = "none"
	req.SkipTruncationRetry = true
	f.event("truncation_recovery", map[string]any{
		"case_id": c.ID, "max_tokens": req.MaxTokens, "finish_reason": resp.FinishReason,
		"reasoning_tokens": resp.Usage.ReasoningTokens, "completion_tokens": resp.Usage.CompletionTokens,
	})
	recovered, recoverErr := f.runProposeModel(c, d, req, facts, lessons)
	if recoverErr != nil {
		_ = f.settleModelCall(d, "worker", nextReservation, cost, recovered.Usage, true)
		return recovered, "", f.failModelCallErr(c, d, first(recoverErr.Error(), "model service failed"), recoverErr)
	}
	return recovered, nextReservation, nil
}

func truncationRecoveryPrompt() string {
	return "Truncation recovery: the previous completion hit the output-token limit before a complete answer was produced. Reasoning consumed the budget. Return a complete JSON proposal now. Do not continue hidden reasoning. Do not repeat the truncated text."
}

func (f *Factory) runProposeModel(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string) (providers.Response, error) {
	if f.specialistTeamActive(d) {
		return f.proposeWithSpecialists(c, d, req, facts, lessons)
	}
	return f.proposeWithTools(c, d, req, facts, lessons)
}

func (f *Factory) repairCitations(c model.Case, d model.Domain, req providers.Request, facts []model.Evidence, lessons []string, reservation string, cost float64, resp providers.Response, missing []string, known map[string]bool) (providers.Response, string, error) {
	if err := f.settleModelCall(d, "worker", reservation, cost, resp.Usage, false); err != nil {
		return resp, "", err
	}
	if !f.canAffordRetry(d, c, cost, resp.Usage) {
		return resp, "", f.refuse("Propose", "the answer cites evidence that does not exist")
	}
	nextReservation, err := f.ReserveBudget(d.ID, cost)
	if err != nil {
		return resp, "", f.refuse("Propose", "the answer cites evidence that does not exist")
	}
	req.Instructions = strings.TrimSpace(req.Instructions + "\n" + citationRepairPrompt(missing, known))
	f.event("citation_repair", map[string]any{"case_id": c.ID, "missing": missing, "valid": validEvidenceIDs(known)})
	repaired, repairErr := f.runProposeModel(c, d, req, facts, lessons)
	if repairErr != nil {
		_ = f.settleModelCall(d, "worker", nextReservation, cost, repaired.Usage, true)
		return repaired, "", f.failModelCallErr(c, d, first(repairErr.Error(), "model service failed"), repairErr)
	}
	if repaired.Failed {
		_ = f.settleModelCall(d, "worker", nextReservation, cost, repaired.Usage, true)
		return repaired, "", f.failModelCall(c, d, first(repaired.FailureReason, "model service failed"))
	}
	return repaired, nextReservation, nil
}

func (f *Factory) completionTokenBudget(d model.Domain, usage providers.Usage) int {
	if d.MaxTokens > 0 {
		return d.MaxTokens
	}
	worker := f.ProviderFor("worker")
	if usage.ReasoningTokens > 0 || providers.IsReasoningModel(providers.ModelOf(worker)) {
		return providers.ReasoningMaxTokens
	}
	return providers.DefaultMaxTokens
}

func (f *Factory) canAffordRetry(d model.Domain, c model.Case, cost float64, usage providers.Usage) bool {
	snap, err := f.BudgetSnapshot(d.ID)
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
	if resp.Truncated {
		return true
	}
	finish := strings.ToLower(strings.TrimSpace(resp.FinishReason))
	switch finish {
	case "length", "max_tokens", "max_tokens_reached":
		return true
	}
	if resp.Parsed == nil && looksLikeTruncatedJSON(resp.Text) {
		return true
	}
	return false
}

func looksLikeTruncatedJSON(text string) bool {
	text = strings.TrimSpace(text)
	if text == "" {
		return false
	}
	start := strings.Index(text, "{")
	if start < 0 {
		return false
	}
	var obj map[string]any
	return json.Unmarshal([]byte(text[start:]), &obj) != nil
}

func reasoningObserved(provider providers.Provider, resp providers.Response) bool {
	if resp.Usage.ReasoningTokens > 0 {
		return true
	}
	return providers.IsReasoningModel(providers.ModelOf(provider))
}

func knownEvidenceIDs(facts []model.Evidence) map[string]bool {
	known := map[string]bool{}
	for _, fact := range facts {
		known[fact.ID] = true
	}
	return known
}

func missingCitations(cited []string, known map[string]bool) []string {
	var missing []string
	seen := map[string]bool{}
	for _, id := range cited {
		if id == "" || known[id] || seen[id] {
			continue
		}
		seen[id] = true
		missing = append(missing, id)
	}
	return missing
}

func validEvidenceIDs(known map[string]bool) []string {
	out := make([]string, 0, len(known))
	for id := range known {
		out = append(out, id)
	}
	return out
}

func citationRepairPrompt(missing []string, known map[string]bool) string {
	return fmt.Sprintf(
		"Citation repair: these cited evidence IDs do not exist: %s. Valid evidence IDs from the snapshot: %s. Return a complete JSON answer that cites only valid evidence IDs.",
		strings.Join(missing, ", "),
		strings.Join(validEvidenceIDs(known), ", "),
	)
}
