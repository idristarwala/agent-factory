package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func wantsTurnStream(r *http.Request) bool {
	if r.URL.Query().Get("stream") == "1" || strings.EqualFold(r.URL.Query().Get("stream"), "true") {
		return true
	}
	return strings.Contains(r.Header.Get("Accept"), "text/event-stream")
}

func (s *Server) streamTurn(w http.ResponseWriter, r *http.Request, caseID, text string) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, fmt.Errorf("streaming is not supported"))
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	writeSSE(w, flusher, "start", map[string]any{"case_id": caseID})
	s.Factory.SetTokenSink(caseID, func(delta string) {
		writeSSE(w, flusher, "token", map[string]any{"case_id": caseID, "delta": delta})
	})
	defer s.Factory.SetTokenSink(caseID, nil)
	result, err := s.Factory.RunTurn(caseID, text)
	if err != nil {
		payload := map[string]any{"error": err.Error()}
		if paused, ok := engine.IsPausedTurn(err); ok {
			payload["paused"] = true
			payload["deferred_id"] = paused.DeferredID
			payload["kind"] = paused.Kind
			payload["status"] = paused.Status
			payload["resolve"] = paused.Resolve
			payload["queued"] = false
		}
		writeSSE(w, flusher, "error", payload)
		return
	}
	writeSSE(w, flusher, "done", result)
}

func writeSSE(w http.ResponseWriter, flusher http.Flusher, event string, payload any) {
	raw, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, raw)
	flusher.Flush()
}
