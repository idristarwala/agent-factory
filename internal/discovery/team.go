package discovery

import (
	"fmt"
	"strings"
)

// teamIdeas is how many open ideas of the critic one agent starts with.
const teamIdeas = 4

// TeamContext is what an agent knows about the work of the others.
type TeamContext struct {
	// Findings are the latest entries on the shared board.
	Findings string
	// Tree is the shared tree of ideas. It is nil while the agents work alone.
	Tree *HypothesisTree
	// Settled ideas are not tested again.
	Settled []SettledIdea
	// Reviewed is set when a debate follows, so the single critic is not needed.
	Reviewed bool
}

// view is the part of a prompt about the others. It never takes more than an
// eighth of the prompt, so the agent's own work stays in it.
func (t *TeamContext) view(maxPromptTokens int) map[string]any {
	if t == nil || t.Tree == nil {
		return nil
	}
	if maxPromptTokens <= 0 {
		maxPromptTokens = DefaultPromptTokens
	}
	room := max(maxPromptTokens, minPromptTokens) / 8
	out := map[string]any{}
	if board := clipDiscoveryText(t.Findings, room*2); board != "" {
		out["board"] = board
	}
	if ideas := t.Tree.Summary(room / 2); ideas != nil {
		out["ideas"] = ideas
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// seed opens the critic's untested ideas in the agent's own ledger.
func (t *TeamContext) seed(ledger *discoveryLedger) {
	if t == nil || t.Tree == nil {
		return
	}
	rows := []any{}
	for _, node := range t.Tree.OpenIdeas(teamIdeas) {
		rows = append(rows, map[string]any{"statement": node.Statement, "slice": node.Slice, "measure": node.Measure})
	}
	ledger.open(rows, 0)
}

func (t *TeamContext) settled(hit Pattern) string {
	if t == nil {
		return ""
	}
	for _, old := range t.Settled {
		if sliceIdentity(old.Slice) != sliceIdentity(hit.Slice) || !strings.EqualFold(old.Measure, hit.Measure) || old.Basis != hit.Basis.identity() {
			continue
		}
		sameChange := old.LevelShift && hit.LevelShift && changeKind(old.Mechanism) == changeKind(hit.Mechanism)
		if strings.EqualFold(old.Mechanism, hit.Mechanism) || sameChange {
			return old.ID
		}
	}
	return ""
}

const teamPrompt = `
- team: what the other agents found and where each shared idea stands. "falsified" ideas were disproved: do not report them again, and do not test what the team has settled. Build on the rest: check whether a finding from another part of the data also holds here, look for what would contradict it, and follow the open ideas.`

// TablesOf names the tables whose rows a finding is about.
func TablesOf(hit Pattern, records []map[string]any) []string {
	seen := map[string]bool{}
	for _, rec := range records {
		if table := asString(rec["table"]); table != "" && !seen[table] && SliceMatches(hit.Slice, rec) {
			seen[table] = true
		}
	}
	return sortedKeys(seen)
}

// repeatedError tells an agent that the team already knows its answer.
func repeatedError(ids []string) error {
	return fmt.Errorf("the team already settled %s: look somewhere else, or return empty lists", strings.Join(ids, ", "))
}
