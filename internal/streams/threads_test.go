package streams_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func minute(n int) string { return clock.Format(busStart.Add(time.Duration(n) * time.Minute)) }

// say makes a message of an agent in thread t. more changes it.
func say(author, kind string, more ...func(*streams.AgentMessage)) streams.AgentMessage {
	msg := streams.AgentMessage{AuthorID: author, Kind: kind, ThreadID: "t", Body: author + " " + kind, CreatedAt: minute(0)}
	for _, change := range more {
		change(&msg)
	}
	return msg
}

func to(names ...string) func(*streams.AgentMessage) {
	return func(m *streams.AgentMessage) { m.Mentions = names }
}
func about(id string) func(*streams.AgentMessage) {
	return func(m *streams.AgentMessage) { m.CorrelationID = id }
}
func by(n int) func(*streams.AgentMessage) {
	return func(m *streams.AgentMessage) { m.DeadlineAt = minute(n) }
}
func at(n int) func(*streams.AgentMessage) {
	return func(m *streams.AgentMessage) { m.CreatedAt = minute(n) }
}
func fence(n int64) func(*streams.AgentMessage) {
	return func(m *streams.AgentMessage) { m.Fence = n }
}
func status(s string) func(*streams.AgentMessage) {
	return func(m *streams.AgentMessage) { m.Status = s }
}

func thread(t *testing.T, bus *streams.Bus, sid, id string) streams.Thread {
	t.Helper()
	got, err := bus.Thread(sid, id)
	if err != nil || got == nil {
		t.Fatalf("thread %s: %+v %v", id, got, err)
	}
	return *got
}

func TestConversationsFollowTheirRules(t *testing.T) {
	type step struct {
		msg streams.AgentMessage
		ok  bool
	}
	yes := func(m streams.AgentMessage) step { return step{m, true} }
	no := func(m streams.AgentMessage) step { return step{m, false} }
	ask := say("a", "question", about("q"), to("b"))
	for name, tt := range map[string]struct {
		steps []step
		state string
	}{
		"answered":            {[]step{yes(ask), no(say("c", "reply", about("q"))), no(say("b", "reply", about("other"))), yes(say("b", "reply", about("q"))), no(say("b", "reply", about("q")))}, "answered"},
		"declined":            {[]step{yes(ask), yes(say("b", "decline", about("q")))}, "declined"},
		"asked again":         {[]step{yes(ask), no(ask), yes(say("b", "reply", about("q"))), yes(say("b", "question", about("q2"), to("a"))), no(say("b", "reply", about("q2")))}, "open"},
		"incomplete question": {[]step{no(say("a", "question", about("q"))), no(say("a", "question", to("b"))), yes(ask)}, "open"},

		"handed over":     {[]step{yes(say("a", "handoff", to("b", "c"))), no(say("d", "handoff_accept")), yes(say("b", "handoff_accept")), no(say("c", "handoff_accept")), no(say("b", "handoff_accept")), no(say("c", "handoff_complete", fence(2))), no(say("b", "handoff_complete", fence(1))), yes(say("b", "handoff_complete", fence(2))), no(say("b", "handoff_complete", fence(2)))}, "completed"},
		"renewed":         {[]step{yes(say("a", "handoff", to("b"))), yes(say("b", "handoff_accept", by(5))), yes(say("b", "handoff_accept", by(9), fence(2)))}, "accepted"},
		"lapsed":          {[]step{yes(say("a", "handoff", to("b", "c"))), yes(say("b", "handoff_accept", by(5))), no(say("c", "handoff_accept", at(4))), yes(say("c", "handoff_accept", at(6))), no(say("b", "handoff_complete", fence(2), at(7))), yes(say("c", "handoff_complete", fence(3), at(8)))}, "completed"},
		"rejected":        {[]step{yes(say("a", "handoff", to("b", "c"))), yes(say("b", "handoff_reject")), no(say("b", "handoff_reject")), yes(say("c", "handoff_reject")), no(say("c", "handoff_accept"))}, "rejected"},
		"offer to nobody": {[]step{no(say("a", "handoff")), yes(say("a", "handoff", to("b")))}, "offered"},

		"settled by a verdict": {[]step{no(say("v", "verdict")), yes(say("a", "propose")), no(say("a", "propose")), no(say("a", "challenge", about("x"))), yes(say("b", "challenge", about("x"))), no(say("b", "challenge", about("x"))), no(say("b", "challenge")), no(say("a", "conclude")), no(say("a", "verdict")), yes(say("v", "verdict", status("revise"))), no(say("a", "conclude")), yes(say("v", "verdict")), no(say("v", "verdict")), no(say("b", "challenge", about("y")))}, "settled"},
		"settled by revisions": {[]step{yes(say("a", "propose")), yes(say("b", "challenge", about("x"))), yes(say("c", "challenge", about("y"))), no(say("b", "revision")), no(say("a", "revision", about("z"))), yes(say("a", "revision", about("x"))), no(say("a", "conclude")), yes(say("a", "revision")), no(say("b", "conclude")), yes(say("a", "conclude"))}, "concluded"},

		"replicated":          {[]step{no(say("b", "replicate_claim")), yes(say("a", "finding")), no(say("a", "replicate_claim")), no(say("b", "replicate_confirm")), yes(say("b", "replicate_claim", by(5))), no(say("c", "replicate_claim")), no(say("c", "replicate_confirm", fence(2))), yes(say("b", "replicate_confirm", fence(2)))}, "replicated"},
		"refuted by a second": {[]step{yes(say("a", "finding")), yes(say("b", "replicate_claim")), yes(say("b", "replicate_confirm", fence(2))), yes(say("c", "replicate_claim")), yes(say("c", "replicate_refute", fence(4)))}, "refuted"},

		"another protocol": {[]step{yes(ask), no(say("b", "verdict")), no(say("a", "finding"))}, "open"},
	} {
		t.Run(name, func(t *testing.T) {
			_, bus, _ := openBus(t)
			for i, step := range tt.steps {
				_, err := bus.Publish(context.Background(), "cases/c", step.msg)
				if step.ok && err != nil || !step.ok && !errors.Is(err, streams.ErrThreadRule) {
					t.Fatalf("step %d, %s of %s: %v", i, step.msg.Kind, step.msg.AuthorID, err)
				}
			}
			if got := thread(t, bus, "cases/c", "t"); got.State != tt.state {
				t.Fatalf("state %s", got.State)
			}
			// A checkpoint holds the same state as the messages.
			before := thread(t, bus, "cases/c", "t")
			compact(t, bus, "cases/c")
			if after := thread(t, bus, "cases/c", "t"); fmt.Sprintf("%+v", after) != fmt.Sprintf("%+v", before) {
				t.Fatalf("%+v became %+v", before, after)
			}
		})
	}
}

func TestOnlyTheBusEndsAConversation(t *testing.T) {
	st, bus, _ := openBus(t)
	ctx := context.Background()
	for _, kind := range []string{streams.KindTimeout, streams.KindTermination} {
		if _, err := bus.Publish(ctx, "cases/c", say("a", kind)); err == nil {
			t.Errorf("an agent wrote a %s", kind)
		}
	}
	if _, err := bus.Publish(ctx, "cases/c", streams.AgentMessage{Kind: streams.KindPropose, Body: "x"}); !errors.Is(err, streams.ErrThreadRule) {
		t.Errorf("a proposal without a thread: %v", err)
	}
	if _, err := bus.Publish(ctx, "cases/c", say("a", "question", func(m *streams.AgentMessage) { m.DeadlineAt = "soon" })); err == nil {
		t.Error("a deadline that is no time was accepted")
	}
	// Bytes written past the bus do not settle anything.
	publish(t, bus, "cases/c", say("a", "propose"))
	if _, err := st.AppendStream("cases/c", []byte(`{"envelope":1,"kind":"verdict","author_id":"v","thread_id":"t"}`), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	if got := thread(t, bus, "cases/c", "t"); got.State != streams.StateOpen || got.Turns != 1 {
		t.Fatalf("forged verdict counted: %+v", got)
	}
}

func TestOneReplyAnswersSeveralQuestions(t *testing.T) {
	_, bus, _ := openBus(t)
	other := say("c", "question", about("q2"), to("b"))
	other.ThreadID = "u"
	publish(t, bus, "cases/c", say("a", "question", about("q1"), to("b")), other)
	reply := say("b", "reply", about("q1"))
	reply.Also = []streams.ThreadRef{{ThreadID: "u", CorrelationID: "q2"}}
	publish(t, bus, "cases/c", reply)
	if a, b := thread(t, bus, "cases/c", "t"), thread(t, bus, "cases/c", "u"); a.State != "answered" || b.State != "answered" {
		t.Fatalf("%+v %+v", a, b)
	}
	if cp := compact(t, bus, "cases/c"); len(cp.OpenQuestions) != 0 {
		t.Fatalf("still open: %+v", cp.OpenQuestions)
	}
}

func TestAnUnansweredQuestionTimesOut(t *testing.T) {
	_, bus, _ := openBus(t)
	unansweredTimesOut(t, bus)
}

func unansweredTimesOut(t *testing.T, bus *streams.Bus) {
	ctx := context.Background()
	offer := say("a", "handoff", to("b"), by(10))
	offer.ThreadID = "offer"
	work := say("a", "finding")
	work.ThreadID = "work"
	claim := say("b", "replicate_claim", by(10))
	claim.ThreadID = "work"
	answered := say("a", "question", about("q0"), to("b"), by(10))
	answered.ThreadID = "fine"
	reply := say("b", "reply", about("q0"))
	reply.ThreadID = "fine"
	publish(t, bus, "cases/c", say("a", "question", about("q"), to("b"), by(10)), offer, work, claim, answered, reply)
	if err := bus.ExpireDue(ctx, minute(9)); err != nil {
		t.Fatal(err)
	}
	if got := thread(t, bus, "cases/c", "t"); got.State != streams.StateOpen {
		t.Fatalf("expired early: %+v", got)
	}
	for range 2 { // The second sweep finds nothing left to do.
		if err := bus.ExpireDue(ctx, minute(11)); err != nil {
			t.Fatal(err)
		}
	}
	for id, want := range map[string]string{"t": "timed_out", "offer": "timed_out", "work": "reported", "fine": "answered"} {
		if got := thread(t, bus, "cases/c", id); got.State != want || got.Holder != "" {
			t.Errorf("%s: %+v", id, got)
		}
	}
	timeouts := 0
	for _, msg := range read(t, bus, "cases/c", "x", streams.ReadOptions{}).Messages {
		if msg.Kind == streams.KindTimeout {
			timeouts++
		}
	}
	if timeouts != 3 {
		t.Errorf("%d timeouts", timeouts)
	}
	got, err := bus.Await(ctx, "cases/c", "t", "q")
	if err != nil || got.Kind != streams.KindTimeout || got.Mentions[0] != "a" {
		t.Fatalf("the asker got %+v, %v", got, err)
	}
	if _, err := bus.Publish(ctx, "cases/c", say("b", "reply", about("q"), at(12))); !errors.Is(err, streams.ErrThreadRule) {
		t.Fatalf("an answer after the timeout: %v", err)
	}
}

func TestWhoeverWaitsIsToldAtOnceOrAtTheDeadline(t *testing.T) {
	_, bus, _ := openBus(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	soon := func(m *streams.AgentMessage) {
		m.CreatedAt, m.DeadlineAt = "", clock.Format(time.Now().Add(300*time.Millisecond))
	}
	publish(t, bus, "cases/c", say("a", "question", about("slow"), to("b"), soon), say("a", "question", about("quick"), to("b")))
	done := make(chan streams.AgentMessage, 1)
	go func() { msg, _ := bus.Await(ctx, "cases/c", "t", "quick"); done <- msg }()
	if got, err := bus.Await(ctx, "cases/c", "t", "slow"); err != nil || got.Kind != streams.KindTimeout {
		t.Fatalf("%+v %v", got, err)
	}
	publish(t, bus, "cases/c", say("b", "reply", about("quick")))
	if got := <-done; got.Kind != streams.KindReply || got.AuthorID != "b" {
		t.Fatalf("%+v", got)
	}
	if _, err := bus.Await(ctx, "cases/c", "none", "q"); !errors.Is(err, streams.ErrThreadRule) {
		t.Fatalf("waited for a conversation that does not exist: %v", err)
	}
	if _, err := bus.Await(ctx, "cases/c", "t", "never"); !errors.Is(err, streams.ErrThreadRule) {
		t.Fatalf("waited for a question nobody asked: %v", err)
	}
	stopped, stop := context.WithCancel(ctx)
	publish(t, bus, "cases/c", say("a", "question", about("open"), to("b")))
	stop()
	if _, err := bus.Await(stopped, "cases/c", "t", "open"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled wait: %v", err)
	}
}

func TestOnlyOneAgentGetsTheWork(t *testing.T) { _, bus, _ := openBus(t); oneAgentGetsTheWork(t, bus) }

func oneAgentGetsTheWork(t *testing.T, bus *streams.Bus) {
	ctx := context.Background()
	names := []string{"w0", "w1", "w2", "w3", "w4", "w5"}
	publish(t, bus, "cases/c", say("a", "handoff", to(names...)))
	var wg sync.WaitGroup
	won := make([]bool, len(names))
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := bus.Publish(ctx, "cases/c", say(name, "handoff_accept"))
			won[i] = err == nil
			if err != nil && !errors.Is(err, streams.ErrThreadRule) {
				t.Errorf("%s: %v", name, err)
			}
		}()
	}
	wg.Wait()
	winners := 0
	for i := range won {
		if won[i] {
			winners++
			if got := thread(t, bus, "cases/c", "t"); got.Holder != names[i] {
				t.Errorf("%s won, %s holds it", names[i], got.Holder)
			}
		}
	}
	if winners != 1 {
		t.Fatalf("%d agents got the work", winners)
	}
}

func TestAnOpenChallengeStaysInTheCheckpoint(t *testing.T) {
	_, bus, _ := openBus(t)
	publish(t, bus, "cases/c", say("a", "propose"), say("b", "challenge", about("x")))
	cp := compact(t, bus, "cases/c")
	if len(cp.OpenChallenges) != 1 || len(cp.OpenFindings) != 1 || cp.Threads[0].Challenges[0].ID != "x" {
		t.Fatalf("%+v", cp)
	}
	// The case cannot be closed over it in silence.
	if _, err := bus.Publish(context.Background(), "cases/c", say("a", "conclude")); !errors.Is(err, streams.ErrThreadRule) {
		t.Fatalf("closed over an open challenge: %v", err)
	}
	// A revision elsewhere leaves it open.
	publish(t, bus, "cases/c", streams.AgentMessage{Kind: streams.KindRevision, AuthorID: "z", Body: "other"})
	if cp = compact(t, bus, "cases/c"); len(cp.OpenChallenges) != 1 {
		t.Fatalf("%+v", cp.OpenChallenges)
	}
	publish(t, bus, "cases/c", say("a", "revision", about("x")), say("a", "conclude"))
	if cp = compact(t, bus, "cases/c"); len(cp.OpenChallenges) != 0 || cp.Threads[0].State != "concluded" {
		t.Fatalf("%+v", cp)
	}
}

func TestTheDecisionOfACaseSettlesItsDebates(t *testing.T) {
	st, bus, _ := openBus(t)
	publish(t, bus, "cases/c", say("a", "propose"), say("b", "challenge", about("x")))
	if _, err := st.AppendStream("cases/c", []byte(`{"kind":"decide","case_id":"c","decision_id":"d1","verdict":"approve"}`), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	if cp := compact(t, bus, "cases/c"); len(cp.OpenChallenges) != 0 || cp.Threads[0].State != "settled" {
		t.Fatalf("%+v", cp)
	}
}

func TestAReplicatedFindingSaysSo(t *testing.T) {
	_, bus, _ := openBus(t)
	publish(t, bus, "cases/c", say("a", "finding"), say("b", "replicate_claim"), say("b", "replicate_confirm", fence(2)))
	if cp := compact(t, bus, "cases/c"); len(cp.OpenFindings) != 1 || cp.OpenFindings[0].Status != "replicated" {
		t.Fatalf("%+v", cp.OpenFindings)
	}
}

// pingPong lets two agents argue, n messages in all.
func pingPong(bus *streams.Bus, n int, limits model.ConversationLimits, change func(i int, m *streams.AgentMessage)) (sent int, err error) {
	for i := range n {
		msg := say("a", "revision")
		if i == 0 {
			msg.Kind = "propose"
		} else if i%2 == 1 {
			msg = say("b", "challenge", about(fmt.Sprint("c", i)))
		}
		msg.Body = []string{"red apples", "green pears", "blue plums", "old bread", "warm milk", "cold soup", "thin paper", "loud bells", "small boats", "tall trees"}[i%10] + fmt.Sprint(" ", i)
		msg.ID, msg.Limits = fmt.Sprint("m", i), limits
		if change != nil {
			change(i, &msg)
		}
		if _, err = bus.Publish(context.Background(), "cases/c", msg); err != nil {
			return sent, err
		}
		sent++
	}
	return sent, nil
}

func TestAConversationWithoutEndIsStoppedAndGoesOnWhenTheLimitIsRaised(t *testing.T) {
	sameText := func(_ int, m *streams.AgentMessage) { m.Body = "It is as I said before, nothing new" }
	paid := func(_ int, m *streams.AgentMessage) { m.TokenUsage = &model.TokenUsage{TotalTokens: 10, CostUSD: 1} }
	for name, tt := range map[string]struct {
		limits, raised model.ConversationLimits
		change         func(int, *streams.AgentMessage)
		sent           int
		reason         string
	}{
		"rounds":  {model.ConversationLimits{MaxRoundsPerThread: 4}, model.ConversationLimits{MaxRoundsPerThread: 40}, nil, 4, streams.ReasonCap},
		"tokens":  {model.ConversationLimits{MaxConversationTokens: 50}, model.ConversationLimits{MaxConversationTokens: -1}, paid, 5, streams.ReasonCap},
		"cost":    {model.ConversationLimits{MaxConversationCostUSD: 3}, model.ConversationLimits{MaxConversationCostUSD: -1}, paid, 3, streams.ReasonCap},
		"cycle":   {model.ConversationLimits{MaxIdleExchanges: 2}, model.ConversationLimits{MaxIdleExchanges: -1}, nil, 4, streams.ReasonCycle},
		"repeats": {model.ConversationLimits{MaxRepeats: 2}, model.ConversationLimits{MaxRepeats: -1}, sameText, 3, streams.ReasonStagnation},
	} {
		t.Run(name, func(t *testing.T) {
			_, bus, _ := openBus(t)
			sent, err := pingPong(bus, 10, tt.limits, tt.change)
			var stopped *streams.StoppedError
			if sent != tt.sent || !errors.As(err, &stopped) || stopped.Reason != tt.reason || !strings.Contains(err.Error(), tt.reason) {
				t.Fatalf("after %d messages: %v", sent, err)
			}
			cp := compact(t, bus, "cases/c")
			if len(cp.Stopped) != 1 || cp.Stopped[0].Status != tt.reason || cp.Threads[0].Stopped != tt.reason {
				t.Fatalf("the checkpoint does not say why: %+v", cp)
			}
			reader := read(t, bus, "cases/c", "reader", streams.ReadOptions{})
			if _, err := bus.Commit("cases/c", "reader", reader.NextSeq, ""); err != nil {
				t.Fatal(err)
			}
			// The same steps run again. What was said before is not said twice.
			if sent, err = pingPong(bus, 10, tt.raised, tt.change); err != nil || sent != 10 {
				t.Fatalf("after the limit was raised: %d, %v", sent, err)
			}
			got := read(t, bus, "cases/c", "reader", streams.ReadOptions{})
			if len(got.Messages) != 10-tt.sent || got.Messages[0].ID != fmt.Sprint("m", tt.sent) {
				t.Fatalf("read again from %s, %d messages", got.Messages[0].ID, len(got.Messages))
			}
			if after := thread(t, bus, "cases/c", "t"); after.Turns != 10 || after.Stopped != "" {
				t.Fatalf("%+v", after)
			}
			if cp := compact(t, bus, "cases/c"); len(cp.Stopped) != 0 {
				t.Fatalf("still stopped: %+v", cp.Stopped)
			}
		})
	}
}

func TestNewEvidenceKeepsAConversationGoing(t *testing.T) {
	_, bus, _ := openBus(t)
	limits := model.ConversationLimits{MaxIdleExchanges: 2}
	evidence := func(i int, m *streams.AgentMessage) { m.EvidenceRefs = []string{fmt.Sprint("e", i/3)} }
	if sent, err := pingPong(bus, 30, limits, evidence); err != nil {
		t.Fatalf("stopped after %d: %v", sent, err)
	}
	// Once stopped, new evidence opens it again, and an arbiter may always settle it.
	for i := range 4 {
		_, _ = bus.Publish(context.Background(), "cases/c", say([]string{"b", "a"}[i%2], []string{"challenge", "revision"}[i%2], about(""), func(m *streams.AgentMessage) {
			if i%2 == 0 {
				m.CorrelationID = fmt.Sprint("z", i)
			}
			m.Body, m.Limits = fmt.Sprint("word", i), limits
		}))
	}
	if got := thread(t, bus, "cases/c", "t"); got.Stopped != streams.ReasonCycle {
		t.Fatalf("%+v", got)
	}
	publish(t, bus, "cases/c", say("b", "challenge", about("new"), func(m *streams.AgentMessage) { m.EvidenceRefs, m.Limits = []string{"e99"}, limits }))
	if got := thread(t, bus, "cases/c", "t"); got.Stopped != "" {
		t.Fatalf("%+v", got)
	}
}

func TestAnArbiterSettlesAStoppedConversation(t *testing.T) {
	_, bus, _ := openBus(t)
	limits := model.ConversationLimits{MaxRoundsPerThread: 4}
	_, _ = pingPong(bus, 10, limits, nil)
	publish(t, bus, "cases/c", say("arbiter", "verdict", func(m *streams.AgentMessage) { m.Limits = limits }))
	if got := thread(t, bus, "cases/c", "t"); got.State != "settled" {
		t.Fatalf("%+v", got)
	}
}

func TestAMessageToEverybodyIsStopped(t *testing.T) {
	_, bus, _ := openBus(t)
	ctx := context.Background()
	storm := say("a", "question", about("q"), to("b", "c", "d"), func(m *streams.AgentMessage) { m.Limits.MaxFanoutPerMessage, m.Body = 2, "everybody?" })
	var stopped *streams.StoppedError
	if _, err := bus.Publish(ctx, "cases/c", storm); !errors.As(err, &stopped) || stopped.Limit != "max_fanout_per_message" {
		t.Fatalf("%v", err)
	}
	got := read(t, bus, "cases/c", "x", streams.ReadOptions{}).Messages
	if len(got) != 1 || got[0].Kind != streams.KindTermination || got[0].Payload["refused"] != "everybody?" {
		t.Fatalf("the text was lost: %+v", got)
	}
	storm.Limits.MaxFanoutPerMessage = 3
	publish(t, bus, "cases/c", storm)
	if got := thread(t, bus, "cases/c", "t"); got.State != "open" || got.Stopped != "" {
		t.Fatalf("%+v", got)
	}
}

func TestACallerStopsAConversationAtItsOwnLimit(t *testing.T) {
	_, bus, _ := openBus(t)
	ctx := context.Background()
	publish(t, bus, "cases/c", say("a", "question", about("q"), to("b")))
	for _, id := range []string{"t", "t", "none"} {
		if err := bus.Stop(ctx, "cases/c", id, "max_replies", streams.AgentMessage{}); err != nil {
			t.Fatal(err)
		}
	}
	if got := thread(t, bus, "cases/c", "t"); got.Limit != "max_replies" || got.Stopped != streams.ReasonCap {
		t.Fatalf("%+v", got)
	}
}

func TestSettledConversationsDoNotPileUp(t *testing.T) {
	_, bus, _ := openBus(t)
	first := say("a", "question", about("q"), to("b"))
	first.ThreadID = "kept"
	publish(t, bus, "cases/c", first)
	for i := range 210 {
		ask, reply := say("a", "question", about("q"), to("b")), say("b", "reply", about("q"))
		ask.ThreadID, reply.ThreadID = fmt.Sprint("t", i), fmt.Sprint("t", i)
		publish(t, bus, "cases/c", ask, reply)
		if i%50 == 0 {
			compact(t, bus, "cases/c")
		}
	}
	cp := compact(t, bus, "cases/c")
	if len(cp.Threads) != 201 || cp.Threads[0].ID != "kept" || cp.Threads[1].ID != "t10" {
		t.Fatalf("%d threads, from %s", len(cp.Threads), cp.Threads[1].ID)
	}
	if small := cp.Fit(4000); len(small.Threads) != 0 || len(small.OpenQuestions) != 1 {
		t.Fatalf("a small read holds %d threads and %d questions", len(small.Threads), len(small.OpenQuestions))
	}
}

func TestConversationsNeedAStore(t *testing.T) {
	none := &streams.Bus{}
	_, threadErr := none.Thread("x", "t")
	_, awaitErr := none.Await(context.Background(), "x", "t", "q")
	for _, err := range []error{threadErr, awaitErr, none.ExpireDue(context.Background(), minute(0))} {
		if err == nil {
			t.Error("a bus without a store reported success")
		}
	}
}

func TestNobodyWaitsOnAClosedStream(t *testing.T) {
	st, bus, _ := openBus(t)
	publish(t, bus, "cases/c", say("a", "question", about("q"), to("b"), by(1)))
	if err := st.CloseStream("cases/c", minute(1)); err != nil {
		t.Fatal(err)
	}
	if err := bus.ExpireDue(context.Background(), minute(2)); err != nil {
		t.Fatal(err)
	}
	if due, err := st.StreamDeadlinesDue(minute(9), 10); err != nil || len(due) != 0 {
		t.Fatalf("%v %v", due, err)
	}
}
