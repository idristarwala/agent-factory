package obs

import (
	"net/url"
	"os"
	"strings"
)

const (
	traceURLEnv         = "AGENT_FACTORY_TRACE_URL_TEMPLATE"
	traceURLPlaceholder = "{trace_id}"
)

// TraceURL is the page of a trace in the operator's trace viewer, built from
// AGENT_FACTORY_TRACE_URL_TEMPLATE. It is empty when the template is unset or
// is not an http or https address that holds {trace_id}.
func TraceURL(traceID string) string {
	template := strings.TrimSpace(os.Getenv(traceURLEnv))
	if !ValidTraceID(traceID) || !validTraceURLTemplate(template) {
		return ""
	}
	return strings.ReplaceAll(template, traceURLPlaceholder, traceID)
}

func validTraceURLTemplate(template string) bool {
	if !strings.Contains(template, traceURLPlaceholder) {
		return false
	}
	parsed, err := url.Parse(strings.ReplaceAll(template, traceURLPlaceholder, "0"))
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}
