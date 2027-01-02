package obs

import (
	"encoding/json"
	"regexp"
	"strings"
	"unicode/utf8"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"github.com/idristarwala/agent-factory/internal/redact"
)

const (
	maxAttributeBytes   = 4 * 1024
	defaultContentBytes = 16 * 1024
	// maxScanBytes bounds the redaction work on one value. It is far above what
	// is kept, so a secret cut in two at this edge is never exported.
	maxScanBytes = 1 << 20

	droppedContent = "[dropped: redaction failed]"
	redactedMark   = "[redacted]"
)

var personalPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\b[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}\b`),
	regexp.MustCompile(`(?:\+\d{1,3}[\s.\-]?)?\(?\b\d{3}\)?[\s.\-]\d{3}[\s.\-]\d{4}\b`),
	regexp.MustCompile(`\+\d{8,15}\b`),
	regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`),
}

var cardPattern = regexp.MustCompile(`\b(?:\d[ \-]?){12,18}\d\b`)

// redactText is a variable so that a test can make redaction fail.
var redactText = redact.Text

func scrubPersonal(text string) string {
	for _, p := range personalPatterns {
		text = p.ReplaceAllString(text, redactedMark)
	}
	return cardPattern.ReplaceAllStringFunc(text, func(match string) string {
		if luhn(match) {
			return redactedMark
		}
		return match
	})
}

func luhn(text string) bool {
	sum, double := 0, false
	for i := len(text) - 1; i >= 0; i-- {
		if text[i] < '0' || text[i] > '9' {
			continue
		}
		n := int(text[i] - '0')
		if double {
			if n *= 2; n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}
	return sum%10 == 0
}

// scrubText removes secrets and personal data. When redaction fails, the text is
// dropped and never exported raw.
func scrubText(text string) (out string) {
	defer func() {
		if recover() != nil {
			out = droppedContent
		}
	}()
	if text == "" {
		return ""
	}
	if len(text) > maxScanBytes {
		text = text[:maxScanBytes]
	}
	return scrubPersonal(redactText(strings.ToValidUTF8(text, "")))
}

func clip(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for len(text) > 0 {
		if r, size := utf8.DecodeLastRuneInString(text); r != utf8.RuneError || size > 1 {
			break
		}
		text = text[:len(text)-1]
	}
	return text + "...[truncated]"
}

var contentKeys = map[attribute.Key]bool{
	"gen_ai.input.messages": true, "gen_ai.output.messages": true, "gen_ai.system_instructions": true,
	"gen_ai.tool.call.arguments": true, "gen_ai.tool.call.result": true,
}

// Content prepares a prompt, a reply or tool data for a span. Every string is
// redacted before encoding, because escaping could hide a secret's shape. It
// returns an empty string when redaction fails.
func Content(value any) (out string) {
	defer func() {
		if recover() != nil {
			out = ""
		}
	}()
	raw, err := json.Marshal(scrubValue(redact.Value(value), 0))
	if err != nil {
		return ""
	}
	return string(raw)
}

func scrubValue(v any, depth int) any {
	if depth > 32 {
		return droppedContent
	}
	switch t := v.(type) {
	case string:
		// Text that is itself JSON is redacted by key as well.
		if trimmed := strings.TrimSpace(t); len(trimmed) > 1 && len(trimmed) <= maxScanBytes && (trimmed[0] == '{' || trimmed[0] == '[') {
			var nested any
			if json.Unmarshal([]byte(trimmed), &nested) == nil {
				if raw, err := json.Marshal(scrubValue(redact.Value(nested), depth+1)); err == nil {
					return string(raw)
				}
			}
		}
		return scrubText(t)
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			out[scrubText(k)] = scrubValue(item, depth+1)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			out[i] = scrubValue(item, depth+1)
		}
		return out
	}
	return v
}

func scrubAttributes(in []attribute.KeyValue) []attribute.KeyValue {
	out := make([]attribute.KeyValue, 0, len(in))
	for _, kv := range in {
		limit := maxAttributeBytes
		if contentKeys[kv.Key] {
			limit = envInt("AGENT_FACTORY_TRACE_CONTENT_MAX_BYTES", defaultContentBytes)
		}
		switch kv.Value.Type() {
		case attribute.STRING:
			kv = attribute.String(string(kv.Key), clip(scrubText(kv.Value.AsString()), limit))
		case attribute.STRINGSLICE:
			values := append([]string{}, kv.Value.AsStringSlice()...)
			for i := range values {
				values[i] = clip(scrubText(values[i]), limit)
			}
			kv = attribute.StringSlice(string(kv.Key), values)
		case attribute.BOOL, attribute.INT64, attribute.FLOAT64, attribute.BOOLSLICE, attribute.INT64SLICE, attribute.FLOAT64SLICE:
		default:
			continue
		}
		out = append(out, kv)
	}
	return out
}

// safeSpan is a finished span with everything a person could have typed
// redacted. It is the only form in which a span reaches an exporter.
type safeSpan struct {
	sdktrace.ReadOnlySpan
	name   string
	attrs  []attribute.KeyValue
	events []sdktrace.Event
	links  []sdktrace.Link
	status sdktrace.Status
	res    *resource.Resource
	sc     trace.SpanContext
}

func newSafeSpan(span sdktrace.ReadOnlySpan, res *resource.Resource) *safeSpan {
	s := &safeSpan{
		ReadOnlySpan: span, name: clip(scrubText(span.Name()), 256), attrs: scrubAttributes(span.Attributes()),
		status: span.Status(), res: res,
		// A trace kept for its error was not sampled, and the batch processor
		// skips those.
		sc: span.SpanContext().WithTraceFlags(span.SpanContext().TraceFlags() | trace.FlagsSampled),
	}
	s.status.Description = clip(scrubText(s.status.Description), maxAttributeBytes)
	for _, event := range span.Events() {
		event.Name = clip(scrubText(event.Name), 256)
		event.Attributes = scrubAttributes(event.Attributes)
		s.events = append(s.events, event)
	}
	for _, link := range span.Links() {
		link.Attributes = scrubAttributes(link.Attributes)
		s.links = append(s.links, link)
	}
	return s
}

func (s *safeSpan) Name() string                     { return s.name }
func (s *safeSpan) Attributes() []attribute.KeyValue { return s.attrs }
func (s *safeSpan) Events() []sdktrace.Event         { return s.events }
func (s *safeSpan) Links() []sdktrace.Link           { return s.links }
func (s *safeSpan) Status() sdktrace.Status          { return s.status }
func (s *safeSpan) Resource() *resource.Resource     { return s.res }
func (s *safeSpan) SpanContext() trace.SpanContext   { return s.sc }
