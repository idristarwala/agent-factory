package domains

import (
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

// TeamStages groups agents so that each one comes after every agent it waits
// for. Agents in one stage can start together.
func TeamStages(team []model.SpecialistTemplate) ([][]model.SpecialistTemplate, error) {
	known := map[string]bool{}
	for _, spec := range team {
		known[agentName(spec)] = true
	}
	for _, spec := range team {
		for _, id := range spec.After {
			if !known[id] {
				return nil, fmt.Errorf("agent %s waits for %q, which is not on the team", agentName(spec), id)
			}
		}
	}
	var stages [][]model.SpecialistTemplate
	done := map[string]bool{}
	left := team
	for len(left) > 0 {
		var stage, later []model.SpecialistTemplate
		for _, spec := range left {
			ready := true
			for _, id := range spec.After {
				ready = ready && done[id]
			}
			if ready {
				stage = append(stage, spec)
			} else {
				later = append(later, spec)
			}
		}
		if len(stage) == 0 {
			var names []string
			for _, spec := range later {
				names = append(names, agentName(spec))
			}
			return nil, fmt.Errorf("agents %s wait for each other", strings.Join(names, ", "))
		}
		for _, spec := range stage {
			done[agentName(spec)] = true
		}
		stages, left = append(stages, stage), later
	}
	return stages, nil
}

func agentName(spec model.SpecialistTemplate) string {
	if spec.ID != "" {
		return spec.ID
	}
	return spec.Role
}
