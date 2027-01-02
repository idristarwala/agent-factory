package runtime

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func next(t *testing.T, ch <-chan model.CaseBoardMessage, within time.Duration) model.CaseBoardMessage {
	t.Helper()
	select {
	case msg, ok := <-ch:
		if !ok {
			t.Fatal("the channel closed early")
		}
		return msg
	case <-time.After(within):
		t.Fatal("no post arrived in time")
	}
	return model.CaseBoardMessage{}
}

func TestBoardSubscribersGetEachPostAtOnce(t *testing.T) {
	host, r, d, c := busHost(t, nil, model.Domain{SwarmPolicy: model.SwarmPolicy{MaxBoardRounds: 100}})
	postAs(t, r, d, c, "owner-1", model.BoardKindSteer, "before")
	ch, cancel := r.SubscribeBoard(c.ID)
	defer cancel()
	for i := range 5 {
		body := fmt.Sprintf("post %d", i)
		postAs(t, r, d, c, "owner-1", model.BoardKindSteer, body)
		// The fallback looks every 2 seconds, so only a signal can be this quick.
		// The issue asks for 50 ms. The rest is room for a busy test machine.
		began := time.Now()
		if got := next(t, ch, 500*time.Millisecond); got.Body != body || got.Seq != i+2 {
			t.Fatalf("got post %d %q, want %q", got.Seq, got.Body, body)
		}
		t.Logf("delivered after %s", time.Since(began))
	}
	// Another tenant with the same case id hears nothing.
	acme := streams.NewBus(streams.NewLocal(host.Store())).For(store.WithTenant(context.Background(), "acme"))
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	theirs, err := acme.WatchBoard(ctx, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	// A reader that falls behind still gets every post.
	for i := range 40 {
		postAs(t, r, d, c, "owner-1", model.BoardKindSteer, fmt.Sprint(i))
	}
	for i := range 40 {
		if got := next(t, ch, 5*time.Second); got.Body != fmt.Sprint(i) {
			t.Fatalf("got %q, want %d", got.Body, i)
		}
	}
	select {
	case msg := <-theirs:
		t.Fatalf("another tenant got %q", msg.Body)
	default:
	}
	if board, err := acme.Board(c.ID, 0); err != nil || len(board) != 0 {
		t.Fatalf("another tenant reads %d posts (%v)", len(board), err)
	}
}

func TestBoardSubscribersCanLeaveDuringABurst(t *testing.T) {
	host, r, d, c := busHost(t, nil, model.Domain{SwarmPolicy: model.SwarmPolicy{MaxBoardRounds: 1 << 20}})
	stop := make(chan struct{})
	var work sync.WaitGroup
	work.Add(1)
	go func() {
		defer work.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			if _, err := r.AppendBoard(c, d, "owner-1", "owner", model.BoardKindSteer, "x", nil, nil, model.TokenUsage{}, false); err != nil {
				t.Errorf("append: %v", err)
				return
			}
		}
	}()
	for range 8 {
		work.Add(1)
		go func() {
			defer work.Done()
			for range 20 {
				ch, cancel := r.SubscribeBoard(c.ID)
				select {
				case <-ch:
				case <-time.After(20 * time.Millisecond):
				}
				cancel()
				cancel()
				closed := time.After(5 * time.Second)
				for open := true; open; {
					select {
					case _, open = <-ch:
					case <-closed:
						t.Error("the channel stayed open after cancel")
						return
					}
				}
			}
		}()
	}
	time.AfterFunc(time.Second, func() { close(stop) })
	work.Wait()
	if n := host.Store().Watchers("stream", streams.CaseStreamID(c.ID)); n != 0 {
		t.Fatalf("subscribers left behind: %d", n)
	}
}

func TestARepeatedPostCountsAndWakesOnce(t *testing.T) {
	host, r, _, c := busHost(t, nil, model.Domain{})
	if err := r.SaveSwarmState(c, model.SwarmState{Roster: []model.SwarmRosterEntry{{ID: "reader", Role: "reader", Parked: true}}}, false); err != nil {
		t.Fatal(err)
	}
	works := func() int {
		items, err := host.Store().ListWorkQueue("ready", 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		return len(items)
	}
	before := works()
	in := BoardPostInput{ActorID: "owner-1", Body: "@reader look again", IdempotencyKey: "k1"}
	first, err := r.PostBoardMessage(c.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := works(); got != before+1 {
		t.Fatalf("%d waiting jobs, want %d", got, before+1)
	}
	// The agent has done that work when the same request comes in again.
	if _, err := host.Store().DB().Exec(`UPDATE work_queue SET status = 'done'`); err != nil {
		t.Fatal(err)
	}
	again, err := r.PostBoardMessage(c.ID, in)
	if err != nil || again.ID != first.ID || again.Seq != first.Seq {
		t.Fatalf("the repeat gave %+v, want %+v (%v)", again, first, err)
	}
	state, _ := r.LoadSwarmState(c)
	if board, err := r.ListBoard(c.ID); err != nil || len(board) != 1 || works() != 0 || state.Rounds != 1 {
		t.Fatalf("%d posts, %d jobs, %d rounds after a repeat (%v)", len(board), works(), state.Rounds, err)
	}
	in.Body = "something else"
	if _, err := r.PostBoardMessage(c.ID, in); err == nil {
		t.Fatal("the same key took a different post")
	}
}

func TestWorkThatStartsOverDoesNotPostTwice(t *testing.T) {
	_, r, d, c := busHost(t, nil, model.Domain{})
	attempt := func(work string, posts ...string) {
		t.Helper()
		BindWorkContext(c.ID, obs.WithWork(context.Background(), work, c.ID))
		defer UnbindWorkContext(c.ID)
		for _, body := range posts {
			postAs(t, r, d, c, "checker", model.BoardKindVerdict, body)
		}
	}
	board := func(want ...string) {
		t.Helper()
		got, err := r.ListBoard(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		var bodies []string
		for _, post := range got {
			bodies = append(bodies, post.Body)
		}
		if fmt.Sprint(bodies) != fmt.Sprint(want) {
			t.Fatalf("board %q, want %q", bodies, want)
		}
	}
	attempt("w1", "no", "no")
	board("no", "no")
	attempt("w1", "no", "no", "yes") // The worker died after the second post.
	board("no", "no", "yes")
	attempt("w1", "maybe", "yes") // This attempt took another turn, so its posts are new.
	board("no", "no", "yes", "maybe", "yes")
	attempt("w2", "no")
	board("no", "no", "yes", "maybe", "yes", "no")
}
