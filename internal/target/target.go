package target

import (
	"fmt"
	"sync"
)

type Capabilities struct {
	RemembersKey        bool
	CanLookup           bool
	ConditionalOnFacts  bool
	LongestDelaySeconds float64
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
}

func NewFake() *Fake {
	return &Fake{
		N:              "fake",
		Caps:           Capabilities{RemembersKey: true, CanLookup: true, ConditionalOnFacts: true, LongestDelaySeconds: 5},
		State:          map[string]any{},
		Applied:        map[string]map[string]any{},
		Pending:        map[string]map[string]any{},
		PendingVisible: map[string]float64{},
	}
}

func (f *Fake) Name() string { return f.N }
func (f *Fake) Capabilities() Capabilities {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.Caps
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
