package clock

import (
	"sync"
	"time"
)

type Clock interface {
	Now() time.Time
	NowISO() string
}

type Real struct{}

func (Real) Now() time.Time   { return time.Now().UTC() }
func (c Real) NowISO() string { return c.Now().Format(time.RFC3339Nano) }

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
func (f *Frozen) NowISO() string { return f.Now().Format(time.RFC3339Nano) }
func (f *Frozen) Advance(d time.Duration) {
	f.mu.Lock()
	f.T = f.T.Add(d)
	f.mu.Unlock()
}
