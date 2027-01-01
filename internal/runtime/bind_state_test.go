package runtime

import (
	"strings"
	"testing"
)

func TestBindStateSharesTokenSinksAcrossRunners(t *testing.T) {
	host := newLoopHost(t, nil)
	state := New(host)
	a := New(host)
	b := New(host)
	a.BindState(state)
	b.BindState(state)
	var got strings.Builder
	a.SetTokenSink("case-stream", func(delta string) { got.WriteString(delta) })
	b.PublishToken("case-stream", "shared sink")
	b.FlushTokenRedactor("case-stream")
	if !strings.Contains(got.String(), "shared sink") {
		t.Fatalf("bound runners did not share the sink: %q", got.String())
	}
}
