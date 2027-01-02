package steward

import "github.com/idristarwala/agent-factory/internal/model"

// Evidence is one named fact attached to a past case.
type Evidence struct {
	Name        string               `json:"name"`
	Status      model.EvidenceStatus `json:"status"`
	Value       any                  `json:"value"`
	Source      string               `json:"source"`
	Sensitivity model.Sensitivity    `json:"sensitivity"`
	Provenance  string               `json:"provenance"`
}

// Case is one past case with a known ground-truth answer.
type Case struct {
	ID           string                `json:"id"`
	ItemID       string                `json:"item_id,omitempty"`
	Input        map[string]any        `json:"input,omitempty"`
	Metadata     map[string]any        `json:"metadata,omitempty"`
	Evidence     []Evidence            `json:"evidence,omitempty"`
	Observations []Evidence            `json:"observations,omitempty"`
	Images       []model.ImageEvidence `json:"images,omitempty"`
	Expected     any                   `json:"expected"`
	// Outcomes say where Expected comes from when it is a verified outcome.
	Outcomes     []model.OutcomeProvenance `json:"outcomes,omitempty"`
	Intervention *bool                     `json:"intervention,omitempty"`
	CleanControl *bool                     `json:"clean_control,omitempty"`
}
