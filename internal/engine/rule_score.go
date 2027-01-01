package engine

import (
	"context"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
)

const ruleMaxCases = 60

// measureRule answers the same settled cases with and without one rule, in
// throwaway factories. Of several runs it keeps the least favorable.
func (f *Factory) measureRule(ctx context.Context, d model.Domain, rule model.Lesson, cases []LabeledCase, runs int, alpha float64) (model.RuleImpact, error) {
	ctx = withPictures(ctx)
	impact := model.RuleImpact{Verdict: model.RuleTooEarly, Runs: runs, MeasuredAt: f.Clock.NowISO()}
	if len(cases) > ruleMaxCases {
		cases = cases[len(cases)-ruleMaxCases:]
	}
	if len(cases) == 0 {
		return impact, nil
	}
	// The domain pays for its own tests, so its spending limit stops them.
	reservation, err := f.ReserveBudget(d.ID, 0.01)
	if err != nil {
		return impact, err
	}
	var others []model.Lesson
	for _, lesson := range f.activeRules(d) {
		if lesson.ID != rule.ID {
			others = append(others, lesson)
		}
	}
	cost := 0.0
	for run := 0; run < runs; run++ {
		var with, without model.SwarmScore
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			without = f.scoreRules(ctx, d, others, cases)
		}()
		with = f.scoreRules(ctx, d, append(append([]model.Lesson{}, others...), rule), cases)
		wg.Wait()
		cost += with.CostUSD + without.CostUSD
		one := compareScores(cases, with, without)
		if run == 0 || one.Fixed-one.Broken < impact.Fixed-impact.Broken {
			one.Runs, one.MeasuredAt = runs, impact.MeasuredAt
			impact = one
		}
		// The worst run counts, so more runs cannot make a rule pass now.
		if ruleVerdict(impact.Fixed, impact.Broken, impact.Compared, alpha) != model.RuleHelpful {
			impact.Runs = run + 1
			break
		}
	}
	impact.CostUSD = cost
	impact.Verdict = ruleVerdict(impact.Fixed, impact.Broken, impact.Compared, alpha)
	if impact.Compared == 0 {
		impact.Error = "no settled case could be answered both ways"
	}
	return impact, f.Store.SettleBudget(reservation, &cost)
}

func compareScores(cases []LabeledCase, with, without model.SwarmScore) model.RuleImpact {
	wrong := func(score model.SwarmScore) (map[string]bool, map[string]bool) {
		missed, failed := map[string]bool{}, map[string]bool{}
		for _, miss := range score.Misses {
			missed[miss.CaseID] = true
			failed[miss.CaseID] = failed[miss.CaseID] || miss.Error != ""
		}
		return missed, failed
	}
	missedWith, failedWith := wrong(with)
	missedWithout, failedWithout := wrong(without)
	out := model.RuleImpact{}
	for _, item := range cases {
		// A dropped connection says nothing about the rule.
		if failedWith[item.ID] || failedWithout[item.ID] {
			continue
		}
		out.Compared++
		rightWith, rightWithout := !missedWith[item.ID], !missedWithout[item.ID]
		if rightWith {
			out.RightWith++
		}
		if rightWithout {
			out.RightWithout++
		}
		if rightWith && !rightWithout {
			out.Fixed++
		}
		if rightWithout && !rightWith {
			out.Broken++
			if len(out.BrokenCases) < 10 {
				out.BrokenCases = append(out.BrokenCases, item.ID)
			}
		}
	}
	return out
}

// scoreRules answers cases with the domain as it runs now and exactly these rules.
func (f *Factory) scoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []LabeledCase) model.SwarmScore {
	// The mistakes made here teach the factory, and the web may hold the answers.
	d.WebSearch.Enabled = false
	return f.scoreCases(ctx, d.ID, cases, d.TeamMode == model.TeamSpecialists, func() (*Factory, func(), error) {
		scratch, cleanup, err := f.scratchEvalFactory(d, "live")
		if err != nil {
			return nil, nil, err
		}
		if err := scratch.installRules(d.ID, rules); err != nil {
			cleanup()
			return nil, nil, err
		}
		return scratch, cleanup, nil
	})
}

// installRules makes these the only rules of a throwaway factory's domain.
func (f *Factory) installRules(domainID string, rules []model.Lesson) error {
	d, err := f.getDomain(domainID)
	if err != nil {
		return err
	}
	current, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return err
	}
	active := []string{}
	for _, rule := range rules {
		rule.DomainID, rule.State = domainID, model.LessonActive
		if err := f.save("lesson", rule.ID, rule); err != nil {
			return err
		}
		active = append(active, rule.ID)
	}
	current.ActiveLessonIDs = active
	return f.save("configuration", current.ID, current)
}
