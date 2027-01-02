package target

import (
	"context"
	"fmt"
	"sync"
)

type Capabilities struct {
	RemembersKey        bool
	CanLookup           bool
	ConditionalOnFacts  bool
	LongestDelaySeconds float64
	SupportsUndo        bool
}

// Readback is a post-delivery observation of target state.
type Readback struct {
	State    string
	Observed map[string]any
	Note     string
	Err      string
}

// Verifier is implemented by targets that can confirm a delivered change.
type Verifier interface {
	Verify(key string, expected map[string]any) Readback
}

// ContextVerifier confirms a delivered change with request context, including tenant.
type ContextVerifier interface {
	VerifyContext(ctx context.Context, key string, expected map[string]any) Readback
}

// Undoer is implemented by targets that can reverse a delivered change.
type Undoer interface {
	SupportsUndo() bool
	Undo(key string, content, prior map[string]any) SendResult
}

// ContextUndoer reverses a delivered change with request context, including tenant.
type ContextUndoer interface {
	UndoContext(ctx context.Context, key string, content, prior map[string]any) SendResult
}

// ContextReader reads target state with request context, including tenant.
type ContextReader interface {
	ReadStateContext(ctx context.Context) (map[string]any, error)
}

// ContextLookup looks up a send with request context, including tenant.
type ContextLookup interface {
	LookupContext(ctx context.Context, key string) *SendResult
	RemembersContext(ctx context.Context, key string) bool
}

type SendResult struct {
	Applied   *bool
	Proof     string
	LostReply bool
}

type Target interface {
	Name() string
	Capabilities() Capabilities
	ReadState() (map[string]any, error)
	Send(key string, content, reliedOn map[string]any) SendResult
	Lookup(key string) *SendResult
	Remembers(key string) bool
}

// ContextSender is implemented by targets that can propagate request context.
type ContextSender interface {
	SendContext(ctx context.Context, key string, content, reliedOn map[string]any) SendResult
}

// ReadState reads the target's state, under ctx when the target takes one.
func ReadState(ctx context.Context, tgt Target) (map[string]any, error) {
	if reader, ok := tgt.(ContextReader); ok {
		return reader.ReadStateContext(ctx)
	}
	return tgt.ReadState()
}

// Lookup finds an earlier send, under ctx when the target takes one.
func Lookup(ctx context.Context, tgt Target, key string) *SendResult {
	if lookup, ok := tgt.(ContextLookup); ok {
		return lookup.LookupContext(ctx, key)
	}
	return tgt.Lookup(key)
}

// Remembers reports whether the target knows key, under ctx when it takes one.
func Remembers(ctx context.Context, tgt Target, key string) bool {
	if lookup, ok := tgt.(ContextLookup); ok {
		return lookup.RemembersContext(ctx, key)
	}
	return tgt.Remembers(key)
}

func Bool(v bool) *bool { return &v }

type Fake struct {
	mu             sync.Mutex
	N              string
	Caps           Capabilities
	State          map[string]any
	Applied        map[string]map[string]any
	Effects        int
	LoseNextReply  bool
	RefuseNext     bool
	DelayApply     bool
	Pending        map[string]map[string]any
	Unreadable     bool
	Now            float64
	PendingVisible map[string]float64
	UndoDisabled   bool
	Undone         map[string]bool
}

func NewFake() *Fake {
	return &Fake{
		N:              "fake",
		Caps:           Capabilities{RemembersKey: true, CanLookup: true, ConditionalOnFacts: true, LongestDelaySeconds: 5, SupportsUndo: true},
		State:          map[string]any{},
		Applied:        map[string]map[string]any{},
		Pending:        map[string]map[string]any{},
		PendingVisible: map[string]float64{},
		Undone:         map[string]bool{},
	}
}

func (f *Fake) Name() string { return f.N }
func (f *Fake) Capabilities() Capabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	caps := f.Caps
	caps.SupportsUndo = !f.UndoDisabled
	return caps
}

func (f *Fake) SupportsUndo() bool {
	return f.Capabilities().SupportsUndo
}

func (f *Fake) Verify(key string, expected map[string]any) Readback {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Unreadable {
		return Readback{State: "still_waiting", Note: "target state cannot be read", Err: "target state cannot be read"}
	}
	f.revealDue()
	if _, pending := f.Pending[key]; pending {
		return Readback{State: "still_waiting", Observed: cloneAnyMap(f.State), Note: "change is not visible yet"}
	}
	observed := cloneAnyMap(f.State)
	if contentMatches(observed, expected) {
		return Readback{State: "matched", Observed: observed, Note: "readback matches the delivered change"}
	}
	if _, applied := f.Applied[key]; !applied {
		return Readback{State: "still_waiting", Observed: observed, Note: "delivered key is not visible yet"}
	}
	return Readback{State: "not_matched", Observed: observed, Note: "readback differs from the delivered change"}
}

func (f *Fake) Undo(key string, content, prior map[string]any) SendResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.UndoDisabled {
		return SendResult{Applied: Bool(false), Proof: "target does not support undo"}
	}
	if f.Undone[key] {
		return SendResult{Applied: Bool(false), Proof: "already undone"}
	}
	if prior != nil {
		for k, v := range prior {
			f.State[k] = v
		}
	}
	for k := range content {
		if prior == nil {
			delete(f.State, k)
			continue
		}
		if _, ok := prior[k]; !ok {
			delete(f.State, k)
		}
	}
	delete(f.Applied, key)
	f.Undone[key] = true
	return SendResult{Applied: Bool(true), Proof: "reversed"}
}

func cloneAnyMap(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func contentMatches(observed, expected map[string]any) bool {
	if expected == nil {
		return true
	}
	for k, want := range expected {
		got, ok := observed[k]
		if !ok {
			return false
		}
		if fmt.Sprint(got) == fmt.Sprint(want) {
			continue
		}
		gf, gok := asFloat(got)
		wf, wok := asFloat(want)
		if gok && wok && gf == wf {
			continue
		}
		return false
	}
	return true
}

func asFloat(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	default:
		return 0, false
	}
}

func (f *Fake) ReadState() (map[string]any, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Unreadable {
		return nil, errUnreadable
	}
	out := map[string]any{}
	for k, v := range f.State {
		out[k] = v
	}
	return out, nil
}

var errUnreadable = errString("target state cannot be read")

type errString string

func (e errString) Error() string { return string(e) }

func (f *Fake) Send(key string, content, reliedOn map[string]any) SendResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Caps.RemembersKey {
		if _, ok := f.Applied[key]; ok {
			return SendResult{Applied: Bool(true), Proof: "repeat recognized; original effect kept"}
		}
	}
	if f.Caps.ConditionalOnFacts {
		for fact, expected := range reliedOn {
			if fmt.Sprint(f.State[fact]) != fmt.Sprint(expected) {
				return SendResult{Applied: Bool(false), Proof: "relied-on facts changed"}
			}
		}
	}
	if f.RefuseNext {
		f.RefuseNext = false
		return SendResult{Applied: Bool(false), Proof: "target refused"}
	}
	if f.DelayApply {
		f.Pending[key] = content
		f.PendingVisible[key] = f.Now + f.Caps.LongestDelaySeconds
		if f.LoseNextReply {
			f.LoseNextReply = false
			return SendResult{Proof: "reply lost", LostReply: true}
		}
		return SendResult{Proof: "accepted, not yet visible"}
	}
	f.apply(key, content)
	if f.LoseNextReply {
		f.LoseNextReply = false
		return SendResult{Proof: "reply lost", LostReply: true}
	}
	return SendResult{Applied: Bool(true), Proof: "applied"}
}

func (f *Fake) Lookup(key string) *SendResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Caps.CanLookup {
		return nil
	}
	f.revealDue()
	if _, ok := f.Applied[key]; ok {
		return &SendResult{Applied: Bool(true), Proof: "lookup found the change"}
	}
	if _, ok := f.Pending[key]; ok {
		return &SendResult{Proof: "not found yet"}
	}
	return &SendResult{Proof: "not found"}
}

func (f *Fake) Remembers(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.Caps.RemembersKey {
		return false
	}
	f.revealDue()
	_, a := f.Applied[key]
	_, p := f.Pending[key]
	return a || p
}

func (f *Fake) Advance(seconds float64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.Now += seconds
	f.revealDue()
}

func (f *Fake) apply(key string, content map[string]any) {
	if _, ok := f.Applied[key]; ok {
		return
	}
	f.Applied[key] = content
	for k, v := range content {
		f.State[k] = v
	}
	f.Effects++
}

func (f *Fake) revealDue() {
	for key, when := range f.PendingVisible {
		if f.Now >= when {
			content := f.Pending[key]
			delete(f.Pending, key)
			delete(f.PendingVisible, key)
			f.apply(key, content)
		}
	}
}

func (f *Fake) EffectCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Effects
}
