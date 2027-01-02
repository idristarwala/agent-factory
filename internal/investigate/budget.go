package investigate

import (
	"fmt"
	"sync"
)

// Budget counts every investigation tool call. A call that would pass the
// cap is refused and is not executed.
type Budget struct {
	mu         sync.Mutex
	MaxCalls   int
	MaxTokens  int
	UsedCalls  int
	UsedTokens int
}

// Charge records one tool call. Nested calls from a script each count.
func (b *Budget) Charge() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.MaxCalls > 0 && b.UsedCalls >= b.MaxCalls {
		return fmt.Errorf("investigation tool budget exhausted after %d calls", b.MaxCalls)
	}
	b.UsedCalls++
	return nil
}

// ChargeTokens records tokens spent by a model turn.
func (b *Budget) ChargeTokens(n int) error {
	if b == nil || n <= 0 {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.MaxTokens > 0 && b.UsedTokens+n > b.MaxTokens {
		return fmt.Errorf("investigation token budget exhausted")
	}
	b.UsedTokens += n
	return nil
}

// WouldExceedTokens reports whether another call of n tokens would pass the cap.
func (b *Budget) WouldExceedTokens(n int) bool {
	if b == nil || b.MaxTokens <= 0 || n <= 0 {
		return false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.UsedTokens+n > b.MaxTokens
}

// Calls returns how many tool calls this budget has charged.
func (b *Budget) Calls() int {
	if b == nil {
		return 0
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.UsedCalls
}
