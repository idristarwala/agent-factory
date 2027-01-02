package target_test

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/target"
)

type binder struct {
	target.Target
	ctx context.Context
}

func (b binder) WithContext(ctx context.Context) target.Target {
	b.ctx = ctx
	return b
}

func TestBindGivesTheContextToATargetThatTakesOne(t *testing.T) {
	type key struct{}
	ctx := context.WithValue(context.Background(), key{}, "here")
	plain := target.NewFake()
	if target.Bind(ctx, plain) != target.Target(plain) {
		t.Error("a target without a context was changed")
	}
	bound, ok := target.Bind(ctx, binder{Target: plain}).(binder)
	if !ok || bound.ctx.Value(key{}) != "here" {
		t.Error("the context did not reach the target")
	}
}
