package providers

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"
)

const (
	BreakerClosed   = "closed"
	BreakerOpen     = "open"
	BreakerHalfOpen = "half_open"
)

// BreakerStats is a snapshot of circuit-breaker counters.
type BreakerStats struct {
	State            string        `json:"state"`
	Failures         int           `json:"failures"`
	Successes        int           `json:"successes"`
	ConsecutiveFails int           `json:"consecutive_fails"`
	Cooldown         time.Duration `json:"cooldown"`
	OpenedAt         time.Time     `json:"opened_at,omitempty"`
}

// BreakerHook observes state transitions. Hooks run without the breaker lock.
type BreakerHook func(name, from, to string, stats BreakerStats)

// CircuitBreaker is a 3-state breaker with doubling cooldown after failed probes.
type CircuitBreaker struct {
	name             string
	threshold        int
	cooldown         time.Duration
	maxCooldown      time.Duration
	mu               sync.Mutex
	state            string
	consecutiveFails int
	failures         int
	successes        int
	openedAt         time.Time
	hooks            []BreakerHook
	now              func() time.Time
}

// NewCircuitBreaker builds a breaker. threshold defaults to 5, cooldown to 1s.
func NewCircuitBreaker(name string, threshold int, cooldown time.Duration) *CircuitBreaker {
	if threshold <= 0 {
		threshold = 5
	}
	if cooldown <= 0 {
		cooldown = time.Second
	}
	return &CircuitBreaker{
		name: name, threshold: threshold, cooldown: cooldown,
		maxCooldown: 2 * time.Minute, state: BreakerClosed, now: time.Now,
	}
}

// OnChange registers a lock-free transition hook.
func (b *CircuitBreaker) OnChange(hook BreakerHook) {
	if b == nil || hook == nil {
		return
	}
	b.mu.Lock()
	b.hooks = append(b.hooks, hook)
	b.mu.Unlock()
}

// Allow reports whether a call may proceed. Open breakers admit one half-open probe after cooldown.
func (b *CircuitBreaker) Allow() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	now := b.now()
	switch b.state {
	case BreakerOpen:
		if now.Sub(b.openedAt) >= b.cooldown {
			from := b.state
			b.state = BreakerHalfOpen
			stats := b.statsLocked()
			hooks := append([]BreakerHook{}, b.hooks...)
			b.mu.Unlock()
			fireHooks(hooks, b.name, from, BreakerHalfOpen, stats)
			return nil
		}
		b.mu.Unlock()
		return fmt.Errorf("circuit breaker %s is open", b.name)
	default:
		b.mu.Unlock()
		return nil
	}
}

// Success records a successful call and closes a half-open breaker.
func (b *CircuitBreaker) Success() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.successes++
	b.consecutiveFails = 0
	from := b.state
	if b.state != BreakerClosed {
		b.state = BreakerClosed
		b.cooldown = b.cooldown / 2
		if b.cooldown < time.Second {
			b.cooldown = time.Second
		}
	}
	to := b.state
	stats := b.statsLocked()
	hooks := append([]BreakerHook{}, b.hooks...)
	b.mu.Unlock()
	if from != to {
		fireHooks(hooks, b.name, from, to, stats)
	}
}

// Failure records a failed call, opening or re-opening with doubled cooldown.
func (b *CircuitBreaker) Failure() {
	if b == nil {
		return
	}
	b.mu.Lock()
	b.failures++
	b.consecutiveFails++
	from := b.state
	switch b.state {
	case BreakerHalfOpen:
		b.state = BreakerOpen
		b.openedAt = b.now()
		b.cooldown *= 2
		if b.cooldown > b.maxCooldown {
			b.cooldown = b.maxCooldown
		}
	case BreakerClosed:
		if b.consecutiveFails >= b.threshold {
			b.state = BreakerOpen
			b.openedAt = b.now()
		}
	}
	to := b.state
	stats := b.statsLocked()
	hooks := append([]BreakerHook{}, b.hooks...)
	b.mu.Unlock()
	if from != to {
		fireHooks(hooks, b.name, from, to, stats)
	}
}

// record counts the result of one call. A call that its caller cancelled says
// nothing about the provider, so it must not stop anyone else's calls.
func (b *CircuitBreaker) record(ctx context.Context, err error) {
	switch {
	case err == nil:
		b.Success()
	case !errors.Is(ctx.Err(), context.Canceled):
		b.Failure()
	}
}

// Stats returns a lock-safe snapshot.
func (b *CircuitBreaker) Stats() BreakerStats {
	if b == nil {
		return BreakerStats{State: BreakerClosed}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.statsLocked()
}

func (b *CircuitBreaker) statsLocked() BreakerStats {
	return BreakerStats{
		State: b.state, Failures: b.failures, Successes: b.successes,
		ConsecutiveFails: b.consecutiveFails, Cooldown: b.cooldown, OpenedAt: b.openedAt,
	}
}

func fireHooks(hooks []BreakerHook, name, from, to string, stats BreakerStats) {
	for _, hook := range hooks {
		hook(name, from, to, stats)
	}
}

// BreakerSet stores named breakers for providers and MCP servers.
type BreakerSet struct {
	mu       sync.Mutex
	breakers map[string]*CircuitBreaker
}

func NewBreakerSet() *BreakerSet {
	return &BreakerSet{breakers: map[string]*CircuitBreaker{}}
}

func (s *BreakerSet) For(name string) *CircuitBreaker {
	if s == nil {
		return NewCircuitBreaker(name, 5, time.Second)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if b := s.breakers[name]; b != nil {
		return b
	}
	b := NewCircuitBreaker(name, 5, time.Second)
	s.breakers[name] = b
	return b
}

var defaultBreakers = NewBreakerSet()

// DefaultBreaker returns the process-wide breaker for a provider or MCP name.
func DefaultBreaker(name string) *CircuitBreaker {
	return defaultBreakers.For(name)
}

// hookRace is used by tests to prove callbacks run without the breaker lock.
var hookRace atomic.Int32
