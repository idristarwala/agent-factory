package rollout

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/idristarwala/agent-factory/internal/causal"
)

// Decisions after a reading.
const (
	Wait     = "wait"
	Advance  = "advance"
	RollBack = "roll_back"
)

// Reading is what a stage shows so far. Rows and Spec are what a readout needs to
// measure the same thing again.
type Reading struct {
	Stage    string                    `json:"stage"`
	Decision string                    `json:"decision"`
	Reason   string                    `json:"reason"`
	Periods  int                       `json:"periods"`
	Result   *causal.Readout           `json:"result,omitempty"`
	Guards   map[string]causal.Readout `json:"guards,omitempty"`
	At       string                    `json:"at,omitempty"`

	Rows  []map[string]any   `json:"-"`
	Spec  causal.ReadoutSpec `json:"-"`
	Ended time.Time          `json:"-"`
}

// Read compares the treated units with the controls for a stage. A stage ends
// early only when things clearly got worse. A result that stays unclear does not
// count as a success.
func Read(ctx context.Context, rows []map[string]any, m Measure, g Groups, canaryAt, fullAt, now time.Time) (Reading, error) {
	out := Reading{Stage: StageCanary, Decision: Wait}
	began, treated := canaryAt, g.Canary
	if !fullAt.IsZero() {
		out.Stage, began, treated = StageFull, fullAt, append(append([]string{}, g.Canary...), g.Rest...)
	}
	length := time.Duration(g.Period) * 24 * time.Hour
	during := map[string]time.Time{}
	var all []time.Time
	for _, row := range g.label(rows, m, treated) {
		when := text(row[m.Time])
		if when == "" {
			continue
		}
		at, err := day(when)
		if err != nil {
			return out, err
		}
		end := at.Add(length)
		// A period in which the change was made shows both ways of working, and one
		// that is still running is not complete.
		before := !end.After(canaryAt)
		after := at.After(began) && !end.After(now)
		if !before && !after {
			continue
		}
		label := at.Format("2006-01-02")
		if after {
			if _, seen := during[label]; !seen {
				all = append(all, at)
			}
			during[label] = at
		}
		row[m.Time] = label
		out.Rows = append(out.Rows, row)
	}
	// Later periods do not get another say once the planned ones are in.
	last := nth(all, m.Periods)
	out.Periods = min(len(all), m.Periods)
	if out.Periods < min(2, m.Periods) {
		out.Reason = fmt.Sprintf("%d of %d periods are in", out.Periods, m.Periods)
		return out, nil
	}
	first := nth(all, 1)
	out.Ended = last.Add(length)
	out.Spec = m.spec(out.Stage)
	out.Spec.Start, out.Spec.End = first.Format("2006-01-02"), last.Format("2006-01-02")
	result, err := causal.ReadExperiment(ctx, out.Rows, out.Spec)
	if err != nil {
		return out, err
	}
	out.Result = &result
	done, looks := out.Periods >= m.Periods, m.Periods
	if done {
		looks = 1
	}
	if worse(result, m.Metric, looks) {
		out.Decision, out.Reason = RollBack, m.Column+" got worse"
		return out, nil
	}
	for _, guard := range m.Guards {
		spec := out.Spec
		spec.Outcome = guard.Column
		got, err := causal.ReadExperiment(ctx, out.Rows, spec)
		if err != nil {
			return out, fmt.Errorf("%s: %w", guard.Column, err)
		}
		if out.Guards == nil {
			out.Guards = map[string]causal.Readout{}
		}
		out.Guards[guard.Column] = got
		if worse(got, guard, looks) {
			out.Decision, out.Reason = RollBack, guard.Column+" got worse"
			return out, nil
		}
	}
	switch {
	case !done:
		out.Reason = fmt.Sprintf("%d of %d periods are in, and nothing clearly got worse", out.Periods, m.Periods)
	case out.Stage == StageFull:
		out.Decision, out.Reason = Advance, "nothing got worse after the full rollout"
		if result.Verdict == causal.Invalid || result.Verdict == causal.Inconclusive {
			out.Reason = "the canary showed the gain; the full rollout shows neither a gain nor a loss"
		}
	case result.Verdict == causal.Invalid:
		out.Decision, out.Reason = RollBack, "the groups already moved apart before the change, so the result says nothing"
	case result.Verdict == causal.Inconclusive:
		out.Decision, out.Reason = RollBack, "the canary showed no clear gain"
	default:
		out.Decision, out.Reason = Advance, m.Column+" got better"
	}
	return out, nil
}

// worse is true only for a clear loss. A stage is read again after every period,
// so an early look needs stronger evidence than the last one.
func worse(r causal.Readout, m Metric, looks int) bool {
	if r.Lift.PValue >= causal.DefaultAlpha/float64(looks) {
		return false
	}
	if *m.HigherIsBetter {
		return r.Verdict == causal.Lowered
	}
	return r.Verdict == causal.Raised
}

// nth is the nth earliest time, or the latest when there are fewer.
func nth(all []time.Time, n int) time.Time {
	if len(all) == 0 {
		return time.Time{}
	}
	slices.SortFunc(all, time.Time.Compare)
	return all[min(n, len(all))-1]
}
