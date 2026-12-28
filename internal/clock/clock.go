package clock

import (
	"sync"
	"time"
)

// RFC3339FixedNano is the canonical UTC timestamp layout: always nine
// fractional digits so lexicographic order matches chronological order.
const RFC3339FixedNano = "2006-01-02T15:04:05.000000000Z"

type Clock interface {
	Now() time.Time
	NowISO() string
}

type Real struct{}

func (Real) Now() time.Time   { return time.Now().UTC() }
func (c Real) NowISO() string { return Format(c.Now()) }

type Frozen struct {
	mu sync.Mutex
	T  time.Time
}

func NewFrozen() *Frozen {
	return &Frozen{T: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)}
}

func (f *Frozen) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.T
}
func (f *Frozen) NowISO() string { return Format(f.Now()) }
func (f *Frozen) Advance(d time.Duration) {
	f.mu.Lock()
	f.T = f.T.Add(d)
	f.mu.Unlock()
}

// Format emits a UTC timestamp in RFC3339FixedNano.
func Format(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(RFC3339FixedNano)
}

// Parse accepts RFC3339FixedNano, RFC3339Nano, and RFC3339.
func Parse(v string) (time.Time, error) {
	if v == "" {
		return time.Time{}, nil
	}
	if t, err := time.Parse(RFC3339FixedNano, v); err == nil {
		return t.UTC(), nil
	}
	if t, err := time.Parse(time.RFC3339Nano, v); err == nil {
		return t.UTC(), nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// Normalize rewrites a stored timestamp into RFC3339FixedNano when it parses.
func Normalize(v string) string {
	t, err := Parse(v)
	if err != nil || t.IsZero() {
		return v
	}
	return Format(t)
}

// After reports whether a is strictly after b using parsed times.
func After(a, b string) bool {
	ta, ea := Parse(a)
	tb, eb := Parse(b)
	if ea != nil || eb != nil {
		return a > b
	}
	return ta.After(tb)
}

// Before reports whether a is strictly before b using parsed times.
func Before(a, b string) bool {
	ta, ea := Parse(a)
	tb, eb := Parse(b)
	if ea != nil || eb != nil {
		return a < b
	}
	return ta.Before(tb)
}

// Compare returns -1, 0, or 1 using parsed times.
func Compare(a, b string) int {
	ta, ea := Parse(a)
	tb, eb := Parse(b)
	if ea != nil || eb != nil {
		switch {
		case a < b:
			return -1
		case a > b:
			return 1
		default:
			return 0
		}
	}
	switch {
	case ta.Before(tb):
		return -1
	case ta.After(tb):
		return 1
	default:
		return 0
	}
}
