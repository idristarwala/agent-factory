package api

import (
	"net/http"
	"time"
)

// streamWriteTimeout is how long one write to a live stream may take.
const streamWriteTimeout = 30 * time.Second

// liveStream writes a response that stays open. The server's write timeout
// covers a whole request, so it would cut a live stream off. Here each write gets
// its own limit, so a client that stops reading still loses its connection.
type liveStream struct {
	http.ResponseWriter
	control *http.ResponseController
}

// openStream sends the headers of a server-sent event stream. It reports false
// after answering the request when the connection cannot stream.
func openStream(w http.ResponseWriter) (*liveStream, bool) {
	if _, ok := w.(http.Flusher); !ok {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "streaming is not supported"})
		return nil, false
	}
	s := &liveStream{ResponseWriter: w, control: http.NewResponseController(w)}
	// A test recorder has no deadline to clear, so the error does not matter.
	_ = s.control.SetWriteDeadline(time.Time{})
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	s.Flush()
	return s, true
}

func (s *liveStream) Write(p []byte) (int, error) {
	defer s.limitWrite()()
	return s.ResponseWriter.Write(p)
}

func (s *liveStream) Flush() {
	defer s.limitWrite()()
	_ = s.control.Flush()
}

func (s *liveStream) limitWrite() func() {
	_ = s.control.SetWriteDeadline(time.Now().Add(streamWriteTimeout))
	return func() { _ = s.control.SetWriteDeadline(time.Time{}) }
}
