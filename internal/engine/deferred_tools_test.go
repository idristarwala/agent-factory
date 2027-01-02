package engine_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestDeferredToolPauseResumeAndCheckpointReplay(t *testing.T) {
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		var message map[string]any
		finish := "stop"
		switch {
		case conversationHas(messages, `"approved"`) || conversationHas(messages, "approved"):
			message = map[string]any{"role": "assistant", "content": "approval recorded"}
		case n == 1:
			message = toolCallMessage("c1", "await_approval", `{"kind":"human_approval","reason":"needs a person"}`)
			finish = "tool_calls"
		default:
			message = map[string]any{"role": "assistant", "content": "approval recorded"}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
		})
	}))
	defer llm.Close()

	db := filepath.Join(t.TempDir(), "deferred.db")
	provider := providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "mock")
	f, err := engine.Open(db, provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	dir := writeWave13Domain(t)
	d, _, err := f.LoadDomain(dir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "item-def", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	paused, err := f.RunTurn(c.ID, "Please get approval")
	if err != nil {
		t.Fatal(err)
	}
	if paused.Stopped != "deferred" || paused.Deferred == nil {
		t.Fatalf("expected deferred pause, got %#v", paused)
	}
	pending, err := f.ListDeferred("pending", c.ID)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%#v %v", pending, err)
	}
	_ = f.Close()

	f, err = engine.Open(db, provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	resumed, err := f.ResolveDeferred(pending[0].ID, "owner-1", model.DeferredToolResult{Approved: true, Output: map[string]any{"note": "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if resumed.Reply == "" || resumed.Stopped == "deferred" {
		t.Fatalf("resume=%#v", resumed)
	}
}

func TestStepPersistenceAvoidsDuplicateToolSideEffects(t *testing.T) {
	var toolish atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		var message map[string]any
		finish := "stop"
		if conversationHas(messages, "search_capabilities") || conversationHasRole(messages, "tool") {
			message = map[string]any{"role": "assistant", "content": "done"}
		} else {
			toolish.Add(1)
			message = toolCallMessage("c1", "search_capabilities", `{"query":"x"}`)
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 3, "completion_tokens": 1, "total_tokens": 4},
		})
	}))
	defer llm.Close()
	db := filepath.Join(t.TempDir(), "steps.db")
	provider := providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "mock")
	f, err := engine.Open(db, provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	f.CrashAfterSteps = 1
	dir := writeWave13Domain(t)
	d, _, err := f.LoadDomain(dir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "item-step", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunTurn(c.ID, "search"); err == nil {
		t.Fatal("expected simulated crash")
	}
	_ = f.Close()

	f, err = engine.Open(db, provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	before := toolish.Load()
	got, err := f.RunTurn(c.ID, "search")
	if err != nil {
		t.Fatal(err)
	}
	if got.Reply == "" {
		t.Fatalf("resume reply empty: %#v", got)
	}
	if toolish.Load() != before {
		t.Fatalf("tool was reissued after crash: before=%d after=%d", before, toolish.Load())
	}
}

func conversationHasRole(messages []any, role string) bool {
	for _, item := range messages {
		msg, _ := item.(map[string]any)
		if fmt.Sprint(msg["role"]) == role {
			return true
		}
	}
	return false
}

func writeWave13Domain(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	body := `id: wave13-loop
goal: Exercise deferred tools and checkpoints
case_definition: item
allowed_answers: [done, cannot_answer]
allowed_actions: [mark]
authorities:
  owner: [decide, act, policy]
spending_limit: 50
h_max: 0.1
expert_time_limit: 10
governance_mode: hybrid
`
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Wave 13\nPause for approval when asked.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
