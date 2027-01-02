package lessons

import (
	"context"
	"sync"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
)

const ruleMaxCases = 60

// measureRule answers the same settled cases with and without one rule, in
// throwaway factories. Of several runs it keeps the least favorable.
func (s *Service) MeasureRule(ctx context.Context, d model.Domain, rule model.Lesson, cases []steward.Case, runs int, alpha float64) (model.RuleImpact, error) {
	ctx = s.Host.WithPictures(ctx)
	impact := model.RuleImpact{Verdict: model.RuleTooEarly, Runs: runs, MeasuredAt: s.Clock().NowISO()}
	if len(cases) > ruleMaxCases {
		cases = cases[len(cases)-ruleMaxCases:]
	}
	if len(cases) == 0 {
		return impact, nil
	}
	// The domain pays for its own tests, so its spending limit stops them.
	reservation, err := s.Host.ReserveBudget(d.ID, 0.01)
	if err != nil {
		return impact, err
	}
	var others []model.Lesson
	for _, lesson := range s.Host.ActiveRules(d) {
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
			without = s.ScoreRules(ctx, d, others, cases)
		}()
		with = s.ScoreRules(ctx, d, append(append([]model.Lesson{}, others...), rule), cases)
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
	return impact, s.Store().SettleBudget(reservation, &cost)
}

func compareScores(cases []steward.Case, with, without model.SwarmScore) model.RuleImpact {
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
func (s *Service) ScoreRules(ctx context.Context, d model.Domain, rules []model.Lesson, cases []steward.Case) model.SwarmScore {
	return s.Host.ScoreRules(ctx, d, rules, cases)
}

// installRules makes these the only rules of a throwaway factory's domain.
func (s *Service) InstallRules(domainID string, rules []model.Lesson) error {
	d, err := s.Host.GetDomain(domainID)
	if err != nil {
		return err
	}
	current, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return err
	}
	active := []string{}
	for _, rule := range rules {
		rule.DomainID, rule.State = domainID, model.LessonActive
		if err := s.Host.Save("lesson", rule.ID, rule); err != nil {
			return err
		}
		active = append(active, rule.ID)
	}
	current.ActiveLessonIDs = active //invariant:allow versionwrites -- a throwaway factory that only scores these rules
	//invariant:allow strictwrites -- a throwaway factory that only scores these rules
	return s.Host.Save("configuration", current.ID, current)
}
