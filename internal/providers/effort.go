package providers

import (
	"regexp"
	"strconv"
	"strings"
)

var claudeID = regexp.MustCompile(`claude-(opus|sonnet|haiku|fable|mythos)-(\d+)(?:[-.](\d{1,2}))?(?:[-@:]|$)`)

// claudeVersion splits a Claude model id. It reports false for a model from
// before adaptive thinking.
func claudeVersion(model string) (family string, major, minor int, adaptive bool) {
	m := claudeID.FindStringSubmatch(strings.ToLower(model))
	if m == nil {
		return "", 0, 0, false
	}
	major, _ = strconv.Atoi(m[2])
	minor, _ = strconv.Atoi(m[3])
	return m[1], major, minor, major > 4 || (major == 4 && minor >= 6)
}

// claudeThinking puts the reasoning effort on a Claude request. Models from
// before adaptive thinking ignore it: they take a token budget instead, and
// then refuse tool results that come back without their reasoning.
func claudeThinking(payload map[string]any, model, effort string) {
	family, major, minor, adaptive := claudeVersion(model)
	if !adaptive || effort == "" {
		return
	}
	from := func(wantMajor, wantMinor int) bool {
		return major > wantMajor || (major == wantMajor && minor >= wantMinor)
	}
	switch strings.ToLower(effort) {
	case "none":
		// The newest models always think, so the least effort stands in for none.
		if !from(5, 0) || (major == 5 && minor == 0 && (family == "opus" || family == "sonnet")) || (family == "haiku" && !from(5, 6)) {
			payload["thinking"] = map[string]any{"type": "disabled"}
			return
		}
		effort = "low"
	case "minimal":
		effort = "low"
	case "xhigh":
		if !from(4, 7) {
			effort = "high"
		}
	}
	payload["thinking"] = map[string]any{"type": "adaptive"}
	config, _ := payload["output_config"].(map[string]any)
	if config == nil {
		config = map[string]any{}
		payload["output_config"] = config
	}
	config["effort"] = strings.ToLower(effort)
}

// geminiThinking turns the reasoning effort into Gemini's thinkingConfig, or
// nil when there is nothing to send. Gemini 3 and newer take a level. Gemini
// 2.5 takes a token budget, which stays within half of the reply's limit
// because thinking counts toward it.
func geminiThinking(model, effort string, limit int) map[string]any {
	effort = strings.ToLower(effort)
	if effort == "" {
		return nil
	}
	if ofFamily(model, "gemini-2.5-pro", "gemini-2.5-flash") {
		budget := map[string]int{"none": 0, "minimal": 1024, "low": 1024, "medium": 8192, "high": 24576, "xhigh": 24576}[effort]
		budget = min(budget, limit/2)
		if ofFamily(model, "gemini-2.5-pro") {
			budget = max(budget, 128)
		} else if budget > 0 {
			budget = max(budget, 512)
		}
		return map[string]any{"thinkingBudget": budget}
	}
	if !ofFamily(model, "gemini-3", "gemini-4") {
		return nil
	}
	switch effort {
	case "none", "minimal":
		effort = "low"
		if ofFamily(model, "gemini-3-flash", "gemini-3.1-flash", "gemini-3.5-flash", "gemini-3.6-flash") {
			effort = "minimal"
		}
	case "medium":
		if ofFamily(model, "gemini-3-pro") {
			effort = "high"
		}
	case "xhigh":
		effort = "high"
	}
	return map[string]any{"thinkingLevel": effort}
}

// grokEffort is the nearest level a Grok model accepts. Only Grok 4.3 can stop
// reasoning, and the others refuse "none".
func grokEffort(model, effort string) string {
	effort = strings.ToLower(effort)
	if effort == "minimal" {
		effort = "low"
	}
	if ofFamily(model, "grok-4.3") {
		if effort == "high" || effort == "xhigh" {
			effort = "medium"
		}
		return effort
	}
	if effort == "none" {
		return "low"
	}
	if effort == "xhigh" && !ofFamily(model, "grok-4.6", "grok-4.7") {
		return "high"
	}
	return effort
}
