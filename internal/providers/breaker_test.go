package providers

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"
)

func TestCircuitBreakerOpensAndDoublesCooldown(t *testing.T) {
	b := NewCircuitBreaker("openai", 3, 20*time.Millisecond)
	now := time.Now()
	b.now = func() time.Time { return now }
	for i := 0; i < 3; i++ {
		if err := b.Allow(); err != nil {
			t.Fatal(err)
		}
		b.Failure()
	}
	if b.Stats().State != BreakerOpen {
		t.Fatalf("state %s", b.Stats().State)
	}
	if err := b.Allow(); err == nil {
		t.Fatal("open breaker should refuse")
	}
	now = now.Add(25 * time.Millisecond)
	if err := b.Allow(); err != nil {
		t.Fatal(err)
	}
	if b.Stats().State != BreakerHalfOpen {
		t.Fatalf("expected half-open, got %s", b.Stats().State)
	}
	b.Failure()
	if b.Stats().State != BreakerOpen {
		t.Fatal("failed probe should reopen")
	}
	if b.Stats().Cooldown < 40*time.Millisecond {
		t.Fatalf("cooldown should double, got %s", b.Stats().Cooldown)
	}
}

func TestCircuitBreakerHooksRunWithoutLock(t *testing.T) {
	b := NewCircuitBreaker("mcp", 1, time.Second)
	var wg sync.WaitGroup
	b.OnChange(func(name, from, to string, stats BreakerStats) {
		_ = b.Stats()
		wg.Done()
	})
	wg.Add(1)
	b.Failure()
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("hook deadlocked while reading stats")
	}
}

func TestCircuitBreakerConcurrentRace(t *testing.T) {
	b := NewCircuitBreaker("race", 8, time.Millisecond)
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				_ = b.Allow()
				if (i+j)%3 == 0 {
					b.Failure()
				} else {
					b.Success()
				}
				_ = b.Stats()
			}
		}(i)
	}
	wg.Wait()
}

func TestCancelledCallsDoNotOpenTheBreaker(t *testing.T) {
	arrived := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		arrived <- struct{}{}
		<-r.Context().Done()
	}))
	defer server.Close()
	t.Setenv("AGENT_FACTORY_PROVIDER", "openai-compatible")
	t.Setenv("OPENAI_COMPATIBLE_BASE_URL", server.URL)
	t.Setenv("OPENAI_COMPATIBLE_API_KEY", "test")
	t.Setenv("OPENAI_COMPATIBLE_MODEL", "test-model-cancelled-calls")
	p := SelectFromEnv()
	call := func(run func(context.Context) error) {
		t.Helper()
		for range 6 {
			ctx, cancel := context.WithCancel(context.Background())
			go func() {
				<-arrived
				cancel()
			}()
			if err := run(ctx); err == nil {
				t.Fatal("a cancelled call succeeded")
			}
		}
		if stats := DefaultBreaker("openai:test-model-cancelled-calls").Stats(); stats.State != BreakerClosed || stats.Failures != 0 {
			t.Fatalf("%+v", stats)
		}
	}
	call(func(ctx context.Context) error {
		_, err := p.Complete(ctx, Request{})
		return err
	})
	call(func(ctx context.Context) error {
		_, err := p.(Streamer).Stream(ctx, Request{}, func(string) {})
		return err
	})
}
