package obs

import "testing"

func TestTraceURLAcceptsOnlyAWebAddressWithATraceID(t *testing.T) {
	const id = "0af7651916cd43dd8448eb211c80319c"
	for template, want := range map[string]string{
		"": "",
		"http://localhost:16686/trace/{trace_id}":   "http://localhost:16686/trace/" + id,
		"https://traces.example.com/t?q={trace_id}": "https://traces.example.com/t?q=" + id,
		"https://traces.example.com/":               "",
		"javascript:alert('{trace_id}')":            "",
		"https:///{trace_id}":                       "",
	} {
		t.Setenv(traceURLEnv, template)
		if got := TraceURL(id); got != want {
			t.Errorf("template %q gives %q, want %q", template, got, want)
		}
	}
	t.Setenv(traceURLEnv, "https://traces.example.com/{trace_id}")
	if got := TraceURL("not-a-trace"); got != "" {
		t.Errorf("an invalid trace ID gives %q", got)
	}
}
