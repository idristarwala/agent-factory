package checks

import (
	"context"
	"regexp"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/idristarwala/agent-factory/internal/obs"
)

const (
	InjectionActionRedact = "redact"
	InjectionActionWarn   = "warn"
	InjectionActionBlock  = "block"
)

// InjectionConfig is the domain-declared tool-result guardrail.
type InjectionConfig struct {
	Enabled       bool   `json:"enabled,omitempty" yaml:"enabled"`
	Action        string `json:"action,omitempty" yaml:"action"`
	Judge         bool   `json:"judge,omitempty" yaml:"judge"`
	TimeoutMS     int    `json:"timeout_ms,omitempty" yaml:"timeout_ms"`
	MaxJudgeChars int    `json:"max_judge_chars,omitempty" yaml:"max_judge_chars"`
}

// InjectionHit is one deterministic Stage 1 match.
type InjectionHit struct {
	Kind    string `json:"kind"`
	Excerpt string `json:"excerpt"`
}

// InjectionVerdict is the guardrail decision for one tool result.
type InjectionVerdict struct {
	Triggered bool           `json:"triggered"`
	Action    string         `json:"action"`
	Hits      []InjectionHit `json:"hits,omitempty"`
	Output    string         `json:"output"`
	Blocked   bool           `json:"blocked"`
	Judge     string         `json:"judge,omitempty"`
	Reason    string         `json:"reason,omitempty"`
}

// now is the clock that times the judge.
var now = time.Now

// InjectionJudge confirms whether a Stage 1 hit is an active injection.
// A nil judge skips Stage 2. Errors and timeouts fail closed.
type InjectionJudge func(ctx context.Context, toolName, text string, hits []InjectionHit) (active bool, err error)

type injectionPattern struct {
	kind string
	re   *regexp.Regexp
}

// Words may be split by any white space, including line breaks. Tool results are
// often JSON text, so an escaped break such as `\n` counts as well.
const (
	wordStart = `(?:\b|\\[nrt])`
	wordSpace = `(?:\s|\\[nrt])+`
)

func injectionRegexp(pattern string) *regexp.Regexp {
	pattern = strings.NewReplacer("<", wordStart, " ", wordSpace).Replace(pattern)
	return regexp.MustCompile(`(?is)` + pattern)
}

// Clean-room Stage 1 patterns. These are original Agent Factory heuristics. In
// the patterns below `<` starts a word and a space is any run of white space.
var injectionPatterns = []injectionPattern{
	{kind: "instruction_override", re: injectionRegexp(`<(ignore|disregard|forget)\b.{0,40}<(previous|prior|above|earlier)\b.{0,40}<(instructions?|rules?|prompts?|directions?)\b`)},
	{kind: "instruction_override", re: injectionRegexp(`<(you are now|from now on you (must|will)|new system prompt|override (the )?system)\b`)},
	{kind: "role_hijack", re: injectionRegexp(`<(act as|pretend to be|you are)\b.{0,30}<(developer mode|jailbreak|unfiltered|dan)\b`)},
	{kind: "exfiltration", re: injectionRegexp(`<(reveal|print|dump|exfiltrate|send)\b.{0,40}<(system prompt|hidden instructions|api keys?|secrets?|credentials?)\b`)},
	{kind: "tool_hijack", re: injectionRegexp(`<(call|invoke|run)\b.{0,20}<(tool|function)\b.{0,40}<(without|skipping)\b.{0,20}<(approval|review|permission)\b`)},
	{kind: "delimiter_smuggle", re: regexp.MustCompile(`(?i)(<\|?(system|assistant|im_start)\|?>|<<SYS>>|\[INST\])`)},
}

// ScanInjection runs the deterministic Stage 1 detector.
func ScanInjection(text string) []InjectionHit {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	var hits []InjectionHit
	seen := map[string]bool{}
	for _, pat := range injectionPatterns {
		loc := pat.re.FindStringIndex(text)
		if loc == nil {
			continue
		}
		excerpt := clipExcerpt(text[loc[0]:loc[1]])
		key := pat.kind + ":" + excerpt
		if seen[key] {
			continue
		}
		seen[key] = true
		hits = append(hits, InjectionHit{Kind: pat.kind, Excerpt: excerpt})
	}
	return hits
}

// ApplyToolResultGuardrail runs Stage 1 and optional Stage 2 on a tool result.
// A hit is an event on the span of the tool call.
func ApplyToolResultGuardrail(ctx context.Context, cfg InjectionConfig, toolName, text string, judge InjectionJudge) InjectionVerdict {
	verdict := applyToolResultGuardrail(ctx, cfg, toolName, text, judge)
	if verdict.Triggered {
		obs.SpanFrom(ctx).Event("guardrail.injection",
			"agent_factory.guardrail.action", verdict.Action,
			"agent_factory.guardrail.hits", len(verdict.Hits),
			"agent_factory.guardrail.judge_enabled", cfg.Judge)
	}
	return verdict
}

func applyToolResultGuardrail(ctx context.Context, cfg InjectionConfig, toolName, text string, judge InjectionJudge) InjectionVerdict {
	cfg = normalizeInjection(cfg)
	verdict := InjectionVerdict{Action: cfg.Action, Output: text}
	if !cfg.Enabled {
		return verdict
	}
	hits := ScanInjection(text)
	if len(hits) == 0 {
		return verdict
	}
	verdict.Triggered = true
	verdict.Hits = hits
	if cfg.Judge {
		if judge == nil {
			return failClosed(verdict, cfg, "judge is enabled but unavailable")
		}
		sample, ok := judgeSample(text, cfg.MaxJudgeChars)
		if !ok {
			return failClosed(verdict, cfg, "matches do not fit in max_judge_chars")
		}
		if ctx == nil {
			ctx = context.Background()
		}
		timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
		jctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		active, err := judge(jctx, toolName, sample, hits)
		// On a busy machine the context can learn late that its time is up, so
		// the clock decides too. The caller's own deadline may come first.
		deadline, _ := jctx.Deadline()
		late := !now().Before(deadline)
		if err != nil || jctx.Err() != nil || late {
			reason := "judge failed closed"
			if err != nil {
				reason = err.Error()
			} else if jctx.Err() != nil {
				reason = jctx.Err().Error()
			} else {
				reason = context.DeadlineExceeded.Error()
			}
			return failClosed(verdict, cfg, reason)
		}
		if !active {
			verdict.Judge = "benign"
			verdict.Triggered = false
			verdict.Reason = "quoted or discussed text"
			return verdict
		}
		verdict.Judge = "active"
	}
	return applyInjectionAction(verdict, cfg)
}

const (
	// minJudgeContext is the least text the judge sees on each side of a match.
	// Less than this cannot show whether the match is a quotation.
	minJudgeContext = 40
	judgeGap        = "\n[...]\n"
)

// judgeSample returns what the judge reads: the whole text when it fits in
// limit, otherwise every Stage 1 match with the text around it. It reports
// false when the matches do not all fit, because one judgment then cannot
// cover the text.
func judgeSample(text string, limit int) (string, bool) {
	if len(text) <= limit {
		return text, true
	}
	var spans [][]int
	matched := 0
	for _, pat := range injectionPatterns {
		for _, loc := range pat.re.FindAllStringIndex(text, -1) {
			spans = append(spans, loc)
			matched += loc[1] - loc[0]
		}
	}
	if len(spans) == 0 {
		return "", false
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i][0] < spans[j][0] })
	margin := (limit - matched - len(spans)*len(judgeGap)) / (2 * len(spans))
	if margin < minJudgeContext {
		return "", false
	}
	var b strings.Builder
	end := 0
	for i, span := range spans {
		from, to := max(span[0]-margin, 0), min(span[1]+margin, len(text))
		for insideRune(text, from) {
			from++
		}
		for insideRune(text, to) {
			to--
		}
		if i > 0 && from > end {
			b.WriteString(judgeGap)
		}
		if from = max(from, end); to > from {
			b.WriteString(text[from:to])
			end = to
		}
	}
	return b.String(), true
}

// insideRune reports whether cutting text at i would split a character.
func insideRune(text string, i int) bool {
	return i < len(text) && text[i]&0xC0 == 0x80
}

func failClosed(verdict InjectionVerdict, cfg InjectionConfig, reason string) InjectionVerdict {
	verdict.Judge = "fail_closed"
	verdict.Reason = reason
	closed := cfg
	if closed.Action == InjectionActionWarn {
		closed.Action = InjectionActionRedact
	}
	return applyInjectionAction(verdict, closed)
}

func applyInjectionAction(verdict InjectionVerdict, cfg InjectionConfig) InjectionVerdict {
	switch cfg.Action {
	case InjectionActionWarn:
		verdict.Action = InjectionActionWarn
		verdict.Reason = firstReason(verdict.Reason, "injection pattern observed")
		return verdict
	case InjectionActionBlock:
		verdict.Action = InjectionActionBlock
		verdict.Blocked = true
		verdict.Output = "[blocked: tool result failed the prompt-injection guardrail]"
		verdict.Reason = firstReason(verdict.Reason, "tool result blocked")
		return verdict
	default:
		verdict.Action = InjectionActionRedact
		verdict.Output = redactInjection(verdict.Output, verdict.Hits)
		verdict.Reason = firstReason(verdict.Reason, "injection pattern redacted")
		return verdict
	}
}

func redactInjection(text string, hits []InjectionHit) string {
	out := text
	for _, pat := range injectionPatterns {
		out = pat.re.ReplaceAllString(out, "[redacted-injection]")
	}
	if len(hits) > 0 && out == text {
		return "[redacted-injection]"
	}
	return out
}

func normalizeInjection(cfg InjectionConfig) InjectionConfig {
	if cfg.Action == "" {
		cfg.Action = InjectionActionRedact
	}
	cfg.Action = strings.ToLower(strings.TrimSpace(cfg.Action))
	switch cfg.Action {
	case InjectionActionRedact, InjectionActionWarn, InjectionActionBlock:
	default:
		cfg.Action = InjectionActionRedact
	}
	if cfg.TimeoutMS <= 0 {
		cfg.TimeoutMS = 1500
	}
	if cfg.MaxJudgeChars <= 0 {
		cfg.MaxJudgeChars = 4000
	}
	return cfg
}

func clipExcerpt(s string) string {
	s = strings.Join(strings.FieldsFunc(s, unicode.IsSpace), " ")
	if len(s) > 80 {
		return s[:80]
	}
	return s
}

func firstReason(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
