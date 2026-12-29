package engine

import (
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

const (
	unknownAvailabilityExclude = "exclude"
	unknownAvailabilityFail    = "fail_closed"
)

type asOfSnapshot struct {
	Cutoff     string
	Unknown    string
	Blocked    []map[string]any
	Unverified bool
}

func parseStamp(value string) (time.Time, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Time{}, false
	}
	if t, err := time.Parse(clock.RFC3339FixedNano, value); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339Nano, value); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t, true
	}
	return time.Time{}, false
}

func stampAfter(stamp, cutoff string) bool {
	left, lok := parseStamp(stamp)
	right, rok := parseStamp(cutoff)
	if !lok || !rok {
		return false
	}
	return left.After(right)
}

func evidenceAvailability(ev model.Evidence) (string, bool) {
	if ev.AvailableAt != "" {
		return ev.AvailableAt, true
	}
	if ev.ObservedAt != "" {
		return ev.ObservedAt, true
	}
	return "", false
}

func (f *Factory) currentAsOf() asOfSnapshot {
	f.asOfMu.Lock()
	defer f.asOfMu.Unlock()
	return asOfSnapshot{Cutoff: f.asOfCutoff, Unknown: f.asOfUnknown, Blocked: append([]map[string]any{}, f.asOfBlocked...), Unverified: f.asOfUnverified}
}

func (f *Factory) asOfActive() bool {
	f.asOfMu.Lock()
	defer f.asOfMu.Unlock()
	return f.asOfCutoff != ""
}

func (f *Factory) beginAsOf(cutoff, unknownPolicy string) {
	if unknownPolicy == "" {
		unknownPolicy = unknownAvailabilityExclude
	}
	f.asOfMu.Lock()
	f.asOfCutoff = cutoff
	f.asOfUnknown = unknownPolicy
	f.asOfBlocked = nil
	f.asOfUnverified = false
	if f.sourceCache == nil {
		f.sourceCache = map[string]source.Lookup{}
	}
	f.asOfMu.Unlock()
}

func (f *Factory) endAsOf() asOfSnapshot {
	snap := f.currentAsOf()
	f.asOfMu.Lock()
	f.asOfCutoff = ""
	f.asOfUnknown = ""
	f.asOfBlocked = nil
	f.asOfUnverified = false
	f.asOfMu.Unlock()
	return snap
}

func (f *Factory) recordLeakage(kind, detail string, extra map[string]any) {
	item := map[string]any{"kind": kind, "detail": detail, "as_of": f.currentAsOf().Cutoff}
	for k, v := range extra {
		item[k] = v
	}
	f.asOfMu.Lock()
	f.asOfBlocked = append(f.asOfBlocked, item)
	f.asOfMu.Unlock()
	f.event("backtest_leakage_blocked", item)
}

func (f *Factory) markUnverified() {
	f.asOfMu.Lock()
	f.asOfUnverified = true
	f.asOfMu.Unlock()
}

func (f *Factory) filterEvidenceAsOf(facts []model.Evidence) []model.Evidence {
	state := f.currentAsOf()
	if state.Cutoff == "" {
		return facts
	}
	out := make([]model.Evidence, 0, len(facts))
	for _, ev := range facts {
		avail, known := evidenceAvailability(ev)
		if !known {
			f.markUnverified()
			f.recordLeakage("unknown_availability", "record has no availability timestamp", map[string]any{"evidence_id": ev.ID, "name": ev.Name})
			if state.Unknown == unknownAvailabilityFail {
				continue
			}
			continue
		}
		if stampAfter(avail, state.Cutoff) {
			f.recordLeakage("future_evidence", "evidence became available after the as-of cutoff", map[string]any{"evidence_id": ev.ID, "available_at": avail})
			continue
		}
		if ev.EventAt != "" && stampAfter(ev.EventAt, state.Cutoff) {
			f.recordLeakage("future_event", "event time is after the as-of cutoff", map[string]any{"evidence_id": ev.ID, "event_at": ev.EventAt})
			continue
		}
		out = append(out, ev)
	}
	return out
}

func (f *Factory) filterLessonsAsOf(lessons []model.Lesson) []model.Lesson {
	state := f.currentAsOf()
	if state.Cutoff == "" {
		return lessons
	}
	out := make([]model.Lesson, 0, len(lessons))
	for _, lesson := range lessons {
		if lesson.CreatedAt != "" && stampAfter(lesson.CreatedAt, state.Cutoff) {
			f.recordLeakage("future_lesson", "lesson was derived after the as-of cutoff", map[string]any{"lesson_id": lesson.ID})
			continue
		}
		out = append(out, lesson)
	}
	return out
}

func (f *Factory) memoryVisibleAsOf(createdAt, decidedAt string) bool {
	state := f.currentAsOf()
	if state.Cutoff == "" {
		return true
	}
	if createdAt != "" && stampAfter(createdAt, state.Cutoff) {
		f.recordLeakage("future_memory", "memory was stored after the as-of cutoff", map[string]any{"created_at": createdAt})
		return false
	}
	if decidedAt != "" && stampAfter(decidedAt, state.Cutoff) {
		f.recordLeakage("future_decision", "decision memory is after the as-of cutoff", map[string]any{"decided_at": decidedAt})
		return false
	}
	return true
}

func (f *Factory) guardSourceLookup(lookup source.Lookup, req source.Request) source.Lookup {
	state := f.currentAsOf()
	if state.Cutoff == "" {
		return lookup
	}
	key := "live:" + req.CaseID + ":" + req.Fact
	asOfKey := "asof:" + state.Cutoff + ":" + req.CaseID + ":" + req.Fact
	f.asOfMu.Lock()
	if f.sourceCache == nil {
		f.sourceCache = map[string]source.Lookup{}
	}
	if cached, ok := f.sourceCache[asOfKey]; ok {
		f.asOfMu.Unlock()
		return cached
	}
	f.sourceCache[key] = lookup
	f.asOfMu.Unlock()

	// Live connectors return current data. Without a historical availability
	// stamp the backtest cannot prove the value existed at T, so fail closed.
	f.markUnverified()
	f.recordLeakage("source_unverified", "source cannot provide point-in-time history", map[string]any{"fact": req.Fact, "source": lookup.Source})
	blocked := source.Lookup{Name: req.Fact, Status: model.EvidenceUnknown, Source: lookup.Source, Provenance: "as-of cutoff", Sensitivity: lookup.Sensitivity}
	f.asOfMu.Lock()
	f.sourceCache[asOfKey] = blocked
	f.asOfMu.Unlock()
	return blocked
}

func (f *Factory) blockToolAsOf(tool string) (bool, string) {
	if !f.asOfActive() {
		return false, ""
	}
	reason := "tool " + tool + " cannot read live data during a point-in-time backtest"
	f.recordLeakage("future_tool", reason, map[string]any{"tool": tool})
	return true, reason
}

func applyNumericLessonAdjustments(answer any, lessons []model.Lesson, applied []string) (any, []map[string]any) {
	appliedSet := map[string]bool{}
	for _, id := range applied {
		appliedSet[id] = true
	}
	current := answer
	var traces []map[string]any
	for _, lesson := range lessons {
		if len(appliedSet) > 0 && !appliedSet[lesson.ID] {
			continue
		}
		adjs := learning.ParseNumericAdjustments(lesson.Effect, lesson.Statement)
		if len(adjs) == 0 {
			continue
		}
		next, appliedTraces := learning.ApplyNumericAdjustments(current, adjs)
		for _, trace := range appliedTraces {
			traces = append(traces, map[string]any{
				"lesson_id": lesson.ID, "field": trace.Field, "before": trace.Before, "after": trace.After,
				"applied": trace.Applied, "reason": trace.Reason,
			})
		}
		current = next
	}
	return current, traces
}

func mergeFixedFieldEffect(current, effect any) any {
	fields, ok := effect.(map[string]any)
	if !ok {
		return mergeFieldEffect(current, effect)
	}
	fixed := map[string]any{}
	for k, v := range fields {
		if _, isAdj := learning.ParseAdjustmentWords(fmt.Sprint(v)); isAdj {
			continue
		}
		if m, isMap := v.(map[string]any); isMap {
			if _, ok := m["percent"]; ok {
				continue
			}
			if _, ok := m["multiply"]; ok {
				continue
			}
			if _, ok := m["offset"]; ok {
				continue
			}
		}
		fixed[k] = v
	}
	if len(fixed) == 0 {
		return current
	}
	return mergeFieldEffect(current, fixed)
}
