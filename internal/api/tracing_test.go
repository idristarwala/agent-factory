package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/idristarwala/agent-factory/internal/api"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/domains"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/worker"
	"github.com/idristarwala/agent-factory/pkg/target"
)

// traceModel plays every role. A specialist looks the order up once, then answers.
func traceModel(t *testing.T) providers.Provider {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		text := string(raw)
		message, finish := map[string]any{"role": "assistant", "content": `{"answer":"complete","reasons":["seen"],"doubt":0.1,"cited_evidence":[]}`}, "stop"
		switch {
		case strings.Contains(text, "verifier"):
			message["content"] = `{"verdict":"approve","defects":[],"notes":"fine"}`
		case strings.Contains(text, `"name":"lookup_order"`) && !strings.Contains(text, `"role":"tool"`):
			message, finish = map[string]any{"role": "assistant", "tool_calls": []map[string]any{{
				"id": "call-1", "type": "function", "function": map[string]any{"name": "lookup_order", "arguments": `{"id":"o1"}`},
			}}}, "tool_calls"
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model": "gpt-4.1", "choices": []map[string]any{{"message": message, "finish_reason": finish}},
			"usage": map[string]any{"prompt_tokens": 5, "completion_tokens": 3, "total_tokens": 8},
		})
	}))
	t.Cleanup(srv.Close)
	return providers.NewOpenAI(srv.URL, "k", "gpt-4.1")
}

// outside records the trace context that reached a system outside the factory.
type outside struct {
	mu   sync.Mutex
	seen []map[string]string
}

func (o *outside) note(fields map[string]string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.seen = append(o.seen, fields)
}

func (o *outside) all() []map[string]string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]map[string]string{}, o.seen...)
}

func fields(header http.Header) map[string]string {
	return map[string]string{"traceparent": header.Get("traceparent"), "baggage": header.Get("baggage")}
}

func (o *outside) mcp(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var req struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if req.ID == nil {
			w.WriteHeader(http.StatusAccepted)
			return
		}
		result := map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": "2024-11-05", "capabilities": map[string]any{"tools": map[string]any{}}, "serverInfo": map[string]any{"name": "orders"}}
		case "tools/list":
			result = map[string]any{"tools": []map[string]any{{"name": "lookup_order", "description": "Look up one order", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"id": map[string]any{"type": "string"}}}, "annotations": map[string]any{"readOnlyHint": true}}}}
		case "tools/call":
			got := fields(r.Header)
			meta, _ := req.Params["_meta"].(map[string]any)
			got["_meta"], _ = meta["traceparent"].(string)
			o.note(got)
			result = map[string]any{"content": []map[string]any{{"type": "text", "text": `{"status":"shipped"}`}}}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func (o *outside) warehouse(t *testing.T) *target.HTTP {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.note(fields(r.Header))
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"weight":2,"mark":"complete"}`)
			return
		}
		_, _ = io.WriteString(w, `{"applied":true,"proof":"ticket-1"}`)
	}))
	t.Cleanup(srv.Close)
	tgt, err := target.NewHTTP(target.HTTPConfig{Name: "warehouse", URL: srv.URL + "/send", StateURL: srv.URL + "/state", ReadbackURL: srv.URL + "/state", Egress: &egress.Policy{AllowHosts: []string{"127.0.0.1"}}})
	if err != nil {
		t.Fatal(err)
	}
	return tgt
}

func TestOneTraceFollowsACaseFromIntakeToReadback(t *testing.T) {
	recorder := obstest.Record(t)
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "1s")
	t.Setenv("AGENT_FACTORY_READ_ONLY_TOOLS", "lookup_order")
	tools, warehouse := &outside{}, &outside{}
	llm := traceModel(t)
	f, err := engine.Open(filepath.Join(t.TempDir(), "trace.db"), llm, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	f.Roles = providers.BindRoles(llm)
	f.VerifierProvider = llm
	f.EgressAllowlist = []string{"127.0.0.1", "localhost"}
	f.RegisterTarget("warehouse", warehouse.warehouse(t))
	off := false
	d, _, err := f.Define(engine.DefineInput{
		DomainID: "orders", Goal: "Decide whether an order is complete", CaseDefinition: "order", Risk: "low",
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AllowedAnswers: []string{"complete", "incomplete"}, AllowedActions: []string{"mark"},
		SpendingLimit: 50, HMax: 0.05, ExpertTimeLimit: 20, MaxToolSteps: 4,
		Sources:          []map[string]any{{"name": "weight"}},
		TeamMode:         model.TeamSpecialists,
		SpecialistPolicy: model.SpecialistPolicy{RequireBaselineGate: &off, MaxConcurrency: 2, MaxSpecialists: 2, Synthesize: "majority"},
		Specialists: []model.SpecialistTemplate{
			{ID: "reader", Role: "reader", Prompt: "read the order", Tools: []string{"lookup_order"}}, {ID: "checker", Role: "checker", Prompt: "check the order"},
		},
		AdversarialVerifier: model.AdversarialVerifier{Enabled: true, Provider: "openai", MaxVerifierRounds: 1},
		MCP:                 []domains.MCPServer{{Name: "orders", Transport: "http", URL: tools.mcp(t).URL}},
	})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := f.BootstrapAuth()
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(api.New(f, nil).Handler())
	t.Cleanup(srv.Close)

	const callerTrace = "4bf92f3577b34da6a3ce929d0e0e4736"
	body, _ := json.Marshal(map[string]any{
		"domain_id": d.ID, "item_id": "order-1",
		"evidence": []map[string]any{{"name": "weight", "status": "present", "value": 2, "source": "scale", "sensitivity": "internal"}},
	})
	req, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/admit", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("traceparent", "00-"+callerTrace+"-00f067aa0ba902b7-01")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var admitted model.Case
	_ = json.NewDecoder(resp.Body).Decode(&admitted)
	resp.Body.Close()
	if admitted.ID == "" || admitted.TraceID != callerTrace {
		t.Fatalf("admitted %d %#v", resp.StatusCode, admitted)
	}

	pool := worker.New(f, 1)
	pool.Start(context.Background())
	var proposalID string
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline) && proposalID == ""; time.Sleep(20 * time.Millisecond) {
		c, err := store.GetTyped[model.Case](f.Store, "case", admitted.ID)
		if err != nil {
			t.Fatal(err)
		}
		if c.Condition != model.CaseInProgress {
			proposalID = c.ProposalID
		}
	}
	pool.Stop()
	if proposalID == "" {
		t.Fatal("the worker made no proposal")
	}

	// A person decides and acts in later requests. Those belong to the case too.
	if _, err := f.Decide(proposalID, "owner-1", "accept", "ok", ""); err != nil {
		t.Fatal(err)
	}
	action, preview, err := f.Preview(admitted.ID, "warehouse", map[string]any{"mark": "complete"}, map[string]any{"weight": 2}, "restored_exactly", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Authorize(preview.ID, "owner-1", 1, "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Execute(action.ID, nil); err != nil {
		t.Fatal(err)
	}

	counts := map[string]int{}
	for _, span := range recorder.Spans() {
		if caseID := obstest.Attr(span, "case_id"); caseID != nil && caseID != admitted.ID {
			t.Errorf("%s belongs to case %v", span.Name, caseID)
		}
		if span.Name == "mcp.initialize" || span.Name == "mcp.tools/list" {
			continue
		}
		counts[span.Name]++
		if got := span.SpanContext.TraceID().String(); got != callerTrace {
			t.Errorf("%s is in trace %s", span.Name, got)
		}
		if obstest.Attr(span, "tenant_id") == nil {
			t.Errorf("%s has no tenant", span.Name)
		}
	}
	for _, name := range []string{
		"case.admit", "work.advance", "case.propose", "team.run", "invoke_agent reader", "invoke_agent checker", "specialist.turn",
		"chat gpt-4.1", "execute_tool lookup_order", "mcp.tools/call", "team.synthesize", "review.verifier", "board.publish", "board.consume",
		"streams.publish", "case.check", "case.decide", "action.preview", "action.authorize", "action.execute", "target.send", "target.readback",
	} {
		if counts[name] == 0 {
			t.Errorf("no %q span in %v", name, counts)
		}
	}
	checkOutside(t, "MCP", tools.all(), callerTrace, admitted.ID)
	checkOutside(t, "target", warehouse.all(), callerTrace, admitted.ID)
	checkOneTree(t, recorder.Spans())

	t.Setenv("AGENT_FACTORY_TRACE_URL_TEMPLATE", "https://traces.example.com/trace/{trace_id}")
	detail, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/cases/"+admitted.ID, nil)
	detail.Header.Set("Authorization", "Bearer "+token)
	shown, err := http.DefaultClient.Do(detail)
	if err != nil {
		t.Fatal(err)
	}
	var view map[string]any
	_ = json.NewDecoder(shown.Body).Decode(&view)
	shown.Body.Close()
	if view["trace_id"] != callerTrace || view["trace_url"] != "https://traces.example.com/trace/"+callerTrace {
		t.Fatalf("case shows trace %v and link %v", view["trace_id"], view["trace_url"])
	}
}

func checkOutside(t *testing.T, name string, seen []map[string]string, traceID, caseID string) {
	t.Helper()
	if len(seen) == 0 {
		t.Errorf("no call reached the %s", name)
	}
	for _, got := range seen {
		if !strings.Contains(got["traceparent"], traceID) {
			t.Errorf("%s got traceparent %q", name, got["traceparent"])
		}
		if meta, sent := got["_meta"]; sent && !strings.Contains(meta, traceID) {
			t.Errorf("%s got _meta traceparent %q", name, meta)
		}
		if !strings.Contains(got["baggage"], "case_id="+caseID) {
			t.Errorf("%s got baggage %q", name, got["baggage"])
		}
	}
}

// checkOneTree finds spans whose parent was never recorded.
func checkOneTree(t *testing.T, spans tracetest.SpanStubs) {
	t.Helper()
	known := map[string]bool{}
	for _, span := range spans {
		known[span.SpanContext.SpanID().String()] = true
	}
	for _, span := range spans {
		if span.Parent.IsValid() && !span.Parent.IsRemote() && !known[span.Parent.SpanID().String()] {
			t.Errorf("%s has an unknown parent", span.Name)
		}
	}
}

func TestStreamReadLinksToThePublishingStep(t *testing.T) {
	recorder := obstest.Record(t)
	f, srv, token := startAPI(t, "stream-trace.db")
	d, _, err := f.Define(engine.DefineInput{
		DomainID: "stream-trace", Goal: "g", CaseDefinition: "item", AllowedAnswers: []string{"ok"}, SpendingLimit: 5, HMax: 0.1, ExpertTimeLimit: 5,
		Authorities: map[string][]string{"owner": {"decide"}}, People: []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	admitted := post(t, token, srv.URL+"/api/admit", map[string]any{"domain_id": d.ID, "item_id": "i-1", "auto_advance": false})
	post(t, token, srv.URL+"/api/observe", map[string]any{"case_id": admitted["id"], "evidence": []map[string]any{{"name": "a", "status": "present", "value": 1, "source": "s", "sensitivity": "internal"}}})
	req, _ := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/api/streams/cases/%s?offset=-1", srv.URL, admitted["id"]), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var events []map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&events); err != nil || len(events) == 0 {
		t.Fatalf("events %v, %v", events, err)
	}
	published := map[string]bool{}
	for _, span := range recorder.Named("streams.publish") {
		published[span.SpanContext.SpanID().String()] = true
	}
	trace, _ := events[len(events)-1]["trace"].(map[string]any)
	if parts := strings.Split(fmt.Sprint(trace["traceparent"]), "-"); len(parts) != 4 || !published[parts[2]] {
		t.Errorf("event carries %v", trace)
	}
	reads := recorder.Named("streams.consume")
	if len(reads) != 1 || len(reads[0].Links) == 0 {
		t.Fatalf("consume spans %v", reads)
	}
	for _, link := range reads[0].Links {
		if !published[link.SpanContext.SpanID().String()] || obstest.Value(link.Attributes, "agent_factory.link.reason") != "published" {
			t.Errorf("link %v", link)
		}
	}
}
