package target

import (
	"testing"
)

func TestFakeSendLookupVerifyAndUndo(t *testing.T) {
	f := NewFake()
	if f.Name() != "fake" {
		t.Fatalf("name %s", f.Name())
	}
	if !f.SupportsUndo() || !f.Capabilities().CanLookup {
		t.Fatal("expected default capabilities")
	}
	if Bool(true) == nil || *Bool(false) {
		t.Fatal("Bool helper")
	}

	got := f.Send("k1", map[string]any{"n": 2, "label": "a"}, nil)
	if got.Applied == nil || !*got.Applied || f.EffectCount() != 1 {
		t.Fatalf("send %#v effects %d", got, f.EffectCount())
	}
	repeat := f.Send("k1", map[string]any{"n": 9}, nil)
	if repeat.Proof != "repeat recognized; original effect kept" || f.EffectCount() != 1 {
		t.Fatalf("repeat %#v effects %d", repeat, f.EffectCount())
	}
	if !f.Remembers("k1") {
		t.Fatal("expected remembered key")
	}
	look := f.Lookup("k1")
	if look == nil || look.Applied == nil || !*look.Applied {
		t.Fatalf("lookup %#v", look)
	}
	if missing := f.Lookup("missing"); missing == nil || missing.Proof != "not found" {
		t.Fatalf("missing lookup %#v", missing)
	}

	state, err := f.ReadState()
	if err != nil || state["n"] != 2 {
		t.Fatalf("state %#v %v", state, err)
	}
	if rb := f.Verify("k1", map[string]any{"n": 2.0, "label": "a"}); rb.State != "matched" {
		t.Fatalf("verify match %#v", rb)
	}
	if rb := f.Verify("k1", map[string]any{"n": 3}); rb.State != "not_matched" {
		t.Fatalf("verify mismatch %#v", rb)
	}
	if rb := f.Verify("other", map[string]any{"missing": true}); rb.State != "still_waiting" {
		t.Fatalf("verify unseen %#v", rb)
	}

	undo := f.Undo("k1", map[string]any{"n": 2, "label": "a"}, map[string]any{"n": 1})
	if undo.Applied == nil || !*undo.Applied {
		t.Fatalf("undo %#v", undo)
	}
	if again := f.Undo("k1", map[string]any{"n": 2}, nil); again.Proof != "already undone" {
		t.Fatalf("second undo %#v", again)
	}
}

func TestFakeRefusalFactsDelayAndUnreadable(t *testing.T) {
	f := NewFake()
	f.State["ready"] = "yes"
	if got := f.Send("cond", map[string]any{"n": 1}, map[string]any{"ready": "no"}); got.Applied == nil || *got.Applied {
		t.Fatalf("conditional %#v", got)
	}

	f.RefuseNext = true
	if got := f.Send("refuse", map[string]any{"n": 1}, nil); got.Proof != "target refused" {
		t.Fatalf("refuse %#v", got)
	}

	f.DelayApply = true
	f.LoseNextReply = true
	lost := f.Send("delay", map[string]any{"n": 4}, nil)
	if !lost.LostReply {
		t.Fatalf("lost delay %#v", lost)
	}
	if rb := f.Verify("delay", map[string]any{"n": 4}); rb.State != "still_waiting" {
		t.Fatalf("pending verify %#v", rb)
	}
	if look := f.Lookup("delay"); look == nil || look.Proof != "not found yet" {
		t.Fatalf("pending lookup %#v", look)
	}
	if !f.Remembers("delay") {
		t.Fatal("pending key should be remembered")
	}
	f.Advance(5)
	if rb := f.Verify("delay", map[string]any{"n": 4}); rb.State != "matched" {
		t.Fatalf("after delay %#v", rb)
	}

	f.DelayApply = false
	f.LoseNextReply = true
	if got := f.Send("lost", map[string]any{"ok": true}, nil); !got.LostReply || f.EffectCount() < 2 {
		t.Fatalf("lost apply %#v effects %d", got, f.EffectCount())
	}

	f.Unreadable = true
	if _, err := f.ReadState(); err == nil {
		t.Fatal("expected unreadable state")
	}
	if rb := f.Verify("lost", nil); rb.State != "still_waiting" || rb.Err == "" {
		t.Fatalf("unreadable verify %#v", rb)
	}

	f.Unreadable = false
	f.UndoDisabled = true
	if f.SupportsUndo() {
		t.Fatal("undo should be disabled")
	}
	if got := f.Undo("lost", map[string]any{"ok": true}, nil); got.Proof != "target does not support undo" {
		t.Fatalf("disabled undo %#v", got)
	}

	f.Caps.CanLookup = false
	if f.Lookup("lost") != nil {
		t.Fatal("lookup should be unavailable")
	}
	f.Caps.RemembersKey = false
	if f.Remembers("lost") {
		t.Fatal("memory should be off")
	}

	plain := NewFake()
	plain.Undo("fresh", map[string]any{"x": 1, "y": 2}, nil)
	state, err := plain.ReadState()
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := state["x"]; ok {
		t.Fatalf("undo without prior should drop keys: %#v", state)
	}
}
