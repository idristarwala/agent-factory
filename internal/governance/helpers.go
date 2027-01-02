package governance

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func decode[T any](raw map[string]any) (T, error) { return store.Decode[T](raw) }

// HasAuthority reports whether a person holds an action in a domain.
func HasAuthority(person model.Person, domain model.Domain, action string) bool {
	return hasAuthority(person, domain, action)
}

// SpeakerAuthority returns the highest authority a person holds.
func SpeakerAuthority(person model.Person) string {
	best := ""
	bestRank := -1
	for _, authority := range person.Authorities {
		rank := AuthorityRank(authority)
		if rank > bestRank {
			best = authority
			bestRank = rank
		}
	}
	if best == "" && len(person.Authorities) > 0 {
		return person.Authorities[0]
	}
	return best
}

// AuthorityRank orders owner and policy above expert, clerk, and unknown roles.
func AuthorityRank(authority string) int {
	switch authority {
	case "owner", "policy":
		return 3
	case "expert":
		return 2
	case "clerk":
		return 1
	default:
		return 0
	}
}

func hasAuthority(person model.Person, domain model.Domain, action string) bool {
	for authority, actions := range domain.Authorities {
		ok := false
		for _, a := range actions {
			if a == action || a == "*" {
				ok = true
			}
		}
		if !ok {
			continue
		}
		for _, role := range person.Authorities {
			if role == authority {
				return true
			}
		}
	}
	return false
}

func contains(list []string, item string) bool {
	for _, s := range list {
		if s == item {
			return true
		}
	}
	return false
}

func stringSlice(v any) []string {
	switch t := v.(type) {
	case []string:
		return t
	case []any:
		out := make([]string, 0, len(t))
		for _, item := range t {
			out = append(out, fmt.Sprint(item))
		}
		return out
	default:
		return nil
	}
}

func asMap(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	return strings.TrimSpace(fmt.Sprint(v))
}

func first(v, fallback string) string {
	if v == "" || v == "<nil>" {
		return fallback
	}
	return v
}

func appendUnique(in []string, v string) []string {
	for _, item := range in {
		if item == v {
			return in
		}
	}
	return append(in, v)
}

func markPaused(lesson *model.Lesson, actor, reason string) {
	if lesson.Evidence == nil {
		lesson.Evidence = map[string]any{}
	}
	lesson.Evidence["paused_by"], lesson.Evidence["pause_reason"] = actor, reason
}

func buildCaller(actorID string) string {
	if actorID == "local" {
		return ""
	}
	return actorID
}

func factDocs(facts []model.Evidence) []any {
	var out []any
	for _, fact := range facts {
		if fact.Sensitivity == model.SensitivitySecret {
			continue
		}
		item := map[string]any{
			"id": fact.ID, "name": fact.Name, "status": fact.Status, "value": fact.Value,
			"source": fact.Source, "observed_at": fact.ObservedAt,
		}
		if fact.Untrusted {
			item["untrusted"] = true
		}
		if fact.Truncated || fact.Warning != "" {
			item["truncated"] = fact.Truncated
			item["complete"] = fact.Complete
			item["row_count"] = fact.RowCount
			item["warning"] = fact.Warning
			item["next_cursor"] = fact.NextCursor
		}
		out = append(out, item)
	}
	return out
}

// UsageCostModel prices one model call from domain unit costs or the catalog.
func UsageCostModel(d model.Domain, usage providers.Usage, fallback float64, modelID string) float64 {
	return usageCostModel(d, usage, fallback, modelID)
}

func usageCostModel(d model.Domain, usage providers.Usage, fallback float64, modelID string) float64 {
	if usage.Unanswered() {
		answered, unanswered := usage.SplitUnanswered()
		if answered.Empty() {
			// The estimate says more than the flat price of a call without usage.
			fallback = 0
		}
		return usageCostModel(d, unanswered, 0, modelID) + usageCostModel(d, answered, fallback, modelID)
	}
	if fee := usage.ToolUSD; fee > 0 {
		usage.ToolUSD = 0
		return fee + usageCostModel(d, usage, fallback, modelID)
	}
	total := usage.TotalTokens
	if total == 0 {
		total = usage.PromptTokens + usage.CompletionTokens
	}
	if total == 0 && usage.CostUSD == 0 {
		return fallback
	}
	promptRate := d.UnitCosts["prompt_token"]
	completionRate := d.UnitCosts["completion_token"]
	tokenRate := d.UnitCosts["token"]
	if promptRate == 0 && completionRate == 0 && tokenRate == 0 {
		if reported := usage.CostUSD; reported > 0 {
			rest := usage.Unpriced
			if rest.Total == 0 {
				return reported
			}
			return reported + usageCostModel(d, providers.Usage{PromptTokens: rest.Prompt, CompletionTokens: rest.Completion, TotalTokens: rest.Total, AdjustUSD: usage.AdjustUSD}, 0, modelID)
		}
		if catalogPrompt, catalogCompletion, ok := providers.TokenRatesUSD(modelID); ok {
			return math.Max(0, float64(usage.PromptTokens)*catalogPrompt+float64(usage.CompletionTokens)*catalogCompletion+usage.AdjustUSD)
		}
		warnUnpriced(modelID)
		tokenRate = 0.0001
	}
	if tokenRate > 0 && promptRate == 0 && completionRate == 0 {
		return float64(total) * tokenRate
	}
	return float64(usage.PromptTokens)*promptRate + float64(usage.CompletionTokens)*completionRate
}

var unpricedModels sync.Map

func warnUnpriced(modelID string) {
	if modelID == "" {
		return
	}
	if _, seen := unpricedModels.LoadOrStore(modelID, true); !seen {
		slog.Warn("model has no known price, counting $100 per million tokens; set unit_costs in the domain", "model", modelID)
	}
}

func usageFields(u providers.Usage) map[string]any {
	if u.PromptTokens == 0 && u.CompletionTokens == 0 && u.TotalTokens == 0 && u.ReasoningTokens == 0 {
		return nil
	}
	return map[string]any{
		"prompt_tokens":     u.PromptTokens,
		"completion_tokens": u.CompletionTokens,
		"reasoning_tokens":  u.ReasoningTokens,
		"total_tokens":      u.TotalTokens,
	}
}
