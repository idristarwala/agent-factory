package reports

import "github.com/idristarwala/agent-factory/internal/model"

// AttachDoneEvaluation copies done-criteria results onto epic fields when present.
func AttachDoneEvaluation(epic EpicFields, eval model.DoneEvaluation) EpicFields {
	if len(epic.DoneChecks) > 0 {
		return epic
	}
	if eval.Unchecked {
		epic.DoneChecks = []CheckResult{{ID: "unchecked", Kind: "done_criteria", Expected: "declared checks", Observed: "unchecked", Passed: false}}
		return epic
	}
	if len(eval.Results) == 0 {
		return epic
	}
	out := make([]CheckResult, 0, len(eval.Results))
	for _, result := range eval.Results {
		out = append(out, CheckResult{
			ID:       result.CheckID,
			Kind:     result.Kind,
			Expected: result.Expected,
			Observed: result.Observed,
			Passed:   result.Passed,
			Error:    result.Error,
		})
	}
	epic.DoneChecks = out
	return epic
}
