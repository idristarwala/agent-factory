package target_test

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/target"
)

type contextKey struct{}

// scoped answers from the context it is given.
type scoped struct{ target.Target }

func (scoped) ReadStateContext(ctx context.Context) (map[string]any, error) {
	return map[string]any{"from": ctx.Value(contextKey{})}, nil
}

func (scoped) LookupContext(ctx context.Context, _ string) *target.SendResult {
	proof, _ := ctx.Value(contextKey{}).(string)
	return &target.SendResult{Proof: proof}
}

func (scoped) RemembersContext(ctx context.Context, _ string) bool {
	return ctx.Value(contextKey{}) != nil
}

func TestReadsCarryTheContextWhenTheTargetTakesOne(t *testing.T) {
	ctx := context.WithValue(context.Background(), contextKey{}, "here")
	tgt := scoped{target.NewFake()}
	if state, err := target.ReadState(ctx, tgt); err != nil || state["from"] != "here" {
		t.Errorf("state %v, %v", state, err)
	}
	if found := target.Lookup(ctx, tgt, "k"); found == nil || found.Proof != "here" {
		t.Errorf("lookup %+v", found)
	}
	if !target.Remembers(ctx, tgt, "k") {
		t.Error("the context did not reach Remembers")
	}
}

func TestReadsWorkForATargetWithoutAContext(t *testing.T) {
	ctx, fake := context.Background(), target.NewFake()
	fake.State = map[string]any{"price": 5}
	fake.Send("k", map[string]any{"price": 6}, nil)
	if state, err := target.ReadState(ctx, fake); err != nil || state["price"] != 6 {
		t.Errorf("state %v, %v", state, err)
	}
	if found := target.Lookup(ctx, fake, "k"); found == nil || found.Applied == nil || !*found.Applied {
		t.Errorf("lookup %+v", found)
	}
	if !target.Remembers(ctx, fake, "k") || target.Remembers(ctx, fake, "other") {
		t.Error("the fake remembers the wrong keys")
	}
}
