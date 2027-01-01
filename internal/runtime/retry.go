package runtime

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

type proposeCallKey struct{}

// WithProposeCall stores the propose request on the context.
func WithProposeCall(ctx context.Context, req providers.Request) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, proposeCallKey{}, req)
}

// ProposeCallFrom returns the propose request stored on the context.
func ProposeCallFrom(ctx context.Context) (providers.Request, bool) {
	if ctx == nil {
		return providers.Request{}, false
	}
	req, ok := ctx.Value(proposeCallKey{}).(providers.Request)
	return req, ok
}

// TruncationRecoveryPrompt asks the model for a complete answer after truncation.
func TruncationRecoveryPrompt() string {
	return "Truncation recovery: the previous completion hit the output-token limit before a complete answer was produced. Reasoning consumed the budget. Return a complete JSON proposal now. Do not continue hidden reasoning. Do not repeat the truncated text."
}

// TruncatedAnswer reports whether the model stopped because it hit the token cap.
func TruncatedAnswer(resp providers.Response) bool {
	return providers.TruncatedAnswer(resp)
}

// ReasoningObserved reports reasoning tokens or a reasoning model.
func ReasoningObserved(provider providers.Provider, resp providers.Response) bool {
	if resp.Usage.ReasoningTokens > 0 {
		return true
	}
	return providers.IsReasoningModel(providers.ModelOf(provider))
}

// KnownEvidenceIDs indexes snapshot evidence by id.
func KnownEvidenceIDs(facts []model.Evidence) map[string]bool {
	known := map[string]bool{}
	for _, fact := range facts {
		known[fact.ID] = true
	}
	return known
}

// MissingCitations returns cited ids that are not in the snapshot.
func MissingCitations(cited []string, known map[string]bool) []string {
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

// ValidEvidenceIDs lists known evidence ids.
func ValidEvidenceIDs(known map[string]bool) []string {
	out := make([]string, 0, len(known))
	for id := range known {
		out = append(out, id)
	}
	return out
}

// CitationRepairPrompt asks the model to cite only snapshot evidence.
func CitationRepairPrompt(missing []string, known map[string]bool) string {
	return fmt.Sprintf(
		"Citation repair: these cited evidence IDs do not exist: %s. Valid evidence IDs from the snapshot: %s. Return a complete JSON answer that cites only valid evidence IDs.",
		strings.Join(missing, ", "),
		strings.Join(ValidEvidenceIDs(known), ", "),
	)
}
