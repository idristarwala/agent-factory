package steward

import (
	"math"
	"sort"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// maxOutcomeSources is how many outcome-based cases a build report names.
const maxOutcomeSources = 50

// noteOutcomes puts on the report which answers are verified outcomes.
func (r *run) noteOutcomes() {
	var from []model.OutcomeProvenance
	for _, side := range [][]Case{r.practice, r.heldOut} {
		for _, item := range side {
			if len(item.Outcomes) > 0 {
				r.build.OutcomeCases++
				from = append(from, item.Outcomes...)
			}
		}
	}
	sort.SliceStable(from, func(i, j int) bool { return from[i].ObservedAt > from[j].ObservedAt })
	r.build.OutcomeSources = from[:min(len(from), maxOutcomeSources)]
}

// disappointing says that something the swarm discovered or did mostly failed in
// verified outcomes. Right answers on practice cases do not show that, so a new
// design is worth a try. It still has to win on the held-back cases.
func disappointing(tracks []model.OutcomeTrack) bool {
	for _, track := range tracks {
		if learning.TrackTier(track.MeanScore, track.Scored) < 0 {
			return true
		}
	}
	return false
}

// trackBrief is the track record as the steward reads it.
func trackBrief(tracks []model.OutcomeTrack) []map[string]any {
	out := make([]map[string]any, 0, len(tracks))
	for _, track := range tracks {
		out = append(out, map[string]any{
			"finding_type": track.FindingType, "kind": track.Kind, "verified_outcomes": track.Scored,
			"went_as_claimed": track.Held, "mean_score": math.Round(track.MeanScore*100) / 100,
		})
	}
	return out
}
