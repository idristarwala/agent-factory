package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const (
	defaultEscalateAfter = 3
	dossierByteCap       = 10 << 10
	advisorTokenCap      = 500
	reviewTokenCap       = 600
)

// EscalatingModel is a thread-safe wrapper that can hot-promote a worker to Frontier.
type EscalatingModel struct {
	mu            sync.Mutex
	current       providers.Provider
	frontier      providers.Provider
	failures      int
	advised       bool
	promoted      bool
	escalateAfter int
}

// FailureDossier is the bounded advisor payload.
type FailureDossier struct {
	Goal     string   `json:"goal"`
	Artifact string   `json:"artifact,omitempty"`
	Errors   []string `json:"errors"`
	Bytes    int      `json:"bytes"`
}

func NewEscalatingModel(worker, frontier providers.Provider, after int) *EscalatingModel {
	if after <= 0 {
		after = defaultEscalateAfter
	}
	return &EscalatingModel{current: worker, frontier: frontier, escalateAfter: after}
}

func (m *EscalatingModel) Provider() providers.Provider {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.current
}

func (m *EscalatingModel) Promoted() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.promoted
}

func (m *EscalatingModel) RecordFailure() (needAdvice, promoted bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.failures++
	if m.failures >= m.escalateAfter && !m.advised {
		return true, false
	}
	if m.advised && !m.promoted && m.frontier != nil {
		m.current = m.frontier
		m.promoted = true
		return false, true
	}
	return false, false
}

func (m *EscalatingModel) MarkAdvised() {
	m.mu.Lock()
	m.advised = true
	m.failures = 0
	m.mu.Unlock()
}

func BuildFailureDossier(goal, artifact string, errors []string) FailureDossier {
	d := FailureDossier{Goal: goal, Artifact: artifact, Errors: append([]string{}, errors...)}
	raw := goal + artifact + strings.Join(errors, "\n")
	if len(raw) > dossierByteCap {
		keep := dossierByteCap - len(goal)
		if keep < 0 {
			keep = 0
		}
		if len(artifact) > keep/2 {
			artifact = artifact[:keep/2]
		}
		joined := strings.Join(errors, "\n")
		if len(joined) > keep/2 {
			joined = joined[len(joined)-keep/2:]
		}
		d.Artifact = artifact
		d.Errors = []string{joined}
		raw = goal + artifact + joined
	}
	d.Bytes = len(raw)
	return d
}

func (f *Factory) caseEscalator(c model.Case, d model.Domain) *EscalatingModel {
	if f.escalateMu == nil {
		f.escalateMu = &sync.Mutex{}
	}
	f.escalateMu.Lock()
	defer f.escalateMu.Unlock()
	if f.caseEscalation == nil {
		f.caseEscalation = map[string]*EscalatingModel{}
	}
	if existing := f.caseEscalation[c.ID]; existing != nil {
		return existing
	}
	after := d.Escalation.EscalateAfterFailures
	if after <= 0 {
		after = d.Escalation.ToolErrorThreshold
	}
	model := NewEscalatingModel(f.ProviderFor("worker"), f.escalationProvider(d), after)
	f.caseEscalation[c.ID] = model
	return model
}

func (f *Factory) promotedWorker(caseID string) providers.Provider {
	if f == nil || f.escalateMu == nil {
		return nil
	}
	f.escalateMu.Lock()
	esc := f.caseEscalation[caseID]
	f.escalateMu.Unlock()
	if esc == nil || !esc.Promoted() {
		return nil
	}
	return esc.Provider()
}

func (f *Factory) noteTurnFailure(c model.Case, d model.Domain, traces []model.ToolTrace, trace model.ToolTrace) string {
	if !d.Escalation.Enabled && d.Escalation.TargetModel == "" && f.FrontierAdvisor == nil && f.EscalationProvider == nil {
		return ""
	}
	esc := f.caseEscalator(c, d)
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
		f.event("frontier_hot_promote", map[string]any{"case_id": c.ID, "domain_id": d.ID, "model": providers.ModelOf(esc.Provider())})
		return ""
	}
	if !needAdvice {
		return ""
	}
	var errors []string
	for _, item := range traces {
		if item.IsError {
			errors = append(errors, fmt.Sprint(item.Result))
		}
	}
	dossier := BuildFailureDossier(d.Goal, fmt.Sprint(trace.Result), errors)
	advice, err := f.adviseFromDossier(context.Background(), d, dossier)
	esc.MarkAdvised()
	if err != nil {
		f.event("failure_dossier_failed", map[string]any{"case_id": c.ID, "error": err.Error()})
		return ""
	}
	if d.Escalation.AsymmetricReview {
		_, _ = f.asymmetricReview(context.Background(), d, fmt.Sprint(trace.Result))
	}
	return advice
}

func (f *Factory) adviseFromDossier(ctx context.Context, d model.Domain, dossier FailureDossier) (string, error) {
	provider := f.escalationProvider(d)
	if f.FrontierAdvisor != nil {
		provider = f.FrontierAdvisor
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
	f.event("failure_dossier_advice", map[string]any{"domain_id": d.ID, "bytes": dossier.Bytes, "tokens": resp.Usage.CompletionTokens})
	return resp.Text, nil
}

func (f *Factory) asymmetricReview(ctx context.Context, d model.Domain, diff string) (string, error) {
	provider := f.escalationProvider(d)
	if f.FrontierAdvisor != nil {
		provider = f.FrontierAdvisor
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
	f.event("asymmetric_review", map[string]any{"domain_id": d.ID, "tokens": resp.Usage.CompletionTokens})
	return resp.Text, nil
}
