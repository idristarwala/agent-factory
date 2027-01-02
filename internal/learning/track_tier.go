package learning

// A track record of fewer verified outcomes than this says nothing yet.
const minTrackOutcomes = 3

// TrackTier sorts a track record: 1 for results that mostly held up, -1 for
// results that mostly did not, and 0 when it is mixed or too short to tell.
func TrackTier(mean float64, outcomes int) int {
	switch {
	case outcomes < minTrackOutcomes:
		return 0
	case mean >= 0.7:
		return 1
	case mean <= 0.3:
		return -1
	}
	return 0
}
