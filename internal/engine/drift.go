package engine

import (
	"fmt"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

const (
	driftMinSamples  = 5
	driftWindowSize  = 20
	driftKindReject  = "reject"
	driftKindCorrect = "field_correction"
	driftKindShadow  = "shadow_mismatch"
	driftKindUndo    = "delivery_undo"
	driftKindAccept  = "accept"
	circuitActor     = "circuit-breaker"
)

func (f *Factory) attributeDecisionDrift(prop model.Proposal, dec model.Decision) {
	harm := 0.0
	kind := driftKindAccept
	if dec.Verdict == "reject" {
		harm = 1
		kind = driftKindReject
	} else if fieldCorrectionHarm(dec) {
		harm = 1
		kind = driftKindCorrect
	}
	standing := dec.StandingPermissionID
	if standing == "" {
		standing = propStandingPermission(prop, dec)
	}
	f.recordDriftForProposal(prop, standing, kind, harm, "", "")
}

func fieldCorrectionHarm(dec model.Decision) bool {
	for _, field := range dec.FieldDecisions {
		verdict := strings.ToLower(field.Verdict)
		if verdict == "corrected" || verdict == "correct" || verdict == "rejected" || verdict == "reject" {
			return true
		}
	}
	return false
}

func propStandingPermission(prop model.Proposal, dec model.Decision) string {
	if dec.StandingPermissionID != "" {
		return dec.StandingPermissionID
	}
	_ = prop
	return ""
}

func (f *Factory) attributeCorrectionDrift(originalProposalID string) {
	if originalProposalID == "" {
		return
	}
	prop, err := f.getProposal(originalProposalID)
	if err != nil {
		return
	}
	standing := ""
	if c, err := f.getCase(prop.CaseID); err == nil && c.DecisionID != "" {
		if raw, _ := f.Store.Get("decision", c.DecisionID); raw != nil {
			if dec, decErr := decode[model.Decision](raw); decErr == nil {
				standing = dec.StandingPermissionID
			}
		}
	}
	f.recordDriftForProposal(prop, standing, driftKindCorrect, 1, "", "")
}

func (f *Factory) attributeShadowDrift(rec model.ShadowRecord) {
	if !rec.Compared || rec.Agreement {
		return
	}
	if rec.ProposalID == "" {
		return
	}
	prop, err := f.getProposal(rec.ProposalID)
	if err != nil {
		return
	}
	f.recordDriftForProposal(prop, "", driftKindShadow, 1, rec.ActionID, rec.ID)
}

func (f *Factory) attributeUndoDrift(action model.Action) {
	propID := ""
	if c, err := f.getCase(action.CaseID); err == nil {
		propID = c.ProposalID
	}
	if propID != "" {
		if prop, err := f.getProposal(propID); err == nil {
			f.recordDriftForProposal(prop, action.StandingPermissionID, driftKindUndo, 1, action.ID, "")
			return
		}
	}
	for _, lessonID := range action.LessonIDs {
		f.recordDriftSample(action.DomainID, lessonID, action.StandingPermissionID, action.CaseID, "", action.ID, driftKindUndo, 1)
	}
	if len(action.LessonIDs) == 0 && action.StandingPermissionID != "" {
		f.recordDriftSample(action.DomainID, "", action.StandingPermissionID, action.CaseID, "", action.ID, driftKindUndo, 1)
	}
}

func (f *Factory) recordDriftForProposal(prop model.Proposal, standingID, kind string, harm float64, actionID, _ string) {
	c, err := f.getCase(prop.CaseID)
	if err != nil {
		return
	}
	if len(prop.LessonIDs) == 0 && standingID == "" {
		return
	}
	for _, lessonID := range prop.LessonIDs {
		f.recordDriftSample(c.DomainID, lessonID, standingID, c.ID, prop.ID, actionID, kind, harm)
	}
	if len(prop.LessonIDs) == 0 && standingID != "" {
		f.recordDriftSample(c.DomainID, "", standingID, c.ID, prop.ID, actionID, kind, harm)
	}
}

func (f *Factory) recordDriftSample(domainID, lessonID, standingID, caseID, proposalID, actionID, kind string, harm float64) {
	sample := model.DriftSample{
		ID: ids.New("dft"), DomainID: domainID, LessonID: lessonID, StandingPermissionID: standingID,
		CaseID: caseID, ProposalID: proposalID, ActionID: actionID, Kind: kind, Harm: harm, CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save("drift_sample", sample.ID, sample); err != nil {
		return
	}
	f.event("drift_sample", map[string]any{"id": sample.ID, "lesson_id": lessonID, "standing_permission_id": standingID, "kind": kind, "harm": harm})
	if lessonID != "" {
		_ = f.refreshDriftMetric(domainID, lessonID, "")
		_ = f.maybeTripLessonBreaker(domainID, lessonID)
	}
	if standingID != "" {
		_ = f.refreshDriftMetric(domainID, "", standingID)
		_ = f.maybeTripPermissionBreaker(domainID, standingID)
	}
}

func driftMetricID(domainID, lessonID, standingID string) string {
	if lessonID != "" {
		return domainID + ":lesson:" + lessonID
	}
	return domainID + ":permission:" + standingID
}

func (f *Factory) refreshDriftMetric(domainID, lessonID, standingID string) model.DriftMetric {
	samples := f.recentDriftSamples(domainID, lessonID, standingID)
	harmEvents := 0
	harmSum := 0.0
	for _, sample := range samples {
		harmSum += sample.Harm
		if sample.Harm > 0 {
			harmEvents++
		}
	}
	harm := 0.0
	if len(samples) > 0 {
		harm = harmSum / float64(len(samples))
	}
	d, _ := f.getDomain(domainID)
	metric := model.DriftMetric{
		ID: driftMetricID(domainID, lessonID, standingID), DomainID: domainID, LessonID: lessonID,
		StandingPermissionID: standingID, Samples: len(samples), HarmEvents: harmEvents, Harm: harm,
		HMax: d.HMax, MinSamples: driftMinSamples, UpdatedAt: f.Clock.NowISO(),
	}
	_ = f.save("drift_metric", metric.ID, metric)
	return metric
}

func (f *Factory) recentDriftSamples(domainID, lessonID, standingID string) []model.DriftSample {
	all, _ := f.Store.All("drift_sample")
	var matched []model.DriftSample
	for _, raw := range all {
		sample, err := decode[model.DriftSample](raw)
		if err != nil || sample.DomainID != domainID {
			continue
		}
		if lessonID != "" && sample.LessonID != lessonID {
			continue
		}
		if standingID != "" && sample.StandingPermissionID != standingID {
			continue
		}
		if lessonID == "" && standingID == "" {
			continue
		}
		matched = append(matched, sample)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].CreatedAt < matched[j].CreatedAt })
	if len(matched) > driftWindowSize {
		matched = matched[len(matched)-driftWindowSize:]
	}
	return matched
}

func (f *Factory) maybeTripLessonBreaker(domainID, lessonID string) error {
	metric := f.refreshDriftMetric(domainID, lessonID, "")
	if metric.Samples < driftMinSamples || metric.Harm <= metric.HMax {
		return nil
	}
	lesson, err := f.getLesson(lessonID)
	if err != nil || lesson.State != model.LessonActive {
		return err
	}
	result, err := f.pauseLessonAutomatic(lessonID, fmt.Sprintf("rolling live harm %.3f exceeded h_max %.3f after %d samples", metric.Harm, metric.HMax, metric.Samples))
	if err != nil {
		return err
	}
	event := model.CircuitBreakerEvent{
		ID: ids.New("brk"), DomainID: domainID, LessonID: lessonID,
		ConfigurationID: fmt.Sprint(result["configuration_id"]), Harm: metric.Harm, HMax: metric.HMax,
		Samples: metric.Samples, FlaggedProposals: stringSlice(result["flagged_proposals"]),
		FlaggedActions: stringSlice(result["flagged_actions"]),
		Reason:         "rolling live harm breached the domain h_max", CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save("circuit_breaker", event.ID, event); err != nil {
		return err
	}
	note := model.OwnerNotification{
		ID: ids.New("ntf"), DomainID: domainID, Kind: "circuit_breaker",
		Title: "Lesson paused by the live harm circuit-breaker",
		Body:  fmt.Sprintf("Lesson %s was paused after rolling harm %.3f exceeded h_max %.3f.", lessonID, metric.Harm, metric.HMax),
		RefID: event.ID, Payload: map[string]any{"lesson_id": lessonID, "harm": metric.Harm, "h_max": metric.HMax, "samples": metric.Samples},
		CreatedAt: f.Clock.NowISO(),
	}
	_ = f.save("owner_notification", note.ID, note)
	f.event("circuit_breaker", map[string]any{"id": event.ID, "lesson_id": lessonID, "harm": metric.Harm, "h_max": metric.HMax, "configuration_id": event.ConfigurationID})
	f.event("owner_notification", map[string]any{"id": note.ID, "kind": note.Kind, "lesson_id": lessonID})
	return nil
}

func (f *Factory) maybeTripPermissionBreaker(domainID, standingID string) error {
	metric := f.refreshDriftMetric(domainID, "", standingID)
	if metric.Samples < driftMinSamples || metric.Harm <= metric.HMax {
		return nil
	}
	perm, err := f.getPermission(standingID)
	if err != nil || !perm.Active {
		return err
	}
	perm.Active = false
	perm.Narrowed = true
	if err := f.save("permission", perm.ID, perm); err != nil {
		return err
	}
	event := model.CircuitBreakerEvent{
		ID: ids.New("brk"), DomainID: domainID, StandingPermissionID: standingID,
		Harm: metric.Harm, HMax: metric.HMax, Samples: metric.Samples,
		Reason: "standing permission rolling live harm breached the domain h_max", CreatedAt: f.Clock.NowISO(),
	}
	_ = f.save("circuit_breaker", event.ID, event)
	note := model.OwnerNotification{
		ID: ids.New("ntf"), DomainID: domainID, Kind: "circuit_breaker",
		Title: "Standing permission narrowed by the live harm circuit-breaker",
		Body:  fmt.Sprintf("Standing permission %s was narrowed after rolling harm %.3f exceeded h_max %.3f.", standingID, metric.Harm, metric.HMax),
		RefID: event.ID, CreatedAt: f.Clock.NowISO(),
	}
	_ = f.save("owner_notification", note.ID, note)
	f.event("circuit_breaker", map[string]any{"id": event.ID, "standing_permission_id": standingID, "harm": metric.Harm})
	return nil
}

func (f *Factory) pauseLessonAutomatic(lessonID, reason string) (map[string]any, error) {
	lesson, err := f.getLesson(lessonID)
	if err != nil {
		return nil, err
	}
	d, err := f.getDomain(lesson.DomainID)
	if err != nil {
		return nil, err
	}
	if err := learning.Transition(&lesson, model.LessonPaused); err != nil {
		return nil, f.refuse("Pause", err.Error())
	}
	current, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, err
	}
	var remaining []string
	for _, id := range current.ActiveLessonIDs {
		if id != lessonID {
			remaining = append(remaining, id)
		}
	}
	cfg := f.newConfiguration(d, &current, remaining)
	d.CurrentConfigurationID = cfg.ID
	lesson.Learned = false
	if lesson.Evidence == nil {
		lesson.Evidence = map[string]any{}
	}
	lesson.Evidence["paused_by"] = circuitActor
	lesson.Evidence["pause_reason"] = reason
	if err := f.Store.ActivateConfiguration(d, lesson, cfg); err != nil {
		return nil, err
	}
	flaggedProps, flaggedActs := f.flagLessonWork(lessonID, "a lesson it used was paused by the live harm circuit-breaker")
	result := map[string]any{"configuration_id": cfg.ID, "flagged_proposals": flaggedProps, "flagged_actions": flaggedActs, "reason": reason}
	f.event("pause_lesson", result)
	return result, nil
}

func (f *Factory) flagLessonWork(lessonID, reason string) ([]string, []string) {
	var flaggedProps, flaggedActs []string
	props, _ := f.Store.All("proposal")
	for _, raw := range props {
		prop, _ := decode[model.Proposal](raw)
		if !contains(prop.LessonIDs, lessonID) {
			continue
		}
		c, _ := f.getCase(prop.CaseID)
		if c.Condition.Open() {
			prop.Flagged = true
			prop.FlagReason = reason
			if err := f.save("proposal", prop.ID, prop); err == nil {
				flaggedProps = append(flaggedProps, prop.ID)
			}
		}
	}
	acts, _ := f.Store.All("action")
	for _, raw := range acts {
		action, _ := decode[model.Action](raw)
		if contains(action.LessonIDs, lessonID) && (action.State == model.ActionProposed || action.State == model.ActionAuthorized) {
			action.Flagged = true
			action.FlagReason = reason
			if err := f.save("action", action.ID, action); err == nil {
				flaggedActs = append(flaggedActs, action.ID)
			}
		}
	}
	return flaggedProps, flaggedActs
}

func (f *Factory) ListDriftMetrics(domainID string) ([]model.DriftMetric, error) {
	all, err := f.Store.All("drift_metric")
	if err != nil {
		return nil, err
	}
	out := make([]model.DriftMetric, 0, len(all))
	for _, raw := range all {
		metric, err := decode[model.DriftMetric](raw)
		if err != nil {
			continue
		}
		if domainID != "" && metric.DomainID != domainID {
			continue
		}
		out = append(out, metric)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func (f *Factory) ListCircuitBreakers(domainID string) ([]model.CircuitBreakerEvent, error) {
	all, err := f.Store.All("circuit_breaker")
	if err != nil {
		return nil, err
	}
	out := make([]model.CircuitBreakerEvent, 0, len(all))
	for _, raw := range all {
		event, err := decode[model.CircuitBreakerEvent](raw)
		if err != nil {
			continue
		}
		if domainID != "" && event.DomainID != domainID {
			continue
		}
		out = append(out, event)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

func (f *Factory) ListOwnerNotifications(domainID string) ([]model.OwnerNotification, error) {
	all, err := f.Store.All("owner_notification")
	if err != nil {
		return nil, err
	}
	out := make([]model.OwnerNotification, 0, len(all))
	for _, raw := range all {
		note, err := decode[model.OwnerNotification](raw)
		if err != nil {
			continue
		}
		if domainID != "" && note.DomainID != domainID {
			continue
		}
		out = append(out, note)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}
