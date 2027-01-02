package engine

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func webhookFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(t.TempDir()+"/factory.db", providers.NewOffline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func webhookFailures(t *testing.T, f *Factory) []string {
	t.Helper()
	events, err := f.Store.Events()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, event := range events {
		raw, _ := json.Marshal(event)
		if strings.Contains(string(raw), "pattern_alert_webhook_failed") {
			out = append(out, string(raw))
		}
	}
	return out
}

func TestPatternAlertRefusesPrivateWebhooks(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("the webhook reached a private address")
	}))
	defer srv.Close()
	f := webhookFactory(t)
	defer f.Close()
	targets := []string{srv.URL, "https://127.0.0.1/x", "https://10.0.0.1/x", "https://192.168.1.1/x", "https://169.254.169.254/latest", "https://[::1]/x", "http://example.com/x"}
	for i, target := range targets {
		d := model.Domain{ID: "shop"}
		if i%2 == 0 {
			d.PatternMonitor.Webhook = target
		} else {
			d.ReviewOps.NotifyWebhook = target
		}
		if err := f.save("domain", d.ID, d); err != nil {
			t.Fatal(err)
		}
		if err := f.recordPatternAlert(model.PatternMonitorRecord{DomainID: d.ID, State: model.PatternWeakening}, "weakening", "", model.PatternMonitorSample{}); err != nil {
			t.Fatal(err)
		}
	}
	f.webhooks.close(time.Minute)
	if got := webhookFailures(t, f); len(got) != len(targets) {
		t.Fatalf("%d refusals recorded, want %d: %v", len(got), len(targets), got)
	}
}

func TestPatternWebhookIsRedactedAndDrainedOnClose(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		defer mu.Unlock()
		bodies = append(bodies, string(raw))
	}))
	defer srv.Close()
	f := webhookFactory(t)
	f.EgressAllowlist = []string{"127.0.0.1"}
	for range 10 {
		f.sendPatternWebhook(srv.URL, model.PatternAlert{ID: "pal_1", Body: "see sk-ant-abcdef123456", Current: map[string]any{"api_key": "hunter2", "support": 7}})
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if len(bodies) != 10 {
		t.Fatalf("%d webhooks arrived before the factory closed, want 10", len(bodies))
	}
	for _, body := range bodies {
		if strings.Contains(body, "sk-ant-abcdef") || strings.Contains(body, "hunter2") || !strings.Contains(body, "pal_1") || !strings.Contains(body, `"support":7`) {
			t.Fatalf("body %s", body)
		}
	}
}

func TestPatternWebhookErrorLeavesOutTheURL(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	target := srv.URL + "/hook-path-value"
	srv.Close()
	f := webhookFactory(t)
	defer f.Close()
	f.EgressAllowlist = []string{"127.0.0.1"}
	f.sendPatternWebhook(target, model.PatternAlert{ID: "pal_1"})
	f.webhooks.close(time.Minute)
	if got := webhookFailures(t, f); len(got) != 1 || strings.Contains(got[0], "hook-path-value") {
		t.Fatalf("events %v", got)
	}
}

func TestWebhookQueueIsBounded(t *testing.T) {
	q := newWebhookQueue()
	release := make(chan struct{})
	var active, most, sent atomic.Int32
	send := func(context.Context) {
		now := active.Add(1)
		for old := most.Load(); now > old && !most.CompareAndSwap(old, now); old = most.Load() {
		}
		<-release
		active.Add(-1)
		sent.Add(1)
	}
	accepted := int32(0)
	for range webhookQueueLimit * 2 {
		if q.add(send) == nil {
			accepted++
		}
	}
	if accepted < webhookQueueLimit || accepted > webhookQueueLimit+webhookWorkers {
		t.Fatalf("accepted %d", accepted)
	}
	close(release)
	q.close(time.Minute)
	if most.Load() > webhookWorkers || sent.Load() != accepted {
		t.Fatalf("at most %d ran at once, and %d of %d were sent", most.Load(), sent.Load(), accepted)
	}
	if q.add(send) == nil {
		t.Fatal("a closed queue accepted a webhook")
	}
}

func TestWebhookQueueCancelsSlowDeliveries(t *testing.T) {
	q := newWebhookQueue()
	if err := q.add(func(ctx context.Context) { <-ctx.Done() }); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { q.close(10 * time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("close did not cancel the delivery")
	}
}

func TestReviewNoticeIsRedactedAndRefusesPrivateAddresses(t *testing.T) {
	bodies := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		bodies <- string(raw)
	}))
	defer srv.Close()
	f := webhookFactory(t)
	defer f.Close()
	d := model.Domain{ID: "shop", Risk: "key sk-ant-abcdef123456", ReviewOps: model.ReviewOpsConfig{NotifyWebhook: srv.URL}}
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	// An overdue case makes the tick send one review notice.
	notify := func() {
		t.Helper()
		overdue := model.Case{ID: "case_1", DomainID: d.ID, Condition: model.CaseWaitingForPerson, SLADueAt: "2001-01-01T00:00:00Z"}
		if err := f.save("case", overdue.ID, overdue); err != nil {
			t.Fatal(err)
		}
		if err := f.decide().TickReviewOps(); err != nil {
			t.Fatal(err)
		}
	}
	notify()
	if len(bodies) != 0 {
		t.Fatal("the notice reached a private address")
	}
	f.EgressAllowlist = []string{"127.0.0.1"}
	notify()
	if len(bodies) != 1 {
		t.Fatal("the notice was not sent to an allowed address")
	}
	if body := <-bodies; strings.Contains(body, "sk-ant-abcdef") || !strings.Contains(body, "case_1") {
		t.Fatalf("body %s", body)
	}
}
