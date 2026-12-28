package providers

import (
	"context"
	"net/http"
	"testing"
	"time"
)

func TestParseRetryAfterDeltaSecondsAndHTTPDate(t *testing.T) {
	d, ok := parseRetryAfter("2")
	if !ok || d != 2*time.Second {
		t.Fatalf("delta-seconds: %v %v", d, ok)
	}
	d, ok = parseRetryAfter("0")
	if !ok || d != 0 {
		t.Fatalf("zero delta: %v %v", d, ok)
	}
	when := time.Now().Add(3 * time.Second).UTC().Format(http.TimeFormat)
	d, ok = parseRetryAfter(when)
	if !ok || d <= 0 || d > 4*time.Second {
		t.Fatalf("http-date: %v %v", d, ok)
	}
	past := time.Now().Add(-time.Minute).UTC().Format(http.TimeFormat)
	d, ok = parseRetryAfter(past)
	if !ok || d != 0 {
		t.Fatalf("past http-date: %v %v", d, ok)
	}
	if _, ok := parseRetryAfter("soon"); ok {
		t.Fatal("invalid Retry-After should be ignored")
	}
}

func TestBackoffHonorsRetryAfterCapAndJitter(t *testing.T) {
	t.Setenv("AGENT_FACTORY_RETRY_MAX", "50ms")
	wait := backoffDuration(0, 429, "2")
	if wait > 75*time.Millisecond {
		t.Fatalf("Retry-After was not capped: %s", wait)
	}
	t.Setenv("AGENT_FACTORY_RETRY_BASE", "20ms")
	seen := map[time.Duration]bool{}
	for i := 0; i < 20; i++ {
		d := backoffDuration(1, 503, "")
		if d < 40*time.Millisecond || d > 75*time.Millisecond {
			t.Fatalf("jittered backoff out of range: %s", d)
		}
		seen[d] = true
	}
	if len(seen) < 2 {
		t.Fatalf("expected jittered backoff, got %#v", seen)
	}
}

func TestSleepContextHonorsCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepContext(ctx, time.Second); err == nil {
		t.Fatal("cancelled context should stop backoff")
	}
}

func TestEscalateMaxTokensCaps(t *testing.T) {
	if got := EscalateMaxTokens(8192, false); got != 16384 {
		t.Fatalf("escalate=%d", got)
	}
	if got := EscalateMaxTokens(16384, false); got != 16384 {
		t.Fatalf("cap=%d", got)
	}
	if got := EscalateMaxTokens(16384, true); got != 32768 {
		t.Fatalf("reasoning escalate=%d", got)
	}
	if got := EscalateMaxTokens(32768, true); got != 32768 {
		t.Fatalf("reasoning cap=%d", got)
	}
}

func TestReasoningModelDefaultTokens(t *testing.T) {
	if DefaultCompletionTokens("gpt-4o-mini", "") != DefaultMaxTokens {
		t.Fatal("non-reasoning default")
	}
	if DefaultCompletionTokens("openai/o3-mini", "") != ReasoningMaxTokens {
		t.Fatal("reasoning model default")
	}
	if DefaultCompletionTokens("mock", "low") != ReasoningMaxTokens {
		t.Fatal("reasoning effort default")
	}
}
