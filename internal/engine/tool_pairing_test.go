package engine_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestTauBenchTurn3StrictPairingContract(t *testing.T) {
	mcpBin := buildRetailMCP(t)
	var calls atomic.Int32
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		messages, _ := req["messages"].([]any)
		if err := strictMistralPairing(messages); err != "" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"Not the same number of function calls and responses: tool call(s) got no result before the next assistant message"}`))
			return
		}
		n := calls.Add(1)
		msg, finish := tauBenchTurn3Reply(n)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{"message": msg, "finish_reason": finish}},
			"usage":   map[string]any{"prompt_tokens": 8, "completion_tokens": 3, "total_tokens": 11},
		})
	}))
	defer llm.Close()
	f := openLiveFactory(t, llm.URL)
	domainDir := writeMCPDomain(t, mcpBin, 15)
	d, _, err := f.LoadDomain(domainDir, []model.Person{owner()})
	if err != nil {
		t.Fatal(err)
	}
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{DomainID: d.ID, ItemID: "order-o1", AutoAdvance: &auto})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunTurn(c.ID, "Hi, I need to exchange an item from a recent order."); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RunTurn(c.ID, "Order o1, the shirt."); err != nil {
		t.Fatal(err)
	}
	third, err := f.RunTurn(c.ID, "Please exchange it for the blue shirt.")
	if err != nil {
		t.Fatalf("turn 3 failed strict pairing: %v", err)
	}
	if third.Reply == "" {
		t.Fatal("turn 3 produced no reply")
	}
	view, err := f.CaseView(c.ID)
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(view["messages"])
	var stored []providers.Message
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	if err := providers.ValidateToolPairing(providers.NormalizeMessages(stored, false)); err != nil {
		t.Fatalf("stored conversation failed pairing: %v", err)
	}
}

func tauBenchTurn3Reply(n int32) (map[string]any, string) {
	switch n {
	case 1:
		return toolCallMsg("call_find_user", "find_user", `{"name":"Ada"}`), "tool_calls"
	case 2:
		return map[string]any{"role": "assistant", "content": "I found your account. Which order should I exchange?"}, "stop"
	case 3:
		return toolCallMsg("call_get_order", "get_order", `{"order_id":"o1"}`), "tool_calls"
	case 4:
		return toolCallMsg("call_get_order_again", "get_order", `{"order_id":"o1"}`), "tool_calls"
	case 5:
		return map[string]any{"role": "assistant", "content": "The shirt can be exchanged. Which color do you want?"}, "stop"
	default:
		return map[string]any{"role": "assistant", "content": "I can exchange the shirt for blue."}, "stop"
	}
}

func strictMistralPairing(messages []any) string {
	i := 0
	for i < len(messages) {
		msg, _ := messages[i].(map[string]any)
		role, _ := msg["role"].(string)
		if role == "system" {
			i++
			continue
		}
		calls, _ := msg["tool_calls"].([]any)
		if role == "assistant" && len(calls) > 0 {
			want := map[string]bool{}
			for _, item := range calls {
				call, _ := item.(map[string]any)
				id, _ := call["id"].(string)
				want[id] = true
			}
			i++
			for i < len(messages) {
				next, _ := messages[i].(map[string]any)
				if next["role"] != "tool" {
					break
				}
				id, _ := next["tool_call_id"].(string)
				delete(want, id)
				i++
			}
			if len(want) > 0 {
				return fmt.Sprintf("unpaired calls %v", want)
			}
			continue
		}
		if role == "tool" {
			return "orphan tool result"
		}
		i++
	}
	return ""
}
