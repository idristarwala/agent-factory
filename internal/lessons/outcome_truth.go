package lessons

import (
	"fmt"
	"reflect"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/steward"
)

// trackOutcomes is how many outcomes a track record lists as its evidence.
const trackOutcomes = 5

func badProvenance(in OutcomeInput) string {
	switch in.Method {
	case "", model.OutcomeObserved, model.OutcomeBacktest, model.OutcomeHoldoutValidation, model.OutcomeExperiment:
	default:
		return "method must be observed, backtest, holdout_validation, or experiment"
	}
	for _, stamp := range []string{in.WindowStart, in.WindowEnd} {
		if _, ok := parseStamp(stamp); stamp != "" && !ok {
			return "window_start and window_end must be times"
		}
	}
	if in.WindowStart != "" && in.WindowEnd != "" && stampAfter(in.WindowStart, in.WindowEnd) {
		return "window_start is after window_end"
	}
	return ""
}

// latestOutcomes drops every outcome that a correction replaced.
func latestOutcomes(all []model.LiveOutcome) []model.LiveOutcome {
	replaced := map[string]bool{}
	for _, out := range all {
		replaced[out.PreviousID] = true
	}
	var latest []model.LiveOutcome
	for _, out := range all {
		if !replaced[out.ID] {
			latest = append(latest, out)
		}
	}
	return latest
}

// verifiedOutcome says whether an outcome may count as what really happened. It
// needs a source and a method, its window must have passed, and a method other
// than observation needs a record that shows it. Anything unknown is a no.
func (s *Service) verifiedOutcome(out model.LiveOutcome) bool {
	if out.Censored || out.Reserved || out.Actual == nil || out.Source == "" || out.Method == "" {
		return false
	}
	now := s.Clock().NowISO()
	for _, stamp := range []string{out.ObservedAt, out.AvailableAt, out.WindowEnd} {
		if _, ok := parseStamp(stamp); !ok || stampAfter(stamp, now) {
			return false
		}
	}
	if out.Method != model.OutcomeObserved {
		return s.outcomeProven(out)
	}
	if out.PredictionID == "" {
		return true
	}
	pred, ok := s.PredictionForOutcome(out)
	// A value read before the predicted moment is not the realized one.
	return ok && (pred.ExpectedObserveAt == "" || !stampAfter(pred.ExpectedObserveAt, out.ObservedAt))
}

// outcomeProven looks up the records an outcome names as its verification. All
// of them have to exist, belong to the domain, and show what the method claims.
func (s *Service) outcomeProven(out model.LiveOutcome) bool {
	if len(out.VerificationIDs) == 0 {
		return false
	}
	for _, id := range out.VerificationIDs {
		proven := false
		switch out.Method {
		case model.OutcomeBacktest:
			proven = s.backtestShows(id, out)
		case model.OutcomeHoldoutValidation:
			if raw, err := s.Store().Get("finding", id); err == nil && raw != nil {
				finding, err := decode[model.FindingSubmission](raw)
				proven = err == nil && finding.DomainID == out.DomainID && finding.ValidationStatus == "supports" && (out.FindingID == "" || out.FindingID == id)
			}
		case model.OutcomeExperiment:
			if proven = s.readoutShows(id, out); proven {
				break
			}
			action, err := s.Host.GetAction(id)
			proven = err == nil && action.DomainID == out.DomainID && action.State == model.ActionConfirmed && (out.ActionID == "" || out.ActionID == id)
		}
		if !proven {
			return false
		}
	}
	return true
}

// readoutShows says whether a verified readout of a finished test backs the
// outcome. An unclear readout proves nothing.
func (s *Service) readoutShows(id string, out model.LiveOutcome) bool {
	raw, err := s.Store().Get("experiment_readout", id)
	if err != nil || raw == nil {
		return false
	}
	verified, _ := raw["verified"].(bool)
	finding, _ := raw["finding_id"].(string)
	return verified && raw["domain_id"] == out.DomainID && (out.FindingID == "" || finding == out.FindingID)
}

func (s *Service) backtestShows(id string, out model.LiveOutcome) bool {
	raw, err := s.Store().Get("point_in_time_backtest", id)
	if err != nil || raw == nil {
		return false
	}
	report, err := decode[model.PointInTimeBacktest](raw)
	if err != nil || report.DomainID != out.DomainID || report.Unverified || !report.HistoricalCutoffEnforced {
		return false
	}
	if out.CaseID == "" {
		return true
	}
	for _, score := range report.CaseScores {
		if fmt.Sprint(score["case_id"]) == out.CaseID {
			return true
		}
	}
	return false
}

func provenanceOf(out model.LiveOutcome) model.OutcomeProvenance {
	return model.OutcomeProvenance{
		OutcomeID: out.ID, CaseID: out.CaseID, TargetField: out.TargetField, Source: out.Source, Method: out.Method,
		WindowStart: out.WindowStart, WindowEnd: out.WindowEnd, ObservedAt: out.ObservedAt,
		VerificationIDs: append([]string(nil), out.VerificationIDs...),
	}
}

// ReservedCase says whether a case is kept for final scoring.
func (s *Service) ReservedCase(caseID string) bool {
	outs, err := s.caseOutcomes(caseID)
	if err != nil {
		return true
	}
	for _, out := range outs {
		if out.Reserved {
			return true
		}
	}
	return false
}

func (s *Service) caseOutcomes(caseID string) ([]model.LiveOutcome, error) {
	rows, err := s.Host.FindField("live_outcome", "case_id", caseID)
	if err != nil {
		return nil, err
	}
	var outs []model.LiveOutcome
	for _, raw := range rows {
		out, err := decode[model.LiveOutcome](raw)
		if err != nil {
			return nil, err
		}
		outs = append(outs, out)
	}
	return latestOutcomes(outs), nil
}

// OutcomeTruth is the right answer of a case as verified outcomes show it. It
// applies only in autonomous mode, and a person's decision comes first. When
// outcomes disagree, or cover only part of the answer, there is no truth.
func (s *Service) OutcomeTruth(c model.Case, opts AssessOptions) (any, []model.OutcomeProvenance, bool) {
	outs, err := s.caseOutcomes(c.ID)
	if err != nil || len(outs) == 0 || s.Host.ReadTheWeb(c) {
		return nil, nil, false
	}
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil || !agentsDecide(d) || s.PersonDecided(c) {
		return nil, nil, false
	}
	if s.FinalIDs()[c.ID] && !opts.HeldOut && len(opts.HeldOutCaseIDs) == 0 {
		return nil, nil, false
	}
	known := map[string]any{}
	var from []model.OutcomeProvenance
	for _, out := range outs {
		if out.Reserved {
			return nil, nil, false
		}
		// A finding or an action is measured by its own metric, not by the answer.
		if out.DomainID != c.DomainID || out.FindingID != "" || out.ActionID != "" || out.PreMetric != nil || out.PostMetric != nil || !s.verifiedOutcome(out) {
			continue
		}
		if out.Method == model.OutcomeObserved && stampAfter(c.CreatedAt, out.ObservedAt) {
			// It was known before the case was answered, so the case may contain it.
			continue
		}
		values, ok := answerParts(d, out)
		if !ok {
			continue
		}
		for name, value := range values {
			if old, seen := known[name]; seen && !answersEqual(old, value) {
				return nil, nil, false
			}
			known[name] = value
		}
		from = append(from, provenanceOf(out))
	}
	if len(from) == 0 {
		return nil, nil, false
	}
	sort.Slice(from, func(i, j int) bool { return from[i].OutcomeID < from[j].OutcomeID })
	if !domainHasFields(d) {
		return known[""], from, true
	}
	for _, field := range d.AnswerFields {
		if _, ok := known[field.Name]; !ok {
			return nil, nil, false
		}
	}
	return known, from, true
}

// PersonDecided says whether a person's decision settles the case. A standing
// permission is the agents' own approval.
func (s *Service) PersonDecided(c model.Case) bool {
	if c.DecisionID == "" {
		return false
	}
	raw, err := s.Store().Get("decision", c.DecisionID)
	if err != nil || raw == nil {
		return err != nil
	}
	dec, err := decode[model.Decision](raw)
	if err != nil {
		return true
	}
	return dec.ActorKind != "standing_permission" && (dec.ConfirmedAnswer != nil || dec.Verdict == "accept")
}

// answerParts reads an outcome as the parts of an answer it settles. The key is
// empty in a domain with a single answer.
func answerParts(d model.Domain, out model.LiveOutcome) (map[string]any, bool) {
	fields, structured := asStructuredMap(out.Actual)
	if !domainHasFields(d) {
		if structured || !scalar(out.Actual) || (out.TargetField != "" && out.TargetField != "answer") {
			return nil, false
		}
		if len(d.AllowedAnswers) == 0 {
			return map[string]any{"": out.Actual}, true
		}
		for _, allowed := range d.AllowedAnswers {
			if strings.EqualFold(strings.TrimSpace(fmt.Sprint(out.Actual)), allowed) {
				return map[string]any{"": allowed}, true
			}
		}
		return nil, false
	}
	if !structured {
		name := out.TargetField
		if name == "" && len(d.AnswerFields) == 1 {
			name = d.AnswerFields[0].Name
		}
		fields = map[string]any{name: out.Actual}
	}
	parts := map[string]any{}
	for _, field := range d.AnswerFields {
		value, ok := fields[field.Name]
		if !ok {
			continue
		}
		if value, ok = fieldValue(field, value); !ok {
			return nil, false
		}
		parts[field.Name] = value
	}
	return parts, len(parts) > 0
}

func fieldValue(field model.AnswerField, value any) (any, bool) {
	if value == nil {
		return nil, false
	}
	switch field.Type {
	case "number", "integer":
		number, ok := learning.ParseScoreNumber(value)
		return number, ok
	case "boolean":
		yes, ok := value.(bool)
		return yes, ok
	case "enum":
		return value, len(field.Enum) == 0 || contains(field.Enum, fmt.Sprint(value))
	}
	return value, true
}

func scalar(value any) bool {
	switch reflect.ValueOf(value).Kind() {
	case reflect.Invalid, reflect.Map, reflect.Slice, reflect.Array, reflect.Struct, reflect.Pointer:
		return false
	}
	return true
}

// refreshOutcomes brings the answers of known cases in line with the outcomes
// seen since. Agents accept most answers before the outcome is known, and an
// outcome can be corrected later. A case whose outcome was withdrawn leaves the
// design. It reports whether anything changed.
func (s *Service) refreshOutcomes(design *steward.Design) (bool, error) {
	d, err := s.Host.GetDomain(design.DomainID)
	if err != nil || !agentsDecide(d) {
		return false, nil
	}
	outs, err := s.ListOutcomes(design.DomainID)
	if err != nil {
		return false, err
	}
	with := map[string]bool{}
	for _, out := range outs {
		with[out.CaseID] = true
	}
	changed := false
	gone := map[string]bool{}
	for _, side := range [][]steward.Case{design.Practice, design.HeldOut, design.Aside, design.Retired} {
		for i := range side {
			item := &side[i]
			if !with[item.ID] && len(item.Outcomes) == 0 {
				continue
			}
			c, err := s.Host.GetCase(item.ID)
			if err != nil || c.DomainID != design.DomainID {
				continue
			}
			if s.ReservedCase(item.ID) && !s.PersonDecided(c) {
				gone[item.ID], changed = true, true
				continue
			}
			truth, from, ok := s.OutcomeTruth(c, AssessOptions{})
			if ok {
				if !reflect.DeepEqual(item.Outcomes, from) {
					learned := steward.Case{Expected: truth}
					design.SameShape(&learned)
					item.Expected, item.Outcomes, changed = learned.Expected, from, true
				}
				continue
			}
			if len(item.Outcomes) == 0 {
				continue
			}
			changed = true
			if truth, ok = s.GroundTruth(c, AssessOptions{}); ok {
				decided := steward.Case{Expected: truth}
				design.SameShape(&decided)
				item.Expected, item.Outcomes = decided.Expected, nil
			} else {
				gone[item.ID] = true
			}
		}
	}
	if len(gone) > 0 {
		design.DropCases(gone)
	}
	return changed, nil
}

// OutcomeTrackRecord sums up how discovered problems, actions, and forecasts
// turned out in verified outcomes, best first. It is empty outside autonomous
// mode, where agents may not act on it alone.
func (s *Service) OutcomeTrackRecord(domainID string) ([]model.OutcomeTrack, error) {
	d, err := s.Host.GetDomain(domainID)
	if err != nil || !agentsDecide(d) {
		return nil, err
	}
	scores, err := s.ListOutcomeScores(domainID, "")
	if err != nil || len(scores) == 0 {
		return nil, err
	}
	outs, err := s.ListOutcomes(domainID)
	if err != nil {
		return nil, err
	}
	verified := map[string]model.LiveOutcome{}
	for _, out := range latestOutcomes(outs) {
		if s.verifiedOutcome(out) && !s.FinalIDs()[out.CaseID] {
			verified[out.ID] = out
		}
	}
	tracks := map[string]*model.OutcomeTrack{}
	for _, score := range scores {
		out, ok := verified[score.OutcomeID]
		if !ok {
			continue
		}
		key := score.Kind + "|" + score.FindingType
		track := tracks[key]
		if track == nil {
			track = &model.OutcomeTrack{FindingType: score.FindingType, Kind: score.Kind}
			tracks[key] = track
		}
		track.Scored++
		if score.Held {
			track.Held++
		}
		track.MeanScore += score.Score
		track.Outcomes = append(track.Outcomes, provenanceOf(out))
	}
	list := make([]model.OutcomeTrack, 0, len(tracks))
	for _, track := range tracks {
		track.MeanScore /= float64(track.Scored)
		if extra := len(track.Outcomes) - trackOutcomes; extra > 0 {
			track.Outcomes = track.Outcomes[extra:]
		}
		list = append(list, *track)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].MeanScore != list[j].MeanScore {
			return list[i].MeanScore > list[j].MeanScore
		}
		return list[i].Kind+list[i].FindingType < list[j].Kind+list[j].FindingType
	})
	return list, nil
}
