package steward

import (
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	// minCasesToHide is how many practice cases it takes before some are kept
	// from the steward. With fewer, it needs every example.
	minCasesToHide = 12
	hideEvery      = 3
	// minUnseenToLead is how many unseen cases it takes to decide on their own.
	minUnseenToLead = 4
	// wideGap is the drop from practice to held-back cases worth a warning.
	wideGap = 0.2
)

// HideCases hides practice cases under the default split rule.
func HideCases(practice []Case, hidden []int, from int) []int {
	return hideCases(practice, hidden, from, SplitRule{})
}

// hideCases picks about a third of the practice cases from position from on, and
// adds them to the positions already hidden. Every design is tried on them, but
// the steward is never shown one, so a design that only repeats the examples does
// not look good. Cases before from keep their side: the steward may have learned
// from one it was shown. Whole entities are hidden when cases are split by
// entity. Otherwise, when cases have times, the newest ones are hidden, and a
// hidden case that is no longer among them may be shown.
func hideCases(practice []Case, hidden []int, from int, rule SplitRule) []int {
	out := append([]int{}, hidden...)
	if len(practice) < minCasesToHide {
		return out
	}
	if rule.EntityField != "" {
		return hideEntities(practice, out, from, rule)
	}
	if timeOf := rule.times(practice); timeOf != nil {
		return hideNewest(practice, out, from, timeOf)
	}
	return hideEveryThird(practice, out, from, func(int) bool { return true })
}

func hideEntities(practice []Case, hidden []int, from int, rule SplitRule) []int {
	groups, shown, held := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i, item := range practice {
		key := rule.groupOf(item)
		groups[key] = true
		if slices.Contains(hidden, i) {
			held[key] = true
		} else if i < from {
			shown[key] = true
		}
	}
	want := 0
	if len(groups) > 1 {
		want = max(1, len(groups)/hideEvery)
	}
	holdGroups(groups, shown, held, want)
	for i := from; i < len(practice); i++ {
		if key := rule.groupOf(practice[i]); held[key] && !shown[key] && !slices.Contains(hidden, i) {
			hidden = append(hidden, i)
		}
	}
	return hidden
}

func hideNewest(practice []Case, hidden []int, from int, timeOf func(Case) (time.Time, bool)) []int {
	var shown, open []time.Time
	for i, item := range practice {
		at, ok := timeOf(item)
		switch {
		case !ok:
		case i < from && !slices.Contains(hidden, i):
			shown = append(shown, at)
		default:
			open = append(open, at)
		}
	}
	cut := cutAt(shown, open, (len(shown)+len(open))/hideEvery)
	untimed := func(i int) bool { _, ok := timeOf(practice[i]); return !ok }
	hidden = slices.DeleteFunc(hidden, func(i int) bool { return !untimed(i) })
	for i, item := range practice {
		if at, ok := timeOf(item); ok && at.After(cut) {
			hidden = append(hidden, i)
		}
	}
	return hideEveryThird(practice, hidden, from, untimed)
}

// hideEveryThird is for cases without times or entities. An answer keeps at least
// one example on the steward's side, unless most answers are unique. A twin joins
// the case it repeats. may limits which positions it looks at.
func hideEveryThird(practice []Case, out []int, from int, may func(int) bool) []int {
	hiddenInputs, twins, answers, examples := map[string]bool{}, map[string]int{}, map[string]bool{}, map[string]int{}
	for i, item := range practice {
		answer := fmt.Sprint(item.Expected)
		answers[answer] = true
		if slices.Contains(out, i) {
			hiddenInputs[inputKey(item)] = true
			continue
		}
		twins[inputKey(item)]++
		examples[answer]++
	}
	open := len(answers)*2 > len(practice)
	for i := from; i < len(practice); i++ {
		if !may(i) {
			continue
		}
		key, answer := inputKey(practice[i]), fmt.Sprint(practice[i].Expected)
		if !hiddenInputs[key] && (i%hideEvery != hideEvery-1 || twins[key] > 1 || !open && examples[answer] < 2) {
			continue
		}
		examples[answer]--
		out = append(out, i)
	}
	return out
}

// sides splits a run of practice cases that starts at position from. It leaves
// out the cases whose right answer nobody knows yet.
func (r *run) sides(cases []Case, from int) (shown, unseen []Case) {
	for i, item := range cases {
		if check := r.checkOf(item.ID); check != nil && check.LeftOut() || r.skipped[item.ID] {
			continue
		}
		if slices.Contains(r.unseen, from+i) {
			unseen = append(unseen, item)
		} else {
			shown = append(shown, item)
		}
	}
	return shown, unseen
}

// PracticeScore is how a design did on the cases the steward learned from, and
// on practice cases it was not shown.
type PracticeScore struct {
	shown, unseen model.SwarmScore
}

func (s PracticeScore) all() model.SwarmScore { return AddScores(s.shown, s.unseen) }

func (s PracticeScore) plus(more PracticeScore) PracticeScore {
	return PracticeScore{shown: AddScores(s.shown, more.shown), unseen: AddScores(s.unseen, more.unseen)}
}

// better compares designs on the unseen cases first. The cases the steward
// learned from only decide between equals. A few unseen cases say too little on
// their own, so then all cases count alike.
func (s PracticeScore) better(other PracticeScore) bool {
	if s.unseen.Total < minUnseenToLead {
		return s.all().Better(other.all())
	}
	if s.unseen.Better(other.unseen) {
		return true
	}
	if other.unseen.Better(s.unseen) {
		return false
	}
	if s.unseen.Errors+other.unseen.Errors > 0 {
		// Missing answers are not a tie. Only what was answered right counts.
		known := other.unseen
		known.Errors = 0
		return s.unseen.Better(known)
	}
	return s.shown.Better(other.shown)
}

// scorePractice answers practice cases that start at position from.
func (r *run) scorePractice(score func([]Case) model.SwarmScore, cases []Case, from int) PracticeScore {
	shown, unseen := r.sides(cases, from)
	var out PracticeScore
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
func PracticeGap(practice, heldOut model.SwarmScore) string {
	if practice.Total == 0 || heldOut.Total == 0 || practice.Rate()-heldOut.Rate() < wideGap {
		return ""
	}
	return "; it got " + practice.Tally() + " practice cases right, so new cases go worse than practice suggests, and more past cases would help"
}
