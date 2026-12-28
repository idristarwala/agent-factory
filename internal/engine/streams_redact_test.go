package engine

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestEventStreamsRedactSecrets(t *testing.T) {
	f, err := Open(filepath.Join(t.TempDir(), "redact-streams.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	secret := "MARKED_SECRET_STREAM_TOKEN"
	f.event("model_call", map[string]any{
		"api_key": secret,
		"token":   secret,
		"note":    "ok",
		"nested":  map[string]any{"authorization": "Bearer " + secret},
	})
	msgs, err := f.Store.ListStreamMessages(StreamEventsID(), 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) == 0 {
		t.Fatal("expected event stream messages")
	}
	for _, msg := range msgs {
		if strings.Contains(msg.Body, secret) {
			t.Fatalf("stream_messages leaked secret: %s", msg.Body)
		}
	}
	got, err := f.StreamsBackend().Read(context.Background(), StreamEventsID(), "-1", 100)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(got.Body), secret) {
		t.Fatalf("SSE/read body leaked secret: %s", got.Body)
	}
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range events {
		raw, _ := json.Marshal(ev.Body)
		if strings.Contains(string(raw), secret) {
			t.Fatalf("events table leaked secret: %s", raw)
		}
	}
}
