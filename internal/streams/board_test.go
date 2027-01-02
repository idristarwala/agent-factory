package streams_test

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
	"github.com/idristarwala/agent-factory/internal/streams"
)

func boardPost(id, caseID string) model.CaseBoardMessage {
	return model.CaseBoardMessage{ID: id, CaseID: caseID, AuthorID: "a", AuthorRole: "a", Kind: model.BoardKindSteer, Body: "body " + id,
		Mentions: []string{"b"}, TokenUsage: model.TokenUsage{TotalTokens: 3}, CreatedAt: "2026-01-01T00:00:00.000000000Z"}
}

func TestBoardPostsAtTheSameTimeKeepTheirNumbers(t *testing.T) {
	_, bus, _ := openBus(t)
	boardPostsAtTheSameTimeKeepTheirNumbers(t, bus)
}

func boardPostsAtTheSameTimeKeepTheirNumbers(t *testing.T, bus *streams.Bus) {
	ctx := context.Background()
	var wg sync.WaitGroup
	for writer := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 10 {
				// Writers 0 and 1 send the same posts.
				if _, _, err := bus.Post(ctx, boardPost(fmt.Sprintf("p-%d-%d", writer/2*writer, i), "busy"), "d", "", nil, nil); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	board, err := bus.Board("busy", 0)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for i, post := range board {
		if post.Seq != i+1 || seen[post.ID] || post.TokenUsage.TotalTokens != 3 || post.Body != "body "+post.ID {
			t.Fatalf("post %d is %+v", i, post)
		}
		seen[post.ID] = true
	}
	if len(board) != 30 {
		t.Fatalf("%d posts, want 30", len(board))
	}
	if old, err := bus.FindPost("busy", "p-0-3"); err != nil || old == nil || old.Body != "body p-0-3" {
		t.Fatalf("find gave %+v (%v)", old, err)
	}
	if none, err := bus.FindPost("busy", "nope"); err != nil || none != nil {
		t.Fatalf("find gave %+v (%v)", none, err)
	}
	// The same ID in another tenant is another post.
	other := bus.For(store.WithTenant(ctx, fmt.Sprintf("other-%d", time.Now().UnixNano())))
	if none, err := other.Board("busy", 0); err != nil || len(none) != 0 {
		t.Fatalf("another tenant reads %d posts (%v)", len(none), err)
	}
	if got, duplicate, err := other.Post(ctx, boardPost("p-0-3", "busy"), "d", "", nil, nil); err != nil || duplicate || got.Seq != 1 {
		t.Fatalf("another tenant's post: %+v duplicate=%v (%v)", got, duplicate, err)
	}
	// A published message with a known ID is there once too.
	for range 2 {
		if _, err := bus.Publish(ctx, "domains/d/events", streams.AgentMessage{ID: "same", Kind: streams.KindLesson, Body: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if got := read(t, bus, "domains/d/events", "c", streams.ReadOptions{}); len(got.Messages) != 1 {
		t.Fatalf("%d messages with one ID", len(got.Messages))
	}
}

func TestPostgresPushesPostsToOtherNodes(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	tenant := store.WithTenant(context.Background(), fmt.Sprintf("nodes-%d", time.Now().UnixNano()))
	var nodes [2]*streams.Bus
	for i := range nodes {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		nodes[i] = streams.NewBus(streams.NewLocal(st)).For(tenant)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	posts, err := nodes[1].WatchBoard(ctx, "shared")
	if err != nil {
		t.Fatal(err)
	}
	receive := func(id string, within time.Duration) {
		t.Helper()
		began := time.Now()
		if _, _, err := nodes[0].Post(ctx, boardPost(id, "shared"), "d", "", nil, nil); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-posts:
			if got.ID != id {
				t.Fatalf("got %s, want %s", got.ID, id)
			}
			t.Logf("%s arrived after %s", id, time.Since(began))
		case <-time.After(within):
			t.Fatalf("%s did not arrive within %s", id, within)
		}
	}
	// The other node may still be connecting its listener. The recheck covers that.
	receive("first", 5*time.Second)
	receive("second", time.Second)
}
