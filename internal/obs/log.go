package obs

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
)

var (
	logMu     sync.Mutex
	logInited bool
)

// Setup installs a correlated slog default logger. JSON is used when
// AGENT_FACTORY_LOG_FORMAT=json; otherwise text. Safe to call more than once.
func Setup(w io.Writer) {
	logMu.Lock()
	defer logMu.Unlock()
	if w == nil {
		w = os.Stderr
	}
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("AGENT_FACTORY_LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	var inner slog.Handler
	if strings.EqualFold(strings.TrimSpace(os.Getenv("AGENT_FACTORY_LOG_FORMAT")), "json") {
		inner = slog.NewJSONHandler(w, opts)
	} else {
		inner = slog.NewTextHandler(w, opts)
	}
	slog.SetDefault(slog.New(&correlatingHandler{inner: inner}))
	logInited = true
}

// Logger returns the default logger with correlation attributes from ctx.
func Logger(ctx context.Context) *slog.Logger {
	ensureLog()
	return slog.Default()
}

func ensureLog() {
	logMu.Lock()
	defer logMu.Unlock()
	if logInited {
		return
	}
	opts := &slog.HandlerOptions{Level: slog.LevelInfo}
	slog.SetDefault(slog.New(&correlatingHandler{inner: slog.NewTextHandler(os.Stderr, opts)}))
	logInited = true
}

type correlatingHandler struct {
	inner slog.Handler
}

func (h *correlatingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *correlatingHandler) Handle(ctx context.Context, rec slog.Record) error {
	have := map[string]bool{}
	rec.Attrs(func(attr slog.Attr) bool {
		have[attr.Key] = true
		return true
	})
	if id := RequestID(ctx); id != "" && !have["request_id"] {
		rec.AddAttrs(slog.String("request_id", id))
	}
	if id := CaseID(ctx); id != "" && !have["case_id"] {
		rec.AddAttrs(slog.String("case_id", id))
	}
	if id := WorkID(ctx); id != "" && !have["work_id"] {
		rec.AddAttrs(slog.String("work_id", id))
	}
	if span := SpanFrom(ctx); span != nil && span.TraceID != "" {
		if !have["trace_id"] {
			rec.AddAttrs(slog.String("trace_id", span.TraceID))
		}
		if !have["span_id"] {
			rec.AddAttrs(slog.String("span_id", span.SpanID))
		}
	}
	return h.inner.Handle(ctx, rec)
}

func (h *correlatingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &correlatingHandler{inner: h.inner.WithAttrs(attrs)}
}

func (h *correlatingHandler) WithGroup(name string) slog.Handler {
	return &correlatingHandler{inner: h.inner.WithGroup(name)}
}
