package engine

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func addUsage(a model.TokenUsage, b model.TokenUsage) model.TokenUsage {
	sum := providers.AddUsage(toProviderUsage(a), toProviderUsage(b))
	return model.TokenUsage{
		PromptTokens: sum.PromptTokens, CompletionTokens: sum.CompletionTokens, ReasoningTokens: sum.ReasoningTokens,
		TotalTokens: sum.TotalTokens, Calls: a.Calls + b.Calls, CostUSD: sum.CostUSD, ToolUSD: sum.ToolUSD, AdjustUSD: sum.AdjustUSD, PaidUSD: sum.PaidUSD,
		UnansweredPromptTokens: sum.UnansweredPromptTokens, UnansweredCompletionTokens: sum.UnansweredCompletionTokens, Unpriced: model.UnpricedTokens(sum.Unpriced),
	}
}

func addProviderUsage(a model.TokenUsage, p providers.Usage) model.TokenUsage {
	total := p.TotalTokens
	if total == 0 {
		total = p.PromptTokens + p.CompletionTokens
	}
	return addUsage(a, model.TokenUsage{
		PromptTokens: p.PromptTokens, CompletionTokens: p.CompletionTokens, ReasoningTokens: p.ReasoningTokens,
		TotalTokens: total, Calls: 1, CostUSD: p.CostUSD, ToolUSD: p.ToolUSD, AdjustUSD: p.AdjustUSD, PaidUSD: p.PaidUSD,
		UnansweredPromptTokens: p.UnansweredPromptTokens, UnansweredCompletionTokens: p.UnansweredCompletionTokens, Unpriced: model.UnpricedTokens(p.Unpriced),
	})
}

func toProviderUsage(u model.TokenUsage) providers.Usage {
	return providers.Usage{PromptTokens: u.PromptTokens, CompletionTokens: u.CompletionTokens, ReasoningTokens: u.ReasoningTokens, TotalTokens: u.TotalTokens, CostUSD: u.CostUSD, ToolUSD: u.ToolUSD, AdjustUSD: u.AdjustUSD, PaidUSD: u.PaidUSD, UnansweredPromptTokens: u.UnansweredPromptTokens, UnansweredCompletionTokens: u.UnansweredCompletionTokens, Unpriced: providers.UnpricedTokens(u.Unpriced)}
}
