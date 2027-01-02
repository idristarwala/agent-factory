package runtime

import (
	"context"
	"fmt"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	dossierByteCap  = DossierByteCap
	advisorTokenCap = AdvisorTokenCap
	reviewTokenCap  = ReviewTokenCap
)

func (r *Runner) CaseEscalator(c model.Case, d model.Domain) *EscalatingModel {
	if r.escalateMu == nil {
		r.escalateMu = &sync.Mutex{}
	}
	r.escalateMu.Lock()
	defer r.escalateMu.Unlock()
	if r.caseEscalation == nil {
		r.caseEscalation = map[string]*EscalatingModel{}
	}
	if existing := r.caseEscalation[c.ID]; existing != nil {
		return existing
	}
	after := d.Escalation.EscalateAfterFailures
	if after <= 0 {
		after = d.Escalation.ToolErrorThreshold
	}
	model := NewEscalatingModel(r.host.ProviderFor("worker"), r.EscalationProvider(d), after)
	r.caseEscalation[c.ID] = model
	return model
}

func (r *Runner) PromotedWorker(caseID string) providers.Provider {
	if r == nil || r.escalateMu == nil {
		return nil
	}
	r.escalateMu.Lock()
	esc := r.caseEscalation[caseID]
	r.escalateMu.Unlock()
	if esc == nil || !esc.Promoted() {
		return nil
	}
	return esc.Provider()
}

func (r *Runner) NoteTurnFailure(c model.Case, d model.Domain, traces []model.ToolTrace, trace model.ToolTrace) string {
	if !d.Escalation.Enabled && d.Escalation.TargetModel == "" && r.host.FrontierAdvisor() == nil && r.host.EscalationProvider() == nil {
		return ""
	}
	esc := r.CaseEscalator(c, d)
	if !trace.IsError {
		return ""
	}
	needAdvice, promoted := esc.RecordFailure()
	if !needAdvice && d.Escalation.BudgetPercent > 0 && d.MaxTokens > 0 {
		if float64(c.TokenUsage.TotalTokens) >= float64(d.MaxTokens)*d.Escalation.BudgetPercent/100 {
			needAdvice = !esc.Promoted()
		}
	}
	if promoted {
		r.host.Event("frontier_hot_promote", map[string]any{"case_id": c.ID, "domain_id": d.ID, "model": providers.ModelOf(esc.Provider())})
		return ""
	}
	if !needAdvice {
		return ""
	}
	var errors []string
	for _, item := range traces {
		if item.IsError {
			errors = append(errors, fmt.Sprint(promptResult(item)))
		}
	}
	dossier := BuildFailureDossier(d.Goal, fmt.Sprint(promptResult(trace)), errors)
	advice, err := r.AdviseFromDossier(providers.WithCallReason(r.live(c.ID), "repeated_failure"), d, dossier)
	esc.MarkAdvised()
	if err != nil {
		r.host.Event("failure_dossier_failed", map[string]any{"case_id": c.ID, "error": err.Error()})
		return ""
	}
	if d.Escalation.AsymmetricReview {
		_, _ = r.AsymmetricReview(r.live(c.ID), d, fmt.Sprint(promptResult(trace)))
	}
	return advice
}

func (r *Runner) AdviseFromDossier(ctx context.Context, d model.Domain, dossier FailureDossier) (string, error) {
	provider := r.EscalationProvider(d)
	if r.host.FrontierAdvisor() != nil {
		provider = r.host.FrontierAdvisor()
	}
	if provider == nil {
		return "", fmt.Errorf("frontier advisor is unavailable")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	resp, err := provider.Complete(ctx, providers.Request{
		Purpose:      "failure_dossier",
		Instructions: "Diagnose the repeated worker failure from the dossier. Reply with a short corrective plan.",
		Snapshot:     map[string]any{"goal": dossier.Goal, "artifact": dossier.Artifact, "errors": dossier.Errors, "bytes": dossier.Bytes},
		MaxTokens:    advisorTokenCap,
	})
	if err != nil {
		return "", err
	}
	r.host.Event("failure_dossier_advice", map[string]any{"domain_id": d.ID, "bytes": dossier.Bytes, "tokens": resp.Usage.CompletionTokens})
	return resp.Text, nil
}

func (r *Runner) AsymmetricReview(ctx context.Context, d model.Domain, diff string) (string, error) {
	provider := r.EscalationProvider(d)
	if r.host.FrontierAdvisor() != nil {
		provider = r.host.FrontierAdvisor()
	}
	if provider == nil {
		return "", fmt.Errorf("frontier reviewer is unavailable")
	}
	if len(diff) > dossierByteCap {
		diff = diff[:dossierByteCap]
	}
	resp, err := provider.Complete(ctx, providers.Request{
		Purpose:      "asymmetric_review",
		Instructions: "Review the lower-tier change. Reply with accept or revise and one reason.",
		Snapshot:     map[string]any{"diff": diff},
		MaxTokens:    reviewTokenCap,
	})
	if err != nil {
		return "", err
	}
	r.host.Event("asymmetric_review", map[string]any{"domain_id": d.ID, "tokens": resp.Usage.CompletionTokens})
	return resp.Text, nil
}
