package model

const (
	// AnswerCorrected means agents replaced a past answer that the evidence contradicts.
	AnswerCorrected = "corrected"
	// AnswerWaiting means the evidence contradicts a past answer, and a person decides.
	AnswerWaiting = "waiting"
	// AnswerUnsettled means the checks disagreed, so nobody knows which answer is right.
	AnswerUnsettled = "unsettled"
	// AnswerSettled means a person chose the answer. Agents do not check it again.
	AnswerSettled = "settled"
)

// AnswerCheck records a past answer that the case's own evidence seems to
// contradict. The answer as it was given is always kept, so it can be put back.
type AnswerCheck struct {
	CaseID string `json:"case_id"`
	// Input is the case's evidence in short form.
	Input map[string]any `json:"input,omitempty"`
	// Recorded is the answer as it was given.
	Recorded any `json:"recorded"`
	// Suggested is the answer the evidence supports.
	Suggested any    `json:"suggested"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
	// Answer is the one in use. It is empty while the case is left out.
	Answer    any    `json:"answer,omitempty"`
	DecidedBy string `json:"decided_by,omitempty"`
	DecidedAt string `json:"decided_at,omitempty"`
}

// LeftOut says whether the case may neither teach nor score.
func (c AnswerCheck) LeftOut() bool {
	return c.Status == AnswerWaiting || c.Status == AnswerUnsettled
}
