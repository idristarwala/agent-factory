package obs

// Score records how a piece of work was judged, as the gen_ai.evaluation.result
// event of the OpenTelemetry GenAI conventions. source says who judged, when the
// span does not. value is a number, true or false
// (written as 1 and 0), or nil when the verdict has only a label.
func Score(span *Span, source, name string, value any, label string) {
	if passed, ok := value.(bool); ok {
		value = 0.0
		if passed {
			value = 1.0
		}
	}
	pairs := []any{"gen_ai.evaluation.name", name, "gen_ai.evaluation.score.value", value}
	if label != "" {
		pairs = append(pairs, "gen_ai.evaluation.score.label", label)
	}
	if source != "" {
		pairs = append(pairs, "agent_factory.score.source", source)
	}
	span.Event("gen_ai.evaluation.result", pairs...)
}
