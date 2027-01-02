package steward

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

// SplitRule says what keeps practice and held-back cases apart. The zero value
// looks for a time under the usual names and groups only repeated inputs.
type SplitRule struct {
	// TimeField names the field that says when a case happened.
	TimeField string
	// EntityField names the field that says who or what a case is about, such as
	// a store. All cases of one entity then stay on one side.
	EntityField string
}

// timeNames are the fields that usually say when a case happened.
var timeNames = []string{"as_of", "timestamp", "ts", "datetime", "event_time", "event_date", "occurred_at", "observed_at", "date", "week_start", "week", "month", "created_at"}

var timeLayouts = []string{time.RFC3339Nano, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02 15:04", "2006-01-02", "2006-01"}

func (in BuildSwarmInput) splitRule() SplitRule {
	return SplitRule{TimeField: strings.TrimSpace(in.TimeField), EntityField: strings.TrimSpace(in.SplitBy)}
}

// field reads a named value of a case from its metadata, input or known evidence.
func (c Case) field(name string) any {
	if value, ok := c.Metadata[name]; ok && !noAnswer(value) {
		return value
	}
	if value, ok := c.Input[name]; ok && !noAnswer(value) {
		return value
	}
	for _, ev := range c.Evidence {
		if ev.Name == name && (ev.Status == "" || ev.Status == model.EvidencePresent) && !noAnswer(ev.Value) {
			return ev.Value
		}
	}
	return nil
}

func (rule SplitRule) timeOf(item Case) (time.Time, bool) {
	names := timeNames
	if rule.TimeField != "" {
		names = []string{rule.TimeField}
	}
	for _, name := range names {
		switch value := item.field(name).(type) {
		case time.Time:
			return value.UTC(), true
		case string:
			for _, layout := range timeLayouts {
				if at, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
					return at.UTC(), true
				}
			}
		}
	}
	return time.Time{}, false
}

// groupOf is what has to stay on one side: the entity, or else the input.
func (rule SplitRule) groupOf(item Case) string {
	if rule.EntityField != "" {
		if value := item.field(rule.EntityField); value != nil {
			key, _ := canonical.Hash(map[string]any{"entity": fmt.Sprint(value)})
			return key
		}
	}
	return inputKey(item)
}

// times returns when the cases happened. Nothing is returned unless at least two
// moments differ, because one moment puts no case before another.
func (rule SplitRule) times(sets ...[]Case) func(Case) (time.Time, bool) {
	seen := map[int64]bool{}
	for _, set := range sets {
		for _, item := range set {
			if at, ok := rule.timeOf(item); ok {
				seen[at.UnixNano()] = true
			}
		}
	}
	if len(seen) < 2 {
		return nil
	}
	return rule.timeOf
}

// check refuses a named field that no past case has, so a typing mistake does
// not silently turn the protection off.
func (rule SplitRule) check(cases []Case) error {
	if len(cases) == 0 {
		return nil
	}
	if rule.TimeField != "" && !slices.ContainsFunc(cases, func(item Case) bool { _, ok := rule.timeOf(item); return ok }) {
		return fmt.Errorf("no past case has a readable time in %s", rule.TimeField)
	}
	if rule.EntityField != "" && !slices.ContainsFunc(cases, func(item Case) bool { return item.field(rule.EntityField) != nil }) {
		return fmt.Errorf("no past case has a value for %s", rule.EntityField)
	}
	return nil
}

// keepSplitFields keeps only the metadata that decides a case's side. The rest
// of a settled case's metadata may say how it ended.
func (rule SplitRule) keepSplitFields(metadata map[string]any) map[string]any {
	names := append([]string{rule.EntityField}, timeNames...)
	if rule.TimeField != "" {
		names = []string{rule.EntityField, rule.TimeField}
	}
	var out map[string]any
	for _, name := range names {
		if value, ok := metadata[name]; ok && name != "" {
			if out == nil {
				out = map[string]any{}
			}
			out[name] = value
		}
	}
	return out
}

// split is where every past case of a domain stands.
type split struct {
	practice, heldOut []Case
	// aside are cases that would give something away on either side: later ones
	// of an entity in practice, earlier ones of a held-back entity, and held-back
	// cases that practice repeats. They are looked at again when cases are added.
	aside []Case
}

// add puts new cases on a side.
//
// With times, practice is the past and the held-back cases are the newest third
// of it. A case practice was shown never becomes held back, so when newer cases
// arrive the oldest held-back ones move to practice. With an entity field, whole
// entities go to one side; if there are times as well, only the past of the
// practice entities and the future of the held-back ones are used. Without
// either, the order of the hashed inputs decides, so a split can be repeated,
// and every case keeps its side.
func (s split) add(cases []Case, rule SplitRule) split {
	fresh := append(slices.Clone(s.aside), cases...)
	timeOf := rule.times(s.practice, s.heldOut, fresh)
	if timeOf == nil && rule.EntityField == "" {
		practice, heldOut := splitByInput(s.practice, s.heldOut, fresh, -1)
		return split{practice: practice, heldOut: heldOut}
	}
	if timeOf == nil {
		timeOf = func(Case) (time.Time, bool) { return time.Time{}, false }
	}
	var out split
	if rule.EntityField != "" {
		out = s.byEntity(fresh, rule, timeOf)
	} else {
		out = s.byTime(fresh, timeOf)
	}
	return out.withoutTwins()
}

func parts(cases []Case, timeOf func(Case) (time.Time, bool)) (untimed, timed []Case) {
	for _, item := range cases {
		if _, ok := timeOf(item); ok {
			timed = append(timed, item)
		} else {
			untimed = append(untimed, item)
		}
	}
	return untimed, timed
}

func (s split) byTime(fresh []Case, timeOf func(Case) (time.Time, bool)) split {
	_, timedPractice := parts(s.practice, timeOf)
	untimedHeld, timedHeld := parts(s.heldOut, timeOf)
	untimedFresh, timedFresh := parts(fresh, timeOf)
	untimedPractice, _ := parts(s.practice, timeOf)
	untimed := distinctInputs(untimedPractice, untimedHeld, untimedFresh)
	total := untimed + distinctInputs(timedPractice, timedHeld, timedFresh)
	want := wantHeldOut(total)

	_, heldOut := splitByInput(untimedPractice, untimedHeld, untimedFresh, want*untimed/total)
	held := map[string]bool{}
	for _, item := range heldOut {
		held[inputKey(item)] = true
	}
	out := split{practice: slices.Clone(s.practice), heldOut: heldOut}
	var added []Case
	for _, item := range untimedFresh {
		if !held[inputKey(item)] {
			added = append(added, item)
		}
	}
	open := append(slices.Clone(timedHeld), timedFresh...)
	cut := cutAt(momentsOf(timedPractice, timeOf), momentsOf(open, timeOf), want-distinctInputs(heldOut))
	for _, item := range open {
		if at, _ := timeOf(item); at.After(cut) {
			out.heldOut = append(out.heldOut, item)
		} else {
			added = append(added, item)
		}
	}
	out.heldOut = oldestFirst(out.heldOut, timeOf)
	out.practice = append(out.practice, mixed(added)...)
	return out
}

func (s split) byEntity(fresh []Case, rule SplitRule, timeOf func(Case) (time.Time, bool)) split {
	groups, practiced := map[string]bool{}, map[string]bool{}
	held := map[string]bool{}
	for _, item := range s.practice {
		key := rule.groupOf(item)
		groups[key], practiced[key] = true, true
	}
	for _, item := range s.heldOut {
		key := rule.groupOf(item)
		groups[key], held[key] = true, !practiced[key]
	}
	for _, item := range fresh {
		groups[rule.groupOf(item)] = true
	}
	all := len(s.practice) + len(s.heldOut) + len(fresh)
	want := 0
	if all >= minCasesToHoldBack && len(groups) > 1 {
		want = max(1, len(groups)/3)
	}
	holdGroups(groups, practiced, held, want)

	_, timedPractice := parts(s.practice, timeOf)
	open := append(slices.Clone(s.heldOut), fresh...)
	_, timedOpen := parts(open, timeOf)
	cut := cutAt(momentsOf(timedPractice, timeOf), momentsOf(timedOpen, timeOf), (len(timedPractice)+len(timedOpen))/3)
	out := split{practice: slices.Clone(s.practice)}
	var added []Case
	for _, item := range open {
		at, timed := timeOf(item)
		isHeld := held[rule.groupOf(item)]
		switch {
		case timed && at.After(cut) != isHeld:
			out.aside = append(out.aside, item)
		case isHeld:
			out.heldOut = append(out.heldOut, item)
		default:
			added = append(added, item)
		}
	}
	out.heldOut = oldestFirst(out.heldOut, timeOf)
	out.practice = append(out.practice, mixed(added)...)
	return out
}

// holdGroups adds groups that nobody has seen to held until there are want.
func holdGroups(groups, shown, held map[string]bool, want int) {
	keys := make([]string, 0, len(groups))
	count := 0
	for key := range groups {
		if held[key] {
			count++
		} else if !shown[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys[:min(len(keys), max(0, want-count))] {
		held[key] = true
	}
}

// withoutTwins sets a held-back case aside when practice repeats its input,
// because a design can answer it from memory.
func (s split) withoutTwins() split {
	shown := map[string]bool{}
	for _, item := range s.practice {
		shown[inputKey(item)] = true
	}
	kept := make([]Case, 0, len(s.heldOut))
	for _, item := range s.heldOut {
		if shown[inputKey(item)] {
			s.aside = append(s.aside, item)
		} else {
			kept = append(kept, item)
		}
	}
	s.heldOut = kept
	return s
}

func momentsOf(cases []Case, timeOf func(Case) (time.Time, bool)) []time.Time {
	var out []time.Time
	for _, item := range cases {
		if at, ok := timeOf(item); ok {
			out = append(out, at)
		}
	}
	return out
}

// cutAt is the last moment of the past. It is never before a moment that was
// shown, and it leaves as close to want of the open moments after it as whole
// moments allow.
func cutAt(shown, open []time.Time, want int) time.Time {
	var floor time.Time
	for _, at := range shown {
		if at.After(floor) {
			floor = at
		}
	}
	all := append(slices.Clone(shown), open...)
	slices.SortFunc(all, time.Time.Compare)
	if len(all) == 0 {
		return floor
	}
	best := all[len(all)-1]
	if want <= 0 {
		return best
	}
	off := -1
	for i := len(all) - 1; i >= 0 && !all[i].Before(floor); i-- {
		after := len(all) - 1 - i
		if after == 0 || all[i].Equal(all[i+1]) {
			continue
		}
		if miss := max(after-want, want-after); off < 0 || miss < off {
			best, off = all[i], miss
		}
	}
	return best
}

// mixed orders cases by their hashed input, so that the first cases of practice
// are not simply the oldest ones.
func mixed(cases []Case) []Case {
	out := slices.Clone(cases)
	sort.SliceStable(out, func(i, j int) bool { return inputKey(out[i]) < inputKey(out[j]) })
	return out
}

// oldestFirst puts the cases without a time first. A final test that can only
// afford some of the held-back cases then leaves the newest ones untouched.
func oldestFirst(cases []Case, timeOf func(Case) (time.Time, bool)) []Case {
	out := slices.Clone(cases)
	sort.SliceStable(out, func(i, j int) bool {
		a, _ := timeOf(out[i])
		b, _ := timeOf(out[j])
		return a.Before(b)
	})
	return out
}

func distinctInputs(sets ...[]Case) int {
	seen := map[string]bool{}
	for _, set := range sets {
		for _, item := range set {
			seen[inputKey(item)] = true
		}
	}
	return len(seen)
}

// DropCases takes cases out of the design, such as one whose outcome was
// withdrawn. It can come back once its answer is known again.
func (s *Design) DropCases(gone map[string]bool) {
	without := func(cases []Case) []Case {
		return slices.DeleteFunc(slices.Clone(cases), func(item Case) bool { return gone[item.ID] })
	}
	var unseen []int
	at := 0
	for i, item := range s.Practice {
		if gone[item.ID] {
			continue
		}
		if slices.Contains(s.Unseen, i) {
			unseen = append(unseen, at)
		}
		at++
	}
	s.Practice, s.HeldOut, s.Aside, s.Retired = without(s.Practice), without(s.HeldOut), without(s.Aside), without(s.Retired)
	s.Unseen = unseen
	s.SeenCases = slices.DeleteFunc(slices.Clone(s.SeenCases), func(id string) bool { return gone[id] })
}

// SameShape writes a case's answer the way the known cases do. A domain with
// one field named answer stores it by name, and past cases often give the value.
func (s *Design) SameShape(item *Case) {
	known := append(slices.Clone(s.Practice), s.HeldOut...)
	if len(known) == 0 {
		return
	}
	_, named := asStructuredMap(known[0].Expected)
	if fields, ok := asStructuredMap(item.Expected); ok && !named && len(fields) == 1 {
		if value, ok := fields["answer"]; ok {
			item.Expected = value
		}
	}
}

// AddCases puts newly settled cases on a side, and hides some of the new
// practice cases from the steward.
func (s *Design) AddCases(cases []Case) {
	rule, known := s.Input.splitRule(), len(s.Practice)
	for i := range cases {
		s.SameShape(&cases[i])
		cases[i].Metadata = rule.keepSplitFields(cases[i].Metadata)
	}
	now := split{practice: s.Practice, heldOut: s.HeldOut, aside: s.Aside}.add(cases, rule)
	s.Practice, s.HeldOut, s.Aside = now.practice, now.heldOut, now.aside
	s.Unseen = hideCases(s.Practice, s.Unseen, known, rule)
}

// retire takes held-back cases out of use after an improvement was decided on
// them: a design chosen on a case cannot be tested on it again. They become
// practice cases. With an entity field they are only put away, so the entity
// stays unknown to practice and its next cases can still be held back.
func (s *Design) retire(used []Case, buildID, now string) {
	gone := map[string]bool{}
	ids := make([]string, 0, len(used))
	for _, item := range used {
		gone[item.ID] = true
		ids = append(ids, item.ID)
	}
	var left, retired []Case
	for _, item := range s.HeldOut {
		if gone[item.ID] {
			retired = append(retired, item)
		} else {
			left = append(left, item)
		}
	}
	if len(retired) == 0 {
		return
	}
	s.HeldOut = left
	sort.Strings(ids)
	hash, _ := canonical.Hash(ids)
	s.HoldoutUses = append(slices.Clone(s.HoldoutUses), learning.HoldoutUse{SplitID: "hold_" + hash[:min(12, len(hash))], Hypothesis: buildID, Partition: learning.PartitionTest, Consumed: true, Reason: fmt.Sprintf("%d held-back cases decided this improvement", len(retired))})
	if s.Input.splitRule().EntityField != "" {
		s.Retired = append(slices.Clone(s.Retired), retired...)
		return
	}
	s.Practice = append(slices.Clone(s.Practice), retired...)
	s.Checks = slices.Clone(s.Checks)
	for i := range s.Checks {
		if gone[s.Checks[i].CaseID] && s.Checks[i].HeldOut {
			// It no longer grades anything, so it is now like any practice case.
			s.Checks[i].HeldOut = false
			s.Checks[i].Answer = nil
			if s.Checks[i].Status == model.AnswerSuspected {
				useSuggested(&s.Checks[i], now)
				setAnswer(s.Practice, s.Checks[i].CaseID, s.Checks[i].Answer)
			}
		}
	}
}
