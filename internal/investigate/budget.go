package investigate

import "fmt"

// Budget counts every investigation tool call. A call that would pass the
// cap is refused and is not executed.
type Budget struct {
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
	return b.UsedTokens+n > b.MaxTokens
}
