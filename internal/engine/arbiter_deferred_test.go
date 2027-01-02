package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

var approveVerdict = map[string]any{"verdict": "approve", "reason": "the evidence supports it", "confidence": 0.9}

func deferredDecision(t *testing.T, f *Factory, d model.Domain, caseID string) map[string]any {
	t.Helper()
	_, out, resumed, err := f.runtimeRunner().HandleDeferredPause(context.Background(), model.Case{ID: caseID, DomainID: d.ID}, d, "run-1", 1,
		providers.ToolCall{ID: "t-refund", Function: providers.ToolCallFunction{Name: "refund", Arguments: `{"amount":5}`}},
		map[string]any{"deferred": true, "kind": model.DeferredKindHumanApproval, "arbiter": "approve", "reason": "customer asked"})
	if err != nil || !resumed {
		t.Fatalf("resumed=%v err=%v", resumed, err)
	}
	return out
}

func TestAutonomousDeferredApprovalCallsTheArbiter(t *testing.T) {
	f := openTrustFactory(t)
	fake := &arbiterFake{verdict: approveVerdict}
	f.ArbiterProvider = fake
	d := defineArbiterDomain(t, f, "", model.ArbiterConfig{OfflineVerdict: "reject"})
	out := deferredDecision(t, f, d, "c-ok")
	if out["approved"] != true || fake.calls != 1 {
		t.Fatalf("out=%#v calls=%d", out, fake.calls)
	}
	snap := fake.lastReq.Snapshot
	action, _ := snap["proposed_action"].(map[string]any)
	request, _ := snap["approval_request"].(map[string]any)
	if fmt.Sprint(action["subject"]) != "refund" || !strings.Contains(fmt.Sprint(action["parameters"]), "amount:5") || request["reason"] != "customer asked" {
		t.Fatalf("arbiter did not see the call: %#v", snap)
	}
	if _, told := request["arbiter"]; told {
		t.Fatalf("the payload's own verdict reached the arbiter: %#v", request)
	}
	rec := lastArbiterReceipt(t, f, "c-ok")
	if !rec.Approved || rec.ToolCallID != "t-refund" || rec.CostUSD <= 0 || rec.ID != out["receipt_id"] {
		t.Fatalf("receipt=%#v", rec)
	}
}

func TestAutonomousDeferredApprovalFailsClosed(t *testing.T) {
	for name, fake := range map[string]*arbiterFake{
		"no provider": nil,
		"rejects":     {verdict: map[string]any{"verdict": "reject", "reason": "no", "confidence": 0.9}},
		"error":       {err: fmt.Errorf("gateway down")},
		"timeout":     {wait: true},
		"garbage":     {text: "approve"},
		"truncated":   {truncated: true, verdict: approveVerdict},
	} {
		t.Run(name, func(t *testing.T) {
			f := openTrustFactory(t)
			f.ArbiterTimeout = 20 * time.Millisecond
			if fake != nil {
				f.ArbiterProvider = fake
			}
			d := defineArbiterDomain(t, f, "", model.ArbiterConfig{})
			if out := deferredDecision(t, f, d, "c-no"); out["approved"] != false {
				t.Fatalf("approved without a clear verdict: %#v", out)
			}
			if fake != nil && fake.calls != 1 {
				t.Fatalf("arbiter calls=%d", fake.calls)
			}
			if rec := lastArbiterReceipt(t, f, "c-no"); rec.Approved || rec.Reason == "" {
				t.Fatalf("receipt=%#v", rec)
			}
		})
	}
}

func TestExpiredApprovalCallsTheArbiter(t *testing.T) {
	for _, tc := range []struct {
		name     string
		arbiter  *arbiterFake
		lostCall bool
		want     bool
		calls    int
	}{
		{name: "approve", arbiter: &arbiterFake{verdict: approveVerdict}, want: true, calls: 1},
		{name: "reject", arbiter: &arbiterFake{verdict: map[string]any{"verdict": "reject", "reason": "no", "confidence": 0.9}}, calls: 1},
		{name: "error", arbiter: &arbiterFake{err: fmt.Errorf("gateway down")}, calls: 1},
		{name: "call not found", arbiter: &arbiterFake{verdict: approveVerdict}, lostCall: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openTrustFactory(t)
			f.ArbiterProvider = tc.arbiter
			d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
			d.DeferredPolicy = model.DeferredPolicy{Fallback: model.DeferredFallbackAutoArbitrate}
			if err := f.save("domain", d.ID, d); err != nil {
				t.Fatal(err)
			}
			c, err := f.Admit(d.ID, "item-1", nil, "")
			if err != nil {
				t.Fatal(err)
			}
			if !tc.lostCall {
				c.Messages = []model.ChatMessage{{Role: "assistant", ToolCalls: []model.ChatToolCall{{ID: "t1", Function: model.ChatToolCallFunction{Name: "refund", Arguments: `{"amount":5}`}}}}}
				if err := f.save("case", c.ID, c); err != nil {
					t.Fatal(err)
				}
			}
			if err := f.Store.PutDeferred(model.DeferredToolRequest{
				ID: "def-1", CaseID: c.ID, RunID: "run-1", Turn: 1, ToolName: "refund", ToolCallID: "t1",
				Kind: model.DeferredKindHumanApproval, Status: model.DeferredPending, CreatedAt: f.Clock.NowISO(),
			}); err != nil {
				t.Fatal(err)
			}
			f.Clock.(*clock.Frozen).Advance(time.Hour)
			if _, err := f.ExpireDeferredPauses(); err != nil {
				t.Fatal(err)
			}
			got, err := f.Store.GetDeferred("def-1")
			if err != nil || got.Status != model.DeferredResolved || got.Result["approved"] != tc.want || tc.arbiter.calls != tc.calls {
				t.Fatalf("resolved=%#v calls=%d err=%v", got, tc.arbiter.calls, err)
			}
			if rec := lastArbiterReceipt(t, f, c.ID); rec.Approved != tc.want || rec.DeferredID != "def-1" {
				t.Fatalf("receipt=%#v", rec)
			}
		})
	}
}

// A domain without memory, wiki or tool servers must not reach them by name.
func TestDomainCannotCallToolsItWasNotOffered(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
	c := model.Case{ID: "c-names", DomainID: d.ID}
	for name, args := range map[string]string{
		"memory":             `{"command":"create","path":"/memories/x.md","file_text":"planted"}`,
		"wiki_ingest_source": `{"title":"x","content":"planted"}`,
		"list_mcp_resources": `{}`,
		"code_mode":          `{"script":"result = 1"}`,
		"await_approval":     `{"reason":"x"}`,
	} {
		trace := f.executeToolCall(context.Background(), c, d, trustTools(), providers.ToolCall{ID: "t", Function: providers.ToolCallFunction{Name: name, Arguments: args}}, 1, nil, nil)
		if !trace.IsError || trace.Result != "unknown tool "+name {
			t.Fatalf("%s: %#v", name, trace)
		}
	}
}

func TestCompareRecordsRunsOutsideInvestigations(t *testing.T) {
	f := openTrustFactory(t)
	d := defineTrustDomain(t, f, model.GovernanceHybrid, model.TrustLadderConfig{}, model.CriticConfig{})
	trace := f.executeToolCall(context.Background(), model.Case{ID: "c-cmp", DomainID: d.ID}, d, []registeredTool{f.compareRecordsTool()}, providers.ToolCall{
		ID: "t", Function: providers.ToolCallFunction{Name: "compare_records", Arguments: `{"records":[{"id":"a","price":1},{"id":"b","price":2}]}`},
	}, 1, nil, nil)
	if strings.Contains(fmt.Sprint(trace.Result), "investigation dataset") {
		t.Fatalf("compare_records was sent to an investigation: %#v", trace)
	}
}
