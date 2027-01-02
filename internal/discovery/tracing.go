package discovery

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
)

// traceDebate records what one debate decided. The reasons stay in the tree, because
// they quote the data.
func traceDebate(span *obs.Span, in DebateInput, result DebateResult, err error) {
	ruled := 0
	for _, node := range in.Tree.Nodes {
		for _, item := range node.Evidence {
			if item.Round != in.Round || item.Kind != "ruling" && item.Kind != "falsification" {
				continue
			}
			verdict := node.Ruling
			if node.State == model.HypothesisNodeFalsified {
				verdict = node.State
			}
			ruled++
			obs.Score(span, item.Actor, "finding_promoted", verdict == model.RulingPromote, verdict)
			break
		}
	}
	span.Set("agent_factory.debate.rulings", ruled)
	span.Set("agent_factory.debate.calls", len(result.Calls))
	if result.Direction != "" {
		span.Set("agent_factory.arbiter_verdict", result.Direction)
	}
	span.FailErr(err)
	span.End()
}
