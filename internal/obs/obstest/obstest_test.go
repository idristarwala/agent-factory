package obstest_test

import (
	"context"
	"testing"

	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/obs/obstest"
)

func TestRecorderReturnsFinishedSpansByName(t *testing.T) {
	recorder := obstest.Record(t)
	_, span := obs.Start(context.Background(), "one", obs.WithAttrs("size", 2))
	if len(recorder.Named("one")) != 0 {
		t.Error("an unfinished span was returned")
	}
	span.End()
	found := recorder.Named("one")
	if len(found) != 1 || obstest.Attr(found[0], "size") != int64(2) || obstest.Attr(found[0], "missing") != nil {
		t.Errorf("found %v", found)
	}
	if len(recorder.Named("two")) != 0 {
		t.Error("a span that never ran was returned")
	}
}
