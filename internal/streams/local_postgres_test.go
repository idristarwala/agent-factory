package streams

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

// PostgreSQL has no poll to fall back on, so an append that is missed while Wait
// subscribes would leave it waiting for the whole timeout. Holding the
// subscription back keeps Wait at that point while the message is committed.
func TestPostgresWaitKeepsAnAppendMadeWhileItSubscribes(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	local := NewLocal(st)
	ctx := context.Background()
	id := fmt.Sprintf("wait-race-%d", time.Now().UnixNano())
	if _, err := local.Ensure(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	type result struct {
		got  ReadResult
		err  error
		took time.Duration
	}
	done := make(chan result, 1)
	hold, _ := holdSubscribe(local)
	go func() {
		began := time.Now()
		got, err := local.Wait(ctx, id, "-1", 5*time.Second)
		done <- result{got, err, time.Since(began)}
	}()
	time.Sleep(200 * time.Millisecond)
	_, err = st.AppendStream(id, []byte(`1`), model.StreamAppend{})
	time.Sleep(200 * time.Millisecond)
	close(hold)
	if err != nil {
		t.Fatal(err)
	}
	if r := <-done; r.err != nil || len(r.got.Messages) != 1 || r.took > 2*time.Second {
		t.Fatalf("%d messages after %s, %v", len(r.got.Messages), r.took, r.err)
	}
}
