package governance

import "github.com/idristarwala/agent-factory/internal/model"

// HumanWait is one way that work in a domain can stop until a person acts.
type HumanWait struct {
	What string `json:"what"`
	When string `json:"when"`
	// Avoid says which setting removes the wait. It is empty when none does.
	Avoid string `json:"avoid,omitempty"`
}

// HumanWaits lists what can wait for a person in a domain, in its own mode.
// reviewer says whether a live model can review rules here, and arbiter whether
// an arbiter can settle answers.
func HumanWaits(d model.Domain, reviewer, arbiter bool) []HumanWait {
	waits := []HumanWait{
		{"answer", "a pinned value or an open proposal set holds it", "release the pin or decide the set"},
		{"outside action", "no standing permission to act covers it", "grant a standing permission for act"},
		{"changed outside tool", "several domains share the tool", ""},
	}
	add := func(on bool, what, when, avoid string) {
		if on {
			waits = append(waits, HumanWait{what, when, avoid})
		}
	}
	mode := DomainGovernanceMode(d)
	autonomous := mode == model.GovernanceAutonomous
	settles := autonomous && arbiter
	configure := "set governance_mode to autonomous"
	if autonomous {
		configure = "configure a model for the arbiter role"
	}
	add(!settles, "answer", "no standing permission to decide covers the case, or the answer is uncertain, high risk, or sampled for random review", "grant a standing permission for decide, or "+configure)
	add(!settles, "answer", "a check fails or cannot tell", configure)
	add(!autonomous, "answer", "the attempt limit is reached without an answer", configure)
	add(settles, "answer", "the arbiter could not be reached in repeated tries, or the budget is spent", "")
	add(d.PersonRequired != nil && personRequiredIn(*d.PersonRequired, mode), "answer", "it matches person_required", "remove "+mode+" from person_required.modes")
	add(d.TaintPolicy.RequireApproval, "answer and outside action", "the case read untrusted content", "unset taint_policy.require_approval")
	add(d.Arbiter.ColdVerifier, "answer", "the cold verifier does not confirm it", "unset arbiter.cold_verifier")
	add(d.ReviewOps.CalibrationRate > 0, "answer", "it is sampled for two independent reviewers", "set review_ops.calibration_rate to 0")
	add(d.HighRiskRequiresTwoPeople, "outside action", "a second person has to approve it", "unset high_risk_requires_two_people")
	add(autonomous && !reviewer, "rule", "no live model is configured to review it", "configure a model for the judge role")
	add(autonomous && reviewer, "rule", "the reviewing agent failed three times", "")
	add(!autonomous, "rule", "it needs approval", "set governance_mode to autonomous")
	add(!autonomous, "tool call", "it asks for human approval, or it sends, pays, or deletes", "set governance_mode to autonomous")
	add(!autonomous, "trust promotion", "outcomes earned a wider limit", "set governance_mode to autonomous")
	add(!autonomous && (d.Intake == nil || d.Intake.Enabled == nil || *d.Intake.Enabled), "new case", "intake asks its questions first", "set intake.enabled to false")
	return waits
}

func personRequiredIn(req model.PersonRequired, mode string) bool {
	if len(req.Modes) == 0 {
		return mode != model.GovernanceAutonomous
	}
	return contains(req.Modes, mode)
}
