package engine_test

import (
	"encoding/json"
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

func TestAutonomousGovernanceArbiterResolvesApproval(t *testing.T) {
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		var message map[string]any
		finish := "stop"
		if conversationHas(messages, "arbiter") || n > 1 {
			message = map[string]any{"role": "assistant", "content": "continued after arbiter"}
		} else {
			message = toolCallMessage("c1", "await_approval", `{"kind":"human_approval","reason":"needs a person"}`)
			finish = "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
		})
	}))
	defer llm.Close()
	provider := providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "mock")
	f, err := engine.Open(filepath.Join(t.TempDir(), "auto.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	dir := writeGovernanceDomain(t, "autonomous")
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "item-auto", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.RunTurn(c.ID, "Please get approval")
	if err != nil {
		t.Fatal(err)
	}
	if got.Stopped == "deferred" {
		t.Fatalf("autonomous run stayed paused: %#v", got)
	}
	if got.Reply == "" {
		t.Fatalf("expected continuation: %#v", got)
	}
	pending, _ := f.ListDeferred("pending", c.ID)
	if len(pending) != 0 {
		t.Fatalf("pending deferred=%#v", pending)
	}
}

func TestPausedTurnReturnsDocumentedConflict(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": toolCallMessage("c1", "await_approval", `{"kind":"human_approval","reason":"needs a person"}`), "finish_reason": "tool_calls"}},
			"usage":   map[string]any{"prompt_tokens": 4, "completion_tokens": 2, "total_tokens": 6},
		})
	}))
	defer llm.Close()
	provider := providers.NewOpenAICompatible("openai-compatible", llm.URL, "k", "mock")
	f, err := engine.Open(filepath.Join(t.TempDir(), "pause.db"), provider, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	dir := writeGovernanceDomain(t, "human_governed")
	d, _, err := f.LoadDomain(dir, []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide"}}})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "item-pause", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	paused, err := f.RunTurn(c.ID, "need approval")
	if err != nil {
		t.Fatal(err)
	}
	if paused.Stopped != "deferred" {
		t.Fatalf("expected pause: %#v", paused)
	}
	_, err = f.RunTurn(c.ID, "customer follow-up")
	if err == nil {
		t.Fatal("expected paused turn error")
	}
	got, ok := engine.IsPausedTurn(err)
	if !ok || got.DeferredID == "" || got.Resolve == "" {
		t.Fatalf("paused error=%v %#v", err, got)
	}
}

func TestTauBenchDeferredPauseFixture(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("testdata", "taubench_deferred_pause.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		GovernanceMode string `json:"governance_mode"`
		Tool           string `json:"tool"`
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	if fixture.Tool != "await_approval" || fixture.GovernanceMode != "autonomous" {
		t.Fatalf("fixture=%#v", fixture)
	}
}

func writeGovernanceDomain(t *testing.T, mode string) string {
	t.Helper()
	dir := t.TempDir()
	body := "id: wave5-gov\ngoal: Exercise governance deferrals\ncase_definition: item\nallowed_answers: [done, cannot_answer]\nallowed_actions: [mark]\nauthorities:\n  owner: [decide, act, policy]\nspending_limit: 50\nh_max: 0.1\nexpert_time_limit: 10\ngovernance_mode: " + mode + "\n"
	if err := os.WriteFile(filepath.Join(dir, "domain.yaml"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("# Wave 5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}
