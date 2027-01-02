package worker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
	"github.com/idristarwala/agent-factory/internal/providers"
)

// Two factories on one database stand in for two processes: one admits the case
// and loses its lease, the other takes the work over.
func TestATakeoverKeepsTheTraceAndLinksToTheLostAttempt(t *testing.T) {
	recorder := obstest.Record(t)
	t.Setenv("AGENT_FACTORY_HEARTBEAT", "1s")
	path := filepath.Join(t.TempDir(), "takeover.db")
	frozen := clock.NewFrozen()
	open := func() *engine.Factory {
		f, err := engine.Open(path, providers.NewOffline(), frozen)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = f.Close() })
		return f
	}
	first := open()
	domain, _, err := first.LoadDomain(filepath.Join("..", "..", "examples", "product-grouping"), nil)
	if err != nil {
		t.Fatal(err)
	}
	c, err := first.Admit(domain.ID, "sku-takeover", nil, "")
	if err != nil {
		t.Fatal(err)
	}
	item, err := first.ClaimWork("lost-worker", 30)
	if err != nil || item == nil {
		t.Fatalf("claim %v, %v", item, err)
	}
	ctx, err := first.CaseTraceContext(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	_, lost := startWork(ctx, first, item)
	lost.End()

	frozen.Advance(time.Minute)
	second := open()
	pool := New(second, 1)
	pool.Start(context.Background())
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline) && len(recorder.Named("work.advance")) < 2; {
		time.Sleep(20 * time.Millisecond)
	}
	pool.Stop()

	attempts := recorder.Named("work.advance")
	if len(attempts) < 2 {
		t.Fatalf("%d attempts", len(attempts))
	}
	admit := recorder.Named("case.admit")[0]
	taken := attempts[1]
	if taken.SpanContext.TraceID() != admit.SpanContext.TraceID() || c.TraceID != admit.SpanContext.TraceID().String() {
		t.Errorf("attempt in trace %s, case in %s", taken.SpanContext.TraceID(), c.TraceID)
	}
	if obstest.Attr(taken, "agent_factory.work.taken_over") != true {
		t.Errorf("attributes %v", taken.Attributes)
	}
	links := map[any]string{}
	for _, link := range taken.Links {
		links[obstest.Value(link.Attributes, "agent_factory.link.reason")] = link.SpanContext.SpanID().String()
	}
	if links["enqueued"] != admit.SpanContext.SpanID().String() || links["takeover"] != attempts[0].SpanContext.SpanID().String() {
		t.Errorf("links %v", links)
	}
}
