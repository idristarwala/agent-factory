package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnswerFormatGoesWithTools(t *testing.T) {
	req := Request{Purpose: "turn", Tools: []ToolDef{{Type: "function", Function: ToolFunction{Name: "look"}}}, JSONSchemaName: "answer",
		JSONSchema: map[string]any{"type": "object", "properties": map[string]any{"verdict": map[string]any{"type": "string"}}}}
	for _, tc := range []struct{ name, kind, model, want string }{
		{"openai", "openai", "gpt-4.1", `"response_format":{"json_schema":{"name":"answer"`},
		{"openai", "openai", "gpt-6-luna", `"text":{"format":{"name":"answer"`},
		{"anthropic", "anthropic", "claude-haiku-5-5", `"output_config":{"format":{"schema":`},
		{"gemini", "gemini", "gemini-3.5-flash-lite", `"responseJsonSchema":{`},
		{"gemini", "gemini", "gemini-2.5-flash", ""},
		{"openai-compatible", "openai", "deepseek/x", ""},
	} {
		for _, stream := range []bool{false, true} {
			var bodies []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				bodies = append(bodies, string(raw))
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":{"message":"json_schema is not supported with tools"}}`)
			}))
			p := newHTTP(tc.name, srv.URL, "k", tc.model, tc.kind, defaultOptions())
			ask := p.completeUnguarded
			if stream {
				ask = func(ctx context.Context, req Request) (Response, error) { return p.Stream(ctx, req, func(string) {}) }
			}
			_, _ = ask(context.Background(), req)
			srv.Close()
			if len(bodies) == 0 || !strings.Contains(bodies[0], "look") {
				t.Fatalf("%s stream=%v: sent %v", tc.model, stream, bodies)
			}
			if got := strings.Contains(bodies[0], "verdict"); got != (tc.want != "") || !strings.Contains(bodies[0], tc.want) {
				t.Errorf("%s stream=%v: sent %s", tc.model, stream, bodies[0])
			}
			// A refusal is tried again with the tools and without the format.
			if tc.want != "" && (len(bodies) < 2 || strings.Contains(bodies[1], "verdict") || !strings.Contains(bodies[1], "look")) {
				t.Errorf("%s stream=%v: after the refusal sent %v", tc.model, stream, bodies[1:])
			}
		}
	}
}
