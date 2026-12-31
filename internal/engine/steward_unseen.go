package engine

import (
	"fmt"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// minCasesToHide is how many practice cases it takes before some are kept
	// from the steward. With fewer, it needs every example.
	minCasesToHide = 12
	hideEvery      = 3
	// wideGap is the drop from practice to held-back cases worth a warning.
	wideGap = 0.2
)

// unseenCases picks about a third of the practice cases, by position. Every
// design is tried on them, but the steward is never shown one, so a design that
// only repeats the examples does not look good. An answer keeps at least one
// example on the steward's side, unless most answers are unique. A case with a
// twin stays on the steward's side.
func unseenCases(practice []LabeledCase) map[int]bool {
	if len(practice) < minCasesToHide {
		return nil
	}
	twins, examples := map[string]int{}, map[string]int{}
	for _, item := range practice {
		twins[inputKey(item)]++
		examples[fmt.Sprint(item.Expected)]++
	}
	open, hidden := len(examples)*2 > len(practice), map[int]bool{}
	for i := hideEvery - 1; i < len(practice); i += hideEvery {
		answer := fmt.Sprint(practice[i].Expected)
		if twins[inputKey(practice[i])] > 1 || !open && examples[answer] < 2 {
			continue
		}
		examples[answer]--
		hidden[i] = true
	}
	return hidden
}

// sides splits a run of practice cases that starts at position from.
func (r *stewardRun) sides(cases []LabeledCase, from int) (shown, unseen []LabeledCase) {
	if r.unseen == nil {
		r.unseen = unseenCases(r.practice)
		if r.unseen == nil {
			r.unseen = map[int]bool{}
		}
	}
	for i, item := range cases {
		if r.unseen[from+i] {
			unseen = append(unseen, item)
		} else {
			shown = append(shown, item)
		}
	}
	return shown, unseen
}

// practiceScore is how a design did on the cases the steward learned from, and
// on practice cases it was not shown.
type practiceScore struct {
	shown, unseen model.SwarmScore
}

func (s practiceScore) all() model.SwarmScore { return addScores(s.shown, s.unseen) }

func (s practiceScore) plus(more practiceScore) practiceScore {
	return practiceScore{shown: addScores(s.shown, more.shown), unseen: addScores(s.unseen, more.unseen)}
}

// better compares designs on the unseen cases first. The cases the steward
// learned from only decide between equals.
func (s practiceScore) better(other practiceScore) bool {
	if s.unseen.Better(other.unseen) {
		return true
	}
	if other.unseen.Better(s.unseen) {
		return false
	}
	return s.shown.Better(other.shown)
}

// scorePractice answers practice cases that start at position from.
func (r *stewardRun) scorePractice(score func([]LabeledCase) model.SwarmScore, cases []LabeledCase, from int) practiceScore {
	shown, unseen := r.sides(cases, from)
	var out practiceScore
	var wg sync.WaitGroup
	if len(unseen) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out.unseen = score(unseen)
		}()
	}
	if len(shown) > 0 {
		out.shown = score(shown)
	}
	wg.Wait()
	r.build.TotalTokens += out.shown.Tokens + out.unseen.Tokens
	return out
}

// practiceGap warns when new cases go much worse than practice did.
func practiceGap(practice, heldOut model.SwarmScore) string {
	if practice.Total == 0 || heldOut.Total == 0 || practice.Rate()-heldOut.Rate() < wideGap {
		return ""
	}
	return "; it got " + practice.Tally() + " practice cases right, so new cases go worse than practice suggests, and more past cases would help"
}
