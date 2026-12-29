package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"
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

type asOfCtxKey struct{}

type asOfState struct {
	mu          sync.Mutex
	cutoff      string
	unknown     string
	blocked     []map[string]any
	unverified  bool
	sourceCache map[string]source.Lookup
}

type asOfSnapshot struct {
	Cutoff     string
	Unknown    string
	Blocked    []map[string]any
	Unverified bool
}

func liveContext() context.Context {
	return context.Background()
}

// WithAsOf returns a child context that carries a point-in-time cutoff.
// Concurrent live calls that do not inherit this context are unaffected.
func WithAsOf(ctx context.Context, cutoff, unknownPolicy string) context.Context {
	if ctx == nil {
		ctx = liveContext()
	}
	if unknownPolicy == "" {
		unknownPolicy = unknownAvailabilityExclude
	}
	return context.WithValue(ctx, asOfCtxKey{}, &asOfState{
		cutoff:      cutoff,
		unknown:     unknownPolicy,
		sourceCache: map[string]source.Lookup{},
	})
}

func asOfFromContext(ctx context.Context) *asOfState {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(asOfCtxKey{}).(*asOfState)
	return state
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

func currentAsOf(ctx context.Context) asOfSnapshot {
	state := asOfFromContext(ctx)
	if state == nil {
		return asOfSnapshot{}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return asOfSnapshot{Cutoff: state.cutoff, Unknown: state.unknown, Blocked: append([]map[string]any{}, state.blocked...), Unverified: state.unverified}
}

func asOfActive(ctx context.Context) bool {
	state := asOfFromContext(ctx)
	return state != nil && state.cutoff != ""
}

func (f *Factory) recordLeakage(ctx context.Context, kind, detail string, extra map[string]any) {
	item := map[string]any{"kind": kind, "detail": detail, "as_of": currentAsOf(ctx).Cutoff}
	for k, v := range extra {
		item[k] = v
	}
	if state := asOfFromContext(ctx); state != nil {
		state.mu.Lock()
		state.blocked = append(state.blocked, item)
		state.mu.Unlock()
	}
	f.event("backtest_leakage_blocked", item)
}

func markUnverified(ctx context.Context) {
	if state := asOfFromContext(ctx); state != nil {
		state.mu.Lock()
		state.unverified = true
		state.mu.Unlock()
	}
}

func (f *Factory) filterEvidenceAsOf(ctx context.Context, facts []model.Evidence) []model.Evidence {
	state := currentAsOf(ctx)
	if state.Cutoff == "" {
		return facts
	}
	out := make([]model.Evidence, 0, len(facts))
	for _, ev := range facts {
		avail, known := evidenceAvailability(ev)
		if !known {
			markUnverified(ctx)
			f.recordLeakage(ctx, "unknown_availability", "record has no availability timestamp", map[string]any{"evidence_id": ev.ID, "name": ev.Name})
			if state.Unknown == unknownAvailabilityFail {
				continue
			}
			continue
		}
		if stampAfter(avail, state.Cutoff) {
			f.recordLeakage(ctx, "future_evidence", "evidence became available after the as-of cutoff", map[string]any{"evidence_id": ev.ID, "available_at": avail})
			continue
		}
		if ev.EventAt != "" && stampAfter(ev.EventAt, state.Cutoff) {
			f.recordLeakage(ctx, "future_event", "event time is after the as-of cutoff", map[string]any{"evidence_id": ev.ID, "event_at": ev.EventAt})
			continue
		}
		out = append(out, ev)
	}
	return out
}

func (f *Factory) filterLessonsAsOf(ctx context.Context, lessons []model.Lesson) []model.Lesson {
	state := currentAsOf(ctx)
	if state.Cutoff == "" {
		return lessons
	}
	out := make([]model.Lesson, 0, len(lessons))
	for _, lesson := range lessons {
		if lesson.CreatedAt != "" && stampAfter(lesson.CreatedAt, state.Cutoff) {
			f.recordLeakage(ctx, "future_lesson", "lesson was derived after the as-of cutoff", map[string]any{"lesson_id": lesson.ID})
			continue
		}
		out = append(out, lesson)
	}
	return out
}

func (f *Factory) memoryVisibleAsOf(ctx context.Context, createdAt, decidedAt string) bool {
	state := currentAsOf(ctx)
	if state.Cutoff == "" {
		return true
	}
	if createdAt != "" && stampAfter(createdAt, state.Cutoff) {
		f.recordLeakage(ctx, "future_memory", "memory was stored after the as-of cutoff", map[string]any{"created_at": createdAt})
		return false
	}
	if decidedAt != "" && stampAfter(decidedAt, state.Cutoff) {
		f.recordLeakage(ctx, "future_decision", "decision memory is after the as-of cutoff", map[string]any{"decided_at": decidedAt})
		return false
	}
	return true
}

func (f *Factory) guardSourceLookup(ctx context.Context, lookup source.Lookup, req source.Request) source.Lookup {
	asOf := asOfFromContext(ctx)
	if asOf == nil || asOf.cutoff == "" {
		return lookup
	}
	key := "live:" + req.CaseID + ":" + req.Fact
	asOfKey := "asof:" + asOf.cutoff + ":" + req.CaseID + ":" + req.Fact
	asOf.mu.Lock()
	if asOf.sourceCache == nil {
		asOf.sourceCache = map[string]source.Lookup{}
	}
	if cached, ok := asOf.sourceCache[asOfKey]; ok {
		asOf.mu.Unlock()
		return cached
	}
	asOf.sourceCache[key] = lookup
	asOf.mu.Unlock()

	// Live connectors return current data. Without a historical availability
	// stamp the backtest cannot prove the value existed at T, so fail closed.
	markUnverified(ctx)
	f.recordLeakage(ctx, "source_unverified", "source cannot provide point-in-time history", map[string]any{"fact": req.Fact, "source": lookup.Source})
	blocked := source.Lookup{Name: req.Fact, Status: model.EvidenceUnknown, Source: lookup.Source, Provenance: "as-of cutoff", Sensitivity: lookup.Sensitivity}
	asOf.mu.Lock()
	asOf.sourceCache[asOfKey] = blocked
	asOf.mu.Unlock()
	return blocked
}

func (f *Factory) blockToolAsOf(ctx context.Context, tool string) (bool, string) {
	if !asOfActive(ctx) {
		return false, ""
	}
	reason := "tool " + tool + " cannot read live data during a point-in-time backtest"
	f.recordLeakage(ctx, "future_tool", reason, map[string]any{"tool": tool})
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
