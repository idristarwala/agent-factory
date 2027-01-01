package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAStreamedReplyAtItsLimitIsCutOff(t *testing.T) {
	for _, tc := range []struct{ kind, text, end, limit, done string }{
		{"openai", `{"choices":[{"delta":{"content":"Half"}}]}`, `{"choices":[{"delta":{},"finish_reason":"REASON"}]}`, "length", "stop"},
		{"anthropic", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Half"}}`, `{"type":"message_delta","delta":{"stop_reason":"REASON"}}`, "max_tokens", "end_turn"},
		{"gemini", `{"candidates":[{"content":{"parts":[{"text":"Half"}]}}]}`, `{"candidates":[{"finishReason":"REASON"}]}`, "MAX_TOKENS", "STOP"},
	} {
		for reason, cut := range map[string]bool{tc.limit: true, tc.done: false} {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/event-stream")
				_, _ = io.WriteString(w, "data: "+tc.text+"\n\ndata: "+strings.Replace(tc.end, "REASON", reason, 1)+"\n\n")
			}))
			resp, err := newHTTP(tc.kind, srv.URL, "k", "m", tc.kind, defaultOptions()).Stream(context.Background(),
				Request{Purpose: "turn", Messages: []Message{{Role: "user", Content: "Go"}}}, func(string) {})
			srv.Close()
			if err != nil || resp.Text != "Half" || resp.Truncated != cut || resp.FinishReason == "" {
				t.Errorf("%s %s: %+v, %v", tc.kind, reason, resp, err)
			}
		}
	}
}
