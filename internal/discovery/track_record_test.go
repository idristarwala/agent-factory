package discovery

import (
	"slices"
	"testing"

	"github.com/idristarwala/agent-factory/internal/model"
)

func TestATrackRecordOnlyReordersHypotheses(t *testing.T) {
	same := func(name string) string { return name }
	start := []string{"shrink", "new", "stockout", "mixed", "short"}
	tracks := []model.OutcomeTrack{
		{FindingType: "stockout", Kind: "finding", Scored: 2, Held: 2, MeanScore: 1},
		{FindingType: "stockout", Kind: "action", Scored: 2, Held: 1, MeanScore: 0.6},
		{FindingType: "shrink", Kind: "finding", Scored: 4, MeanScore: 0.1},
		{FindingType: "mixed", Kind: "finding", Scored: 4, Held: 2, MeanScore: 0.5},
		{FindingType: "short", Kind: "finding", Scored: 2, Held: 2, MeanScore: 1},
	}
	got := RankByTrackRecord(start, tracks, same)
	if want := []string{"stockout", "new", "mixed", "short", "shrink"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if !slices.Equal(RankByTrackRecord(start, nil, same), start) {
		t.Fatal("the order changed without a track record")
	}
}
