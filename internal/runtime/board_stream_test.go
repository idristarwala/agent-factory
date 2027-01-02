package runtime

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/streams"
)

var (
	busReader  = model.SpecialistTemplate{ID: "reader", Role: "reader", Prompt: "Read.", Reports: model.ReportsFinding}
	busChecker = model.SpecialistTemplate{ID: "checker", Role: "checker", Prompt: "Check.", Reports: model.ReportsFinding, After: []string{"reader"}}
)

func busHost(t *testing.T, provider providers.Provider, d model.Domain) (*loopHost, *Runner, model.Domain, model.Case) {
	t.Helper()
	host := newLoopHost(t, provider)
	host.people["owner-1"] = model.Person{ID: "owner-1", Authorities: []string{"owner"}}
	d.ID = "dom"
	host.seedCase(t, d, model.Case{ID: "c1"})
	c, err := host.GetCase("c1")
	if err != nil {
		t.Fatal(err)
	}
	stored, err := host.GetDomain("dom")
	if err != nil {
		t.Fatal(err)
	}
	return host, New(host), stored, c
}

func postAs(t *testing.T, r *Runner, d model.Domain, c model.Case, author, kind, body string) {
	t.Helper()
	if _, err := r.AppendBoard(c, d, author, author, kind, body, nil, nil, model.TokenUsage{}, false); err != nil {
		t.Fatal(err)
	}
}

func TestAnAgentReadsTheBoardFromItsOwnPlace(t *testing.T) {
	_, r, d, c := busHost(t, nil, model.Domain{})
	postAs(t, r, d, c, "coordinator", model.BoardKindHandoff, "handoff @reader")
	postAs(t, r, d, c, "checker", model.BoardKindFinding, "a teammate's own view")
	ctx := context.Background()
	text, through := r.readBoard(ctx, c, busReader, false)
	if text != "coordinator handoff: handoff @reader" || text != r.BoardContextFor(c, busReader) || through != 2 {
		t.Fatalf("first read %q through %d", text, through)
	}
	r.commitBoard(ctx, c, busReader, model.SpecialistRun{Status: "failed", ReadThrough: through})
	postAs(t, r, d, c, "owner-1", model.BoardKindSteer, "look at the west")
	if text, _ = r.readBoard(ctx, c, busReader, false); strings.Contains(text, "New since") {
		t.Fatalf("a failed run counted as read: %q", text)
	}
	r.commitBoard(ctx, c, busReader, model.SpecialistRun{Status: "completed", ReadThrough: through})
	text, _ = r.readBoard(ctx, c, busReader, false)
	if text != "coordinator handoff: handoff @reader\nNew since your last turn:\nowner-1 steer: look at the west" {
		t.Fatalf("second read %q", text)
	}
	if text, through = r.readBoard(ctx, c, busReader, true); text != "" || through != 0 {
		t.Fatalf("a trial run read the live board: %q", text)
	}
}

func TestBoardFallsBackWhenTheStreamIsIncomplete(t *testing.T) {
	host, r, d, c := busHost(t, nil, model.Domain{})
	// A post from before the bus.
	if _, err := host.Store().AppendBoardMessage(model.CaseBoardMessage{ID: "old", CaseID: c.ID, AuthorID: "owner-1", AuthorRole: "owner", Kind: model.BoardKindSteer, Body: "old steer", CreatedAt: host.NowISO()}); err != nil {
		t.Fatal(err)
	}
	postAs(t, r, d, c, "owner-1", model.BoardKindSteer, "new steer")
	if text, _ := r.readBoard(context.Background(), c, busReader, false); !strings.Contains(text, "old steer") || !strings.Contains(text, "new steer") {
		t.Fatalf("board %q", text)
	}
	host.bus = nil
	postAs(t, r, d, c, "owner-1", model.BoardKindSteer, "no bus")
	if text, _ := r.readBoard(context.Background(), c, busReader, false); !strings.Contains(text, "no bus") {
		t.Fatalf("board without a bus %q", text)
	}
}

func TestABacktestDoesNotReadLaterPosts(t *testing.T) {
	host, r, d, c := busHost(t, nil, model.Domain{})
	c.CreatedAt = host.NowISO()
	postAs(t, r, d, c, "owner-1", model.BoardKindSteer, "the answer is 7")
	now := host.Clock().Now()
	host.cutoff = clock.Format(now.Add(-time.Hour))
	c.CreatedAt = clock.Format(now.Add(-2 * time.Hour))
	if text, _ := r.readBoard(context.Background(), c, busReader, false); text != "" {
		t.Fatalf("a backtest read a later post: %q", text)
	}
	// A case that the backtest made itself holds nothing from the future.
	c.CreatedAt = clock.Format(now)
	if text, _ := r.readBoard(context.Background(), c, busReader, false); !strings.Contains(text, "the answer is 7") {
		t.Fatalf("the backtest's own case: %q", text)
	}
	host.bus = nil
	c.CreatedAt = clock.Format(now.Add(-2 * time.Hour))
	if text, _ := r.readBoard(context.Background(), c, busReader, false); text != "" {
		t.Fatalf("the fallback ignored the cutoff: %q", text)
	}
}

// boardModel reports for each agent and runs during once, while an agent works.
type boardModel struct {
	mu      sync.Mutex
	during  func()
	reports map[string]string
	seen    map[string][]string
}

func (*boardModel) Name() string { return "board" }

func (m *boardModel) Complete(_ context.Context, req providers.Request) (providers.Response, error) {
	if req.Purpose != providers.PurposeFinding {
		return providers.Response{Parsed: map[string]any{"answer": "complete", "reasons": []any{"r"}}, Usage: providers.Usage{TotalTokens: 5}}, nil
	}
	m.mu.Lock()
	during := m.during
	m.during = nil
	who := "checker"
	if strings.Contains(req.Instructions, "specialist reader") {
		who = "reader"
	}
	m.seen[who] = append(m.seen[who], req.Instructions)
	report := m.reports[who]
	m.mu.Unlock()
	if during != nil {
		during()
	}
	return providers.Response{Parsed: map[string]any{"finding": report, "reasons": []any{"r"}}, Usage: providers.Usage{TotalTokens: 5}}, nil
}

func TestAMentionWakesTheAgentItNames(t *testing.T) {
	policy := model.SpecialistPolicy{MaxSpecialists: 4, MaxTotalTokens: 10_000, MaxCostUSD: 10, MaxConcurrency: 1, MaxRounds: 1}
	team := model.Domain{TeamMode: model.TeamSpecialists, Specialists: []model.SpecialistTemplate{busReader, busChecker}, SpecialistPolicy: policy}
	for name, tc := range map[string]struct {
		domain          model.Domain
		person, report  string
		readers, checks int
	}{
		"nobody is named":              {team, "", "fine", 1, 1},
		"a person, during the run":     {team, "@reader look at the west", "fine", 2, 1},
		"another agent":                {team, "", "odd total, @reader please verify", 2, 1},
		"the board is full after that": {withRounds(team, 5), "@reader look at the west", "fine", 2, 1},
	} {
		t.Run(name, func(t *testing.T) {
			m := &boardModel{reports: map[string]string{"reader": "read", "checker": tc.report}, seen: map[string][]string{}}
			host, r, d, c := busHost(t, m, tc.domain)
			host.roles.Steward = providers.NewOffline()
			if tc.person != "" {
				m.during = func() {
					if _, err := r.PostBoardMessage(c.ID, BoardPostInput{ActorID: "owner-1", Kind: model.BoardKindFinding, Body: tc.person}); err != nil {
						t.Error(err)
					}
				}
			}
			if _, err := r.ProposeWithSpecialistsCall(c, d, providers.Request{}, nil, nil, SpecialistCall{}); err != nil {
				t.Fatal(err)
			}
			if len(m.seen["reader"]) != tc.readers || len(m.seen["checker"]) != tc.checks {
				t.Fatalf("reader ran %d times and checker %d", len(m.seen["reader"]), len(m.seen["checker"]))
			}
			if tc.readers > 1 {
				last := m.seen["reader"][tc.readers-1]
				if !strings.Contains(last, strings.TrimPrefix(first(tc.person, tc.report), "@reader ")) {
					t.Fatalf("the woken agent did not see why: %s", last)
				}
			}
		})
	}
}

func withRounds(d model.Domain, rounds int) model.Domain {
	d.SwarmPolicy.MaxBoardRounds = rounds
	return d
}

func TestAPostThatNamesAnAgentQueuesTheCase(t *testing.T) {
	for kind, want := range map[string]bool{model.BoardKindFinding: true, model.BoardKindSteer: true} {
		host, r, _, c := busHost(t, nil, model.Domain{SwarmPolicy: model.SwarmPolicy{MaxBoardRounds: 1}})
		if _, err := r.WakeSpecialist(c, busReader, false); err != nil {
			t.Fatal(err)
		}
		// The only round the case may have still wakes the agent.
		if _, err := r.PostBoardMessage(c.ID, BoardPostInput{ActorID: "owner-1", Kind: kind, Body: "@reader check again"}); err != nil {
			t.Fatal(err)
		}
		if open, err := host.Store().HasOpenWork(c.ID); err != nil || open != want {
			t.Fatalf("%s queued work: %v, %v", kind, open, err)
		}
		if _, err := r.PostBoardMessage(c.ID, BoardPostInput{ActorID: "owner-1", Kind: kind, Body: "@reader and again"}); err == nil {
			t.Fatal("a post over the cap was accepted")
		}
	}
}

func TestProposalsSeeSharedPatterns(t *testing.T) {
	host, r, d, _ := busHost(t, nil, model.Domain{})
	ctx := context.Background()
	share := func(key, body, at string) {
		if _, err := host.bus.Publish(ctx, streams.DomainStreamID(d.ID), streams.AgentMessage{Kind: streams.KindPatternShared, Key: key, Body: body, Payload: map[string]any{"slice": "west"}, CreatedAt: at}); err != nil {
			t.Fatal(err)
		}
	}
	if got := r.sharedPatterns(ctx, d); got != nil {
		t.Fatalf("patterns without a stream: %v", got)
	}
	early, late := clock.Format(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)), clock.Format(time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC))
	share("a", "first version", early)
	share("b", "other", early)
	if _, err := host.bus.CompactCheckpoint(ctx, streams.DomainStreamID(d.ID), ""); err != nil {
		t.Fatal(err)
	}
	share("a", "second version", late)
	got := r.sharedPatterns(ctx, d)
	if len(got) != 2 || got[0]["pattern"] != "other" || got[1]["pattern"] != "second version" || got[1]["slice"] != "west" {
		t.Fatalf("patterns %v", got)
	}
	host.cutoff = clock.Format(time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC))
	if got := r.sharedPatterns(ctx, d); len(got) != 2 || got[0]["pattern"] != "first version" {
		t.Fatalf("patterns as of February %v", got)
	}
}

func TestInvestigationFindingsReachTheDomainStream(t *testing.T) {
	host := newLoopHost(t, nil)
	host.investigations["inv-1"] = model.InvestigationRun{ID: "inv-1", DomainID: "dom"}
	r := New(host)
	for _, f := range []model.InvestigationFinding{
		{Kind: model.FindingKindFinding, Body: "late scans, ask ana@example.com", Slice: map[string]any{"region": "west"}},
		{Kind: model.FindingKindChallenge, Body: "slice too wide"},
		{Kind: model.FindingKindExecution, Body: "script broke"},
	} {
		f.InvestigationID, f.AuthorID = "inv-1", "reader"
		if _, err := r.PostInvestigationFinding(f, false); err != nil {
			t.Fatal(err)
		}
	}
	got, err := host.bus.ReadForConsumer(context.Background(), streams.DomainStreamID("dom"), "x", streams.ReadOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 || got.Messages[1].Kind != streams.KindChallenge || strings.Contains(got.Messages[0].Body, "ana@") || !strings.Contains(got.Messages[0].Body, "late scans") {
		t.Fatalf("messages %+v", got.Messages)
	}
}
