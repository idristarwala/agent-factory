package engine

import (
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

// GetEvalRun loads one persisted labeled-case evaluation.
func (f *Factory) GetEvalRun(id string) (model.EvalRun, error) {
	run, err := f.Store.GetEvalRun(id)
	if err != nil {
		return model.EvalRun{}, err
	}
	if run == nil || run.ID == "" {
		return model.EvalRun{}, errs.NewNotFound("evaluation " + id)
	}
	return *run, nil
}
