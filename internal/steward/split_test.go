package steward

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
)

// sale is one store on one day of 2026.
func sale(store, day int) Case {
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, day)
	return Case{ID: fmt.Sprintf("s%d-d%d", store, day), Expected: []string{"low", "high"}[(store+day)%2],
		Input: map[string]any{"store_id": fmt.Sprintf("S%d", store), "date": at.Format("2006-01-02")}}
}

func panel(stores, from, to int) []Case {
	var out []Case
	for day := from; day < to; day++ {
		for store := range stores {
			out = append(out, sale(store, day))
		}
	}
	return out
}

func timesOf(t *testing.T, cases []Case) (oldest, newest time.Time) {
	t.Helper()
	for i, item := range cases {
		at, ok := SplitRule{}.timeOf(item)
		if !ok {
			t.Fatalf("no time in %+v", item)
		}
		if i == 0 || at.Before(oldest) {
			oldest = at
		}
		if at.After(newest) {
			newest = at
		}
	}
	return oldest, newest
}

func inOrder(t *testing.T, past, future []Case) {
	t.Helper()
	_, lastPast := timesOf(t, past)
	firstFuture, _ := timesOf(t, future)
	if !firstFuture.After(lastPast) {
		t.Fatalf("the future starts %s and the past ends %s", firstFuture, lastPast)
	}
}

func TestHeldBackCasesComeAfterPractice(t *testing.T) {
	practice, heldOut := splitPastCases(panel(3, 0, 20))
	if len(heldOut) != 21 && len(heldOut) != 18 {
		t.Fatalf("held back %d of 60", len(heldOut))
	}
	inOrder(t, practice, heldOut)
	shown := practice
	for day := 20; day < 40; day++ {
		practice, heldOut = ExtendSplit(practice, heldOut, panel(3, day, day+1))
		inOrder(t, practice, heldOut)
		for i, item := range shown {
			if practice[i].ID != item.ID {
				t.Fatal("a practice case moved")
			}
		}
		shown = practice
	}
	if total := len(practice) + len(heldOut); total != 120 || len(heldOut) < 36 || len(heldOut) > 44 {
		t.Fatalf("held back %d of %d", len(heldOut), total)
	}
	// A late report of an old day belongs to the past.
	if p, _ := ExtendSplit(practice, heldOut, []Case{sale(9, 2)}); p[len(p)-1].ID != "s9-d2" {
		t.Fatal("an old case was held back")
	}
}

func TestATimeCanComeFromMetadataOrANamedField(t *testing.T) {
	var cases []Case
	for i := range 12 {
		cases = append(cases, Case{ID: fmt.Sprint(i), Expected: "x", Input: map[string]any{"n": i}, Metadata: map[string]any{"sold_on": fmt.Sprintf("2026-01-%02dT08:00:00Z", 12-i)}})
	}
	out := split{}.add(cases, SplitRule{TimeField: "sold_on"})
	for _, item := range out.heldOut {
		if !slices.Contains([]string{"0", "1", "2", "3"}, item.ID) {
			t.Fatalf("held back %s", item.ID)
		}
	}
	if len(out.heldOut) != 4 {
		t.Fatalf("held back %d", len(out.heldOut))
	}
	if err := (SplitRule{TimeField: "sold"}).check(cases); err == nil {
		t.Fatal("a field no case has was accepted")
	}
	if err := (SplitRule{EntityField: "store"}).check(cases); err == nil {
		t.Fatal("an entity no case has was accepted")
	}
}

func TestAnEntityStaysOnOneSide(t *testing.T) {
	stores := func(cases []Case) map[any]bool {
		out := map[any]bool{}
		for _, item := range cases {
			out[item.Input["store_id"]] = true
		}
		return out
	}
	rule := SplitRule{EntityField: "store_id"}
	apart := func(s split) {
		t.Helper()
		if len(s.practice) == 0 || len(s.heldOut) == 0 {
			t.Fatalf("one side is empty: %d and %d", len(s.practice), len(s.heldOut))
		}
		held := stores(s.heldOut)
		for store := range stores(s.practice) {
			if held[store] {
				t.Fatalf("%v is on both sides", store)
			}
		}
	}
	undated := panel(6, 0, 10)
	for i := range undated {
		undated[i].Input = map[string]any{"store_id": undated[i].Input["store_id"], "n": i}
	}
	s := split{}.add(undated, rule)
	apart(s)
	if len(s.aside) != 0 || len(stores(s.heldOut)) != 2 {
		t.Fatalf("%d aside, %d stores held back", len(s.aside), len(stores(s.heldOut)))
	}

	// With dates as well, nothing held back may be older than practice.
	s = split{}.add(panel(6, 0, 10), rule)
	for day := 10; day < 15; day++ {
		apart(s)
		inOrder(t, s.practice, s.heldOut)
		if len(s.practice)+len(s.heldOut)+len(s.aside) != day*6 {
			t.Fatal("a case was lost")
		}
		s = s.add(panel(6, day, day+1), rule)
	}

	hidden := hideCases(undated, nil, 0, rule)
	var shown, unseen []Case
	for i, item := range undated {
		if slices.Contains(hidden, i) {
			unseen = append(unseen, item)
		} else {
			shown = append(shown, item)
		}
	}
	apart(split{practice: shown, heldOut: unseen})
}

func TestUnseenCasesAreTheNewestPractice(t *testing.T) {
	sides := func(practice []Case, hidden []int) (shown, unseen []Case) {
		for i, item := range practice {
			if slices.Contains(hidden, i) {
				unseen = append(unseen, item)
			} else {
				shown = append(shown, item)
			}
		}
		return shown, unseen
	}
	practice := mixed(panel(3, 0, 10))
	hidden := HideCases(practice, nil, 0)
	if len(hidden) != 9 {
		t.Fatalf("hid %d of 30", len(hidden))
	}
	before, unseen := sides(practice, hidden)
	inOrder(t, before, unseen)
	more := append(slices.Clone(practice), panel(3, 10, 20)...)
	hidden = HideCases(more, hidden, len(practice))
	shown, unseen := sides(more, hidden)
	inOrder(t, shown, unseen)
	for _, item := range before {
		if slices.ContainsFunc(unseen, func(other Case) bool { return other.ID == item.ID }) {
			t.Fatalf("%s was shown and is now hidden", item.ID)
		}
	}
}

func TestAHeldBackCaseThatPracticeRepeatsIsSetAside(t *testing.T) {
	var cases []Case
	for i := range 12 {
		cases = append(cases, Case{ID: fmt.Sprint(i), Expected: "x", Input: map[string]any{"n": i % 11}, Metadata: map[string]any{"ts": fmt.Sprintf("2026-02-%02d", i+1)}})
	}
	out := split{}.add(cases, SplitRule{})
	if len(out.aside) != 1 || out.aside[0].ID != "11" {
		t.Fatalf("aside %+v", out.aside)
	}
}

func TestASplitWithoutTimesOrEntitiesCanBeRepeated(t *testing.T) {
	var cases []Case
	for size := range 30 {
		cases = append(cases, sized(size, []string{"small", "big"}[size%2]))
	}
	practice, heldOut := splitPastCases(cases)
	slices.Reverse(cases)
	again, heldAgain := splitPastCases(cases)
	if fmt.Sprint(practice, heldOut) != fmt.Sprint(again, heldAgain) {
		t.Fatal("the order of the cases changed the split")
	}
}

func TestAHoldoutDecidesOneImprovement(t *testing.T) {
	var held []Case
	for i := range 8 {
		held = append(held, sized(i, "small"))
	}
	design := Design{Practice: []Case{sized(50, "big")}, HeldOut: held, Checks: []model.AnswerCheck{
		{CaseID: "c0", HeldOut: true, Status: model.AnswerSuspected, Recorded: "small", Suggested: "big", Answer: "small"},
		{CaseID: "c1", HeldOut: true, Status: model.AnswerWaiting, Recorded: "small", Suggested: "big", Answer: "small"},
	}}
	design.retire(held[:6], "build-1", "now")
	if len(design.HeldOut) != 2 || len(design.Practice) != 7 || len(design.HoldoutUses) != 1 || !design.HoldoutUses[0].Consumed || design.HoldoutUses[0].Hypothesis != "build-1" {
		t.Fatalf("%+v", design)
	}
	// Practice may be corrected, and a person still decides what waits for them.
	if design.Practice[1].Expected != "big" || design.Checks[0].Status != model.AnswerCorrected || !design.Checks[1].LeftOut() || design.Checks[1].Answer != nil {
		t.Fatalf("%+v %+v", design.Practice[1], design.Checks)
	}
	entity := Design{Input: BuildSwarmInput{SplitBy: "size"}, Practice: []Case{sized(50, "big")}, HeldOut: held}
	entity.retire(held, "build-2", "now")
	if len(entity.HeldOut) != 0 || len(entity.Practice) != 1 || len(entity.Retired) != 8 {
		t.Fatalf("%+v", entity)
	}
}

func TestOldCorrectionsOfHeldBackAnswersArePutBack(t *testing.T) {
	r := &run{in: BuildSwarmInput{Governance: model.GovernanceAutonomous}, heldOut: []Case{sized(1, "big"), sized(2, "big")}, checks: []model.AnswerCheck{
		{CaseID: "c1", Status: model.AnswerCorrected, Recorded: "small", Suggested: "big", Answer: "big", DecidedBy: answerChecker},
		{CaseID: "c2", Status: model.AnswerSettled, Recorded: "small", Suggested: "big", Answer: "big", DecidedBy: "ana"},
	}}
	r.adviseOnHeldOut()
	if r.heldOut[0].Expected != "small" || r.checks[0].Status != model.AnswerSuspected || r.heldOut[1].Expected != "big" || r.checks[1].Status != model.AnswerSettled {
		t.Fatalf("%+v %+v", r.heldOut, r.checks)
	}
}
