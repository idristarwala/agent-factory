package engine

import (
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
)

func scoreSameAsToday(d model.Domain, cases []LabeledCase) (model.SwarmScore, int) {
	return steward.ScoreSameAsToday(d, cases)
}

func sameAsTodayAnswer(d model.Domain, item LabeledCase, fields []string) (any, bool) {
	return steward.SameAsTodayAnswer(d, item, fields)
}

func domainWithNumbers(d model.Domain, cases []LabeledCase) model.Domain {
	return steward.DomainWithNumbers(d, cases)
}

func asNumberAnswer(d model.Domain, value any) any {
	return steward.AsNumberAnswer(d, value)
}

func comparedIndexes(d model.Domain, cases []LabeledCase) []int {
	return steward.ComparedIndexes(d, cases)
}

func caseNearKey(item LabeledCase, index int) string {
	return steward.CaseNearKey(item, index)
}

func skillOver(designRate, baselineRate float64) float64 {
	return steward.SkillOver(designRate, baselineRate)
}
