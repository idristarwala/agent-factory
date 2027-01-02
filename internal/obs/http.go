package obs

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(code int) {
	w.code = code
	w.ResponseWriter.WriteHeader(code)
}

func routeTemplate(path string) string {
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if part == "" {
			continue
		}
		if looksLikeID(part) {
			parts[i] = "{id}"
		}
	}
	return strings.Join(parts, "/")
}

func looksLikeID(part string) bool {
	if len(part) >= 8 && strings.Contains(part, "-") {
		return true
	}
	for _, r := range part {
		if r >= '0' && r <= '9' {
			return true
		}
	}
	return false
}

// Unwrap lets http.ResponseController reach the connection's deadlines.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Middleware assigns request IDs, extracts W3C traceparent, starts a server
// span, and records HTTP request counts.
func Middleware(next http.Handler) http.Handler {
	ensureLog()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if reqID == "" {
			reqID = NewID()
		}
		ctx := WithRequestID(r.Context(), reqID)
		ctx = Extract(ctx, r.Header)
		ctx, span := Start(ctx, r.Method+" "+routeTemplate(r.URL.Path), WithKind(KindServer))
		span.Set("http.request.method", r.Method)
		span.Set("http.route", routeTemplate(r.URL.Path))
		defer span.End()
		w.Header().Set("X-Request-Id", reqID)
		if span.TraceID != "" {
			w.Header().Set(traceparentHeader, span.Traceparent())
		}
		sw := &statusWriter{ResponseWriter: w, code: 200}
		start := time.Now()
		next.ServeHTTP(sw, r.WithContext(ctx))
		if r.Pattern != "" {
			span.SetName(r.Pattern)
			span.Set("http.route", r.Pattern)
		}
		span.Set("http.response.status_code", sw.code)
		if sw.code >= 500 {
			span.Fail(strconv.Itoa(sw.code), http.StatusText(sw.code))
		}
		global.Inc("agent_factory_http_requests_total", r.Method, strconv.Itoa(sw.code))
		Logger(ctx).Debug("http request", "method", r.Method, "path", r.URL.Path, "status", sw.code, "duration_ms", time.Since(start).Milliseconds())
	})
}
