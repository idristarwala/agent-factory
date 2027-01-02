package discovery

import (
	"math"
	"sort"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// RankByTrackRecord moves hypotheses whose kind held up in verified outcomes to
// the front, and the kinds that mostly failed to the back. The order within each
// group stays. It changes only what is looked at first: every hypothesis still
// has to pass the same discovery and holdout tests.
func RankByTrackRecord[T any](items []T, tracks []model.OutcomeTrack, mechanism func(T) string) []T {
	tiers := mechanismTiers(tracks)
	if len(tiers) == 0 {
		return items
	}
	out := append([]T{}, items...)
	sort.SliceStable(out, func(i, j int) bool { return tiers[mechanism(out[i])] > tiers[mechanism(out[j])] })
	return out
}

// mechanismTiers pools the findings and actions of each finding type.
func mechanismTiers(tracks []model.OutcomeTrack) map[string]int {
	sums, counts := map[string]float64{}, map[string]int{}
	for _, track := range tracks {
		sums[track.FindingType] += track.MeanScore * float64(track.Scored)
		counts[track.FindingType] += track.Scored
	}
	tiers := map[string]int{}
	for name, count := range counts {
		if count == 0 {
			continue
		}
		if tier := learning.TrackTier(sums[name]/float64(count), count); tier != 0 {
			tiers[name] = tier
		}
	}
	return tiers
}

func trackMaps(tracks []model.OutcomeTrack) []map[string]any {
	out := make([]map[string]any, 0, len(tracks))
	for _, track := range tracks {
		out = append(out, map[string]any{
			"mechanism": track.FindingType, "kind": track.Kind, "verified_outcomes": track.Scored,
			"held": track.Held, "mean_score": math.Round(track.MeanScore*100) / 100,
		})
	}
	return out
}
