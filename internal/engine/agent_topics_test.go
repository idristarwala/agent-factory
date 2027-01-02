package engine

import (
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

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func topicFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "topics.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func topicDomain(t *testing.T, f *Factory, topics ...string) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "g", Authorities: map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner"}}},
		AllowedAnswers: []string{"yes", "no"}, CaseDefinition: "row", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		SwarmPolicy: model.SwarmPolicy{Subscriptions: topics},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func patternsOn(t *testing.T, f *Factory, domainID string) []streams.AgentMessage {
	t.Helper()
	id := streams.DomainStreamID(domainID)
	if _, err := f.StreamBus().Local.Ensure(context.Background(), id, ""); err != nil {
		t.Fatal(err)
	}
	got, err := f.StreamBus().ReadForConsumer(context.Background(), id, "test", streams.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var out []streams.AgentMessage
	for _, msg := range got.Messages {
		if msg.Kind == streams.KindPatternShared {
			out = append(out, msg)
		}
	}
	return out
}

func confirmedRun(domainID string) model.InvestigationRun {
	return model.InvestigationRun{ID: "inv-1", DomainID: domainID, Status: model.InvestigationCompleted, ConfirmedPatterns: []map[string]any{
		{"id": "pat-1", "confirmed": true, "mechanism": "stockout", "slice": map[string]any{"region": "west"}, "measure": "sales", "holdout": true, "holdout_records": []int{1}},
		{"id": "pat-2", "confirmed": false, "mechanism": "noise", "slice": map[string]any{"region": "east"}},
	}}
}

func TestConfirmedPatternsReachTheDomainsThatSubscribe(t *testing.T) {
	f := topicFactory(t)
	finder, forecaster, other := topicDomain(t, f), topicDomain(t, f, topicValidatedPatterns), topicDomain(t, f)
	tenant := f.WithTenant(store.WithTenant(context.Background(), "someone-else"))
	stranger := topicDomain(t, tenant, topicValidatedPatterns)

	f.sharePatterns(confirmedRun(finder.ID))
	got := patternsOn(t, f, forecaster.ID)
	if len(got) != 1 || got[0].ID != "pat-1" || got[0].DomainID != finder.ID || got[0].Payload["measure"] != "sales" {
		t.Fatalf("the subscriber got %+v", got)
	}
	if raw, _ := json.Marshal(got[0]); strings.Contains(string(raw), "holdout") {
		t.Fatalf("holdout data crossed: %s", raw)
	}
	if own := patternsOn(t, f, finder.ID); len(own) != 1 {
		t.Fatalf("the finder's own stream has %d patterns", len(own))
	}
	if n := len(patternsOn(t, f, other.ID)); n != 0 {
		t.Fatalf("a domain that did not subscribe got %d patterns", n)
	}
	if err := tenant.maintainStreams(); err != nil {
		t.Fatal(err)
	}
	if n := len(patternsOn(t, tenant, stranger.ID)); n != 0 {
		t.Fatalf("another tenant got %d patterns", n)
	}

	// Nothing arrives twice, and a run that did not complete shares nothing.
	if err := f.maintainStreams(); err != nil {
		t.Fatal(err)
	}
	failed := confirmedRun(finder.ID)
	failed.Status = model.InvestigationFailed
	f.sharePatterns(failed)
	if n := len(patternsOn(t, f, forecaster.ID)); n != 1 {
		t.Fatalf("patterns after a second delivery = %d", n)
	}

	// A domain that subscribes later starts from the topic's checkpoint.
	if _, err := f.StreamBus().CompactCheckpoint(context.Background(), f.StreamBus().TopicStreamID(topicValidatedPatterns), ""); err != nil {
		t.Fatal(err)
	}
	late := topicDomain(t, f, topicValidatedPatterns)
	if err := f.maintainStreams(); err != nil {
		t.Fatal(err)
	}
	if got := patternsOn(t, f, late.ID); len(got) != 1 || got[0].ID != "pat-1" {
		t.Fatalf("a late subscriber got %+v", got)
	}
}

func TestTheSchedulerEndsQuestionsThatNobodyAnswered(t *testing.T) {
	f := topicFactory(t)
	ctx, bus := context.Background(), f.StreamBus()
	ask := func(id, deadline string) streams.AgentMessage {
		return streams.AgentMessage{Kind: streams.KindQuestion, AuthorID: "one", Mentions: []string{"two"}, ThreadID: id, CorrelationID: id, DeadlineAt: deadline, Body: "sure?", CreatedAt: "2020-01-01T00:00:00Z"}
	}
	for _, msg := range []streams.AgentMessage{ask("late", "2020-01-01T00:01:00Z"), ask("early", "2099-01-01T00:00:00Z")} {
		if _, err := bus.Publish(ctx, "cases/q", msg); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.maintainStreams(); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]string{"late": streams.StateTimedOut, "early": streams.StateOpen} {
		if got, err := bus.Thread("cases/q", id); err != nil || got == nil || got.State != want {
			t.Errorf("%s: %+v %v", id, got, err)
		}
	}
}

func TestTheSchedulerCompactsLongStreams(t *testing.T) {
	f := topicFactory(t)
	id := streams.DomainStreamID("busy")
	for i := 0; i <= compactBacklog; i++ {
		f.appendStreamJSON(id, map[string]any{"kind": "tick", "n": i})
	}
	last := time.Now()
	f.runSchedulerTick(&last)
	head, err := f.Store.GetStreamCheckpointHead(id)
	if err != nil || head == nil || head.ThroughSeq != compactBacklog+1 {
		t.Fatalf("checkpoint %+v, %v", head, err)
	}
}

func TestBoardTextStaysOnTheCaseStream(t *testing.T) {
	f := topicFactory(t)
	d := topicDomain(t, f)
	c, err := f.Admit(d.ID, "row", []string{"r-1"}, "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PostBoardMessage(c.ID, BoardPostInput{ActorID: "owner-1", Body: "the secret sauce"}); err != nil {
		t.Fatal(err)
	}
	holds := func(id string) bool {
		msgs, err := f.Store.ListStreamMessages(id, 0, 1000)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Contains(fmt.Sprint(msgs), "the secret sauce")
	}
	if !holds(StreamCaseID(c.ID)) || holds(StreamEventsID()) || holds(StreamDomainEventsID(d.ID)) {
		t.Fatal("the post is not on the case stream alone")
	}
	bus := f.StreamBus()
	if _, err := bus.Commit(StreamCaseID(c.ID), "agent:reader", 1, f.Clock.NowISO()); err != nil {
		t.Fatal(err)
	}
	f.event("case_condition", map[string]any{"case_id": c.ID, "condition": model.CaseCancelled})
	if off, err := f.Store.GetStreamConsumerOffset(StreamCaseID(c.ID), "agent:reader"); err != nil || off.Active {
		t.Fatalf("a closed case still holds messages back: %+v, %v", off, err)
	}
}

func TestTheBusWorksBesideARemoteStreamServer(t *testing.T) {
	var mu sync.Mutex
	var posted []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		posted = append(posted, r.URL.Path+" "+string(raw))
	}))
	defer srv.Close()
	t.Setenv("AGENT_FACTORY_DURABLE_STREAMS_URL", srv.URL)
	f := topicFactory(t)
	d := topicDomain(t, f)
	c, err := f.Admit(d.ID, "row", []string{"r-1"}, "r-1")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.PostBoardMessage(c.ID, BoardPostInput{ActorID: "owner-1", Body: "look west"}); err != nil {
		t.Fatal(err)
	}
	f.event("decide", map[string]any{"case_id": c.ID, "domain_id": d.ID, "decision_id": "d-1", "verdict": "accept", "confirmed_answer": "yes"})
	got, err := f.StreamBus().ReadForConsumer(context.Background(), StreamCaseID(c.ID), "a", streams.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 || got.Messages[0].Body != "look west" || got.Messages[1].Kind != streams.KindDecision {
		t.Fatalf("agents read %+v", got.Messages)
	}
	mu.Lock()
	all := strings.Join(posted, "\n")
	mu.Unlock()
	if !strings.Contains(all, "look west") {
		t.Fatal("the remote server got no copy")
	}
	f.closeCaseStream(c.ID)
	if s, err := f.Store.GetStream(StreamCaseID(c.ID)); err != nil || !s.Closed {
		t.Fatalf("local case stream still open: %+v, %v", s, err)
	}
}
