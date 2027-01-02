package engine

import (
	"context"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

func TestAsOfObserveLeavesOutRetainedFactsFromAfterTheCutoff(t *testing.T) {
	clk := clock.NewFrozen()
	f, err := Open(t.TempDir()+"/asof-retained.db", providers.NewOffline(), clk)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	d := defineWave1(t, f)
	hold := false
	present := func(name string) []InlineEvidence {
		return []InlineEvidence{{Name: name, Status: model.EvidencePresent, Value: name, Source: "inline"}}
	}
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "x", AutoAdvance: &hold, Evidence: present("before")})
	if err != nil {
		t.Fatal(err)
	}
	cutoff := clk.NowISO()
	names := func(ctx context.Context) map[string]bool {
		t.Helper()
		snap, err := f.observe(ctx, c.ID, []string{"before", "after"}, nil)
		if err != nil {
			t.Fatal(err)
		}
		facts, err := f.SnapshotFacts(snap.ID)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, fact := range facts {
			out[fact.Name] = fact.Status == model.EvidencePresent
		}
		return out
	}
	asOf := WithAsOf(context.Background(), cutoff, "")
	if got := names(asOf); !got["before"] {
		t.Fatalf("evidence from before the cutoff is gone: %v", got)
	}
	clk.Advance(time.Hour)
	if _, err := f.observe(context.Background(), c.ID, nil, present("after")); err != nil {
		t.Fatal(err)
	}
	if got := names(context.Background()); !got["after"] {
		t.Fatalf("a live run lost retained evidence: %v", got)
	}
	if got := names(asOf); got["after"] {
		t.Fatalf("an as-of run saw later evidence: %v", got)
	}
}
