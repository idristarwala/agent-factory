package runtime

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func caseThreads(t *testing.T, host Host) []streams.Thread {
	t.Helper()
	threads, err := New(host).bus().Threads(streams.CaseStreamID("c1"))
	if err != nil {
		t.Fatal(err)
	}
	return threads
}

func TestQuestionsOfATeamAreOneConversation(t *testing.T) {
	_, host, trace, _ := chainTeam(t, "what do you see?", nil)
	threads := caseThreads(t, host)
	// One asked two, and two asked three because of it: two questions, two replies.
	if len(threads) != 1 || threads[0].State != streams.StateAnswered || threads[0].Turns != 4 {
		t.Fatalf("%+v", threads)
	}
	ask := trace.Runs[4].Answers[0]
	if ask.ThreadID != threads[0].ID || ask.CorrelationID != ask.PostID || ask.DeadlineAt == "" || len(trace.Unanswered) != 0 {
		t.Fatalf("%+v, unanswered %+v", ask, trace.Unanswered)
	}
}

func TestAQuestionWithoutAnAnswerIsNeverSilent(t *testing.T) {
	failing := func(context.Context, string) error { return errors.New("the model is down") }
	slow := func(ctx context.Context, _ string) error { <-ctx.Done(); return ctx.Err() }
	oneReply := func(d *model.Domain) { d.SwarmPolicy.MaxReplies = 1 }
	second := func(d *model.Domain) { d.SwarmPolicy.Conversation.AnswerDeadlineSeconds = 1 }
	tight := func(d *model.Domain) { d.SwarmPolicy.Conversation.MaxRoundsPerThread = 2 }
	for name, tt := range map[string]struct {
		model          *chainModel
		change         func(*model.Domain)
		status, detail string
		state, stopped string
	}{
		"the agent fails":      {&chainModel{onAsked: failing}, nil, "declined", "", "declined", ""},
		"the agent hangs":      {&chainModel{onAsked: slow}, second, "timed_out", "no answer in time", "timed_out", ""},
		"nobody has that name": {&chainModel{to: "nobody"}, nil, "declined", "no such agent", "", ""},
		"no replies left":      {&chainModel{}, oneReply, "stopped", "max_replies", "answered", streams.ReasonCap},
		"the limit is reached": {&chainModel{}, tight, "stopped", "max_rounds_per_thread", "answered", streams.ReasonCap},
	} {
		t.Run(name, func(t *testing.T) {
			tt.model.question = "what do you see?"
			m, host, trace, _ := runChain(t, tt.model, tt.change)
			if len(trace.Unanswered) != 1 || trace.Unanswered[0].Status != tt.status || !strings.Contains(trace.Unanswered[0].Detail, tt.detail) {
				t.Fatalf("unanswered %+v", trace.Unanswered)
			}
			threads := caseThreads(t, host)
			if tt.state == "" {
				if len(threads) != 0 {
					t.Fatalf("%+v", threads)
				}
			} else if len(threads) != 1 || threads[0].State != tt.state || threads[0].Stopped != tt.stopped {
				t.Fatalf("%+v", threads)
			}
			told := ""
			for _, req := range m.final {
				told += req.Instructions
			}
			if !strings.Contains(told, "got no answer") || !strings.Contains(told, tt.status) {
				t.Error("the coordinator does not know that a question is open")
			}
		})
	}
}

func TestAVerifierArguesInOneConversation(t *testing.T) {
	for name, tt := range map[string]struct {
		verdicts   []string
		state      string
		challenges int
	}{
		"revised and approved": {[]string{model.VerifierReject, model.VerifierApprove}, streams.StateSettled, 0},
		"never approved":       {[]string{model.VerifierReject, model.VerifierReject}, streams.StateOpen, 1},
	} {
		t.Run(name, func(t *testing.T) {
			host := newLoopHost(t, providers.NewOffline())
			d := model.Domain{ID: "dom"}
			c := model.Case{ID: "c1", DomainID: "dom"}
			host.seedCase(t, d, c)
			r := New(host)
			prop := model.Proposal{ID: "p1", CaseID: "c1", Answer: "yes"}
			debate := r.openDebate(c, d, prop)
			for i, verdict := range tt.verdicts {
				post := newPost{authorID: "verifier", role: "verifier", kind: model.BoardKindVerdict, body: verdict}
				if verdict != model.VerifierApprove {
					post.status = streams.StatusRevise
				}
				r.argue(c, d, debate, post)
				if verdict == model.VerifierApprove {
					break
				}
				r.argue(c, d, debate, newPost{authorID: "verifier", role: "verifier", kind: model.BoardKindChallenge, body: "wrong", correlation: "round-" + string(rune('1'+i))})
				if i+1 < len(tt.verdicts) {
					r.argue(c, d, debate, newPost{authorID: "worker", role: "worker", kind: model.BoardKindRevision, body: "fixed"})
				}
			}
			threads := caseThreads(t, host)
			if len(threads) != 1 || threads[0].State != tt.state || len(threads[0].Challenges) != tt.challenges {
				t.Fatalf("%+v", threads)
			}
			// After the end a further word is a post like any other, and is not lost.
			before, _ := r.ListBoard("c1")
			r.argue(c, d, debate, newPost{authorID: "worker", role: "worker", kind: model.BoardKindVerdict, body: "I approve myself"})
			after, _ := r.ListBoard("c1")
			if len(after) != len(before)+1 || after[len(after)-1].ThreadID != "" || caseThreads(t, host)[0].State != tt.state {
				t.Fatalf("%+v", after[len(after)-1])
			}
		})
	}
}
