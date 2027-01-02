package discovery

import (
	"context"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/providers"
)

// mergeSameProblem leaves one finding for each problem. An agent narrows a problem
// down step by step and can have every step confirmed: a site, then one payer at the
// site, then one person. Whether two such findings are one problem depends on what
// they mean, so the model says so. It can only join findings whose slices lie inside
// each other. The narrower one stays, and of two with the same slice the one that the
// model puts first, because it says more about the cause.
func (x *exploration) mergeSameProblem(ctx context.Context, found []Pattern) []Pattern {
	nested := func(a, b Pattern) bool {
		return len(a.Slice) >= len(b.Slice) && sliceContains(a.Slice, b.Slice)
	}
	overlap := false
	rows := make([]map[string]any, len(found))
	for i, a := range found {
		rows[i] = map[string]any{"id": criticID(i), "slice": a.Slice, "measure": a.Measure, "what": a.Mechanism, "statement": a.Statement}
		for j, b := range found {
			overlap = overlap || i != j && nested(a, b) && (a.Statement != "" || b.Statement != "")
		}
	}
	if !overlap || x.loop == nil || x.loop.Host == nil || x.loop.Host.WorkerProvider() == nil {
		return found
	}
	resp, err := budgetedComplete(ctx, x.loop.Host.WorkerProvider(), safeDiscoveryRequest(providers.Request{
		Purpose:             discoveryLoopPurpose,
		Instructions:        `These findings were confirmed in one dataset. Some describe the same problem at different widths or with another measure. Return JSON {"same": [["F1", "F3"]]} with one list for each problem that has more than one finding. Start each list with the finding that best explains why the problem happens, not the one that only shows a symptom of it. Different problems in the same place stay apart. When unsure, leave them apart.`,
		Snapshot:            map[string]any{"findings": rows},
		MaxTokens:           shortAnswerTokens,
		SkipTruncationRetry: true,
		Temperature:         x.req.Temperature,
		TemperatureSet:      x.req.TemperatureSet || x.req.Temperature != nil,
		Seed:                x.req.Seed,
	}), x.req.Budget)
	if err != nil {
		return found
	}
	src := resp.Parsed
	if src == nil {
		src = nestedPlanMap(resp.Text)
	}
	group, rank := map[string]int{}, map[string]int{}
	lists, _ := src["same"].([]any)
	for n, list := range lists {
		ids, _ := list.([]any)
		for place, id := range ids {
			name := strings.TrimSpace(fmt.Sprint(id))
			group[name], rank[name] = n+1, place
		}
	}
	gone := make([]bool, len(found))
	for i, a := range found {
		for j, b := range found {
			n := group[criticID(i)]
			if i == j || gone[i] || gone[j] || n == 0 || n != group[criticID(j)] || !nested(a, b) {
				continue
			}
			gone[j] = len(a.Slice) > len(b.Slice) || rank[criticID(i)] <= rank[criticID(j)]
		}
	}
	out := make([]Pattern, 0, len(found))
	for i, hit := range found {
		if !gone[i] {
			out = append(out, hit)
		}
	}
	return out
}
