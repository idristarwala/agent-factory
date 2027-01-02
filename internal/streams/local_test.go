package streams

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func openLocal(t *testing.T) *Local {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "streams.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return NewLocal(st)
}

func TestLocalCreateAppendReadAndClose(t *testing.T) {
	local := openLocal(t)
	ctx := context.Background()

	rec, created, err := local.Create(ctx, "s1", "", false, []byte(`{"n":1}`))
	if err != nil || !created || rec.ContentType != DefaultContentType {
		t.Fatalf("create %#v created=%v err=%v", rec, created, err)
	}
	again, created, err := local.Create(ctx, "s1", "application/json", false, nil)
	if err != nil || created || again.ID != "s1" {
		t.Fatalf("recreate %#v created=%v err=%v", again, created, err)
	}

	ensured, err := local.Ensure(ctx, "s2", "")
	if err != nil || ensured.ID != "s2" {
		t.Fatalf("ensure %#v %v", ensured, err)
	}
	head, err := local.Head(ctx, "s1")
	if err != nil || head.ID != "s1" {
		t.Fatalf("head %#v %v", head, err)
	}
	if _, err := local.Head(ctx, "missing"); err == nil {
		t.Fatal("missing stream should fail")
	}

	app, err := local.Append(ctx, "s1", []byte(`{"n":2}`), model.StreamAppend{})
	if err != nil || app.Duplicate {
		t.Fatalf("append %#v %v", app, err)
	}
	page, err := local.Read(ctx, "s1", "-1", 10)
	if err != nil || len(page.Messages) < 2 || !page.UpToDate {
		t.Fatalf("read %#v %v", page, err)
	}
	now, err := local.Read(ctx, "s1", "now", 10)
	if err != nil || len(now.Messages) != 0 {
		t.Fatalf("now %#v %v", now, err)
	}
	if _, err := local.Read(ctx, "s1", "bad", 10); err == nil {
		t.Fatal("invalid offset should fail")
	}

	if err := local.CloseStream(ctx, "s1"); err != nil {
		t.Fatal(err)
	}
	closed, err := local.Read(ctx, "s1", "-1", 10)
	if err != nil || !closed.Stream.Closed {
		t.Fatalf("closed %#v %v", closed, err)
	}
}

func TestLocalWaitSubscribeAndTextBody(t *testing.T) {
	local := openLocal(t)
	ctx := context.Background()
	if _, _, err := local.Create(ctx, "live", "text/plain", false, nil); err != nil {
		t.Fatal(err)
	}

	ch, cancel := local.Subscribe("live")
	defer cancel()
	done := make(chan ReadResult, 1)
	go func() {
		got, err := local.Wait(ctx, "live", "-1", 2*time.Second)
		if err != nil {
			t.Errorf("wait: %v", err)
			close(done)
			return
		}
		done <- got
	}()
	time.Sleep(50 * time.Millisecond)
	if _, err := local.Append(ctx, "live", []byte("hello"), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("subscriber was not notified")
	}
	select {
	case got := <-done:
		if len(got.Messages) == 0 || string(got.Body) != "hello" {
			t.Fatalf("wait result %#v", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("wait did not return")
	}

	timed, err := local.Wait(ctx, "live", "now", 20*time.Millisecond)
	if err != nil || !timed.UpToDate {
		t.Fatalf("timeout wait %#v %v", timed, err)
	}

	canceled, cancelWait := context.WithCancel(ctx)
	cancelWait()
	if _, err := local.Wait(canceled, "live", "now", time.Second); err == nil {
		t.Fatal("canceled wait should fail")
	}

	raw := encodeJSONMessages([]model.StreamMessage{{Body: "not-json"}}, DefaultContentType)
	if string(raw) != `["not-json"]` {
		t.Fatalf("encoded %s", raw)
	}
	if encodeJSONMessages(nil, DefaultContentType) != nil {
		t.Fatal("empty json body")
	}
}

func TestLocalWaitFromNowReturnsTheNextMessage(t *testing.T) {
	local := openLocal(t)
	ctx := context.Background()
	for _, id := range []string{"empty", "used"} {
		if _, err := local.Ensure(ctx, id, ""); err != nil {
			t.Fatal(err)
		}
		if id == "used" {
			if _, err := local.Append(ctx, id, []byte(`"old"`), model.StreamAppend{}); err != nil {
				t.Fatal(err)
			}
		}
		go func() {
			time.Sleep(50 * time.Millisecond)
			_, _ = local.Append(ctx, id, []byte(`"new"`), model.StreamAppend{})
		}()
		got, err := local.Wait(ctx, id, "now", 2*time.Second)
		if err != nil || string(got.Body) != `["new"]` {
			t.Fatalf("%s: wait from now returned %s, %v", id, got.Body, err)
		}
	}
}

// While the subscription is held back, Wait cannot go on. If it read first, it
// would report the stream as missing.
func TestLocalWaitSubscribesOnceBeforeItReads(t *testing.T) {
	local := openLocal(t)
	ctx := context.Background()
	hold, subscriptions := holdSubscribe(local)
	type result struct {
		got ReadResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		got, err := local.Wait(ctx, "late", "-1", 2*time.Second)
		done <- result{got, err}
	}()
	select {
	case early := <-done:
		close(hold)
		t.Fatalf("wait read before subscribing: %v", early.err)
	case <-time.After(100 * time.Millisecond):
	}
	if _, _, err := local.Store.CreateStream("late", DefaultContentType, "", false, nil); err != nil {
		close(hold)
		t.Fatal(err)
	}
	close(hold)

	deadline := time.Now().Add(time.Second)
	for local.Store.Watchers("stream", "late") == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := local.Append(ctx, "late", []byte(`1`), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || string(got.got.Body) != "[1]" {
		t.Fatalf("wait %s, %v", got.got.Body, got.err)
	}
	if got := subscriptions.Load(); got != 1 {
		t.Fatalf("wait subscribed %d times", got)
	}
	if got := local.Store.Watchers("stream", "late"); got != 0 {
		t.Fatalf("wait left subscribers behind: %d", got)
	}
}

// While the subscription is held back, Wait cannot go on. A message appended then
// came after the wait started, so Wait must return it.
func TestLocalWaitFromNowKeepsAMessageAppendedWhileItSubscribes(t *testing.T) {
	local := openLocal(t)
	ctx := context.Background()
	if _, err := local.Append(ctx, "busy", []byte(`"old"`), model.StreamAppend{}); err != nil {
		t.Fatal(err)
	}
	hold, _ := holdSubscribe(local)
	type result struct {
		got ReadResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		got, err := local.Wait(ctx, "busy", "now", time.Second)
		done <- result{got, err}
	}()
	time.Sleep(200 * time.Millisecond)
	_, err := local.Store.AppendStream("busy", []byte(`"new"`), model.StreamAppend{})
	close(hold)
	if err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || string(got.got.Body) != `["new"]` {
		t.Fatalf("wait from now returned %s, %v", got.got.Body, got.err)
	}
}

// holdSubscribe keeps every subscription waiting until hold is closed, and counts them.
func holdSubscribe(local *Local) (hold chan struct{}, count *atomic.Int32) {
	hold, count = make(chan struct{}), &atomic.Int32{}
	local.onSubscribe = func() { count.Add(1); <-hold }
	return hold, count
}
