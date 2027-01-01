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
	subjects := driftSubjectSet{lessons: append([]string{}, action.LessonIDs...)}
	for _, lessonID := range action.LessonIDs {
		f.recordDriftSample(action.DomainID, lessonID, action.StandingPermissionID, "", "", action.CaseID, "", action.ID, driftKindUndo, 1, subjects)
	}
	if len(action.LessonIDs) == 0 && action.StandingPermissionID != "" {
		f.recordDriftSample(action.DomainID, "", action.StandingPermissionID, "", "", action.CaseID, "", action.ID, driftKindUndo, 1, subjects)
	}
}

func (f *Factory) recordDriftForProposal(prop model.Proposal, standingID, kind string, harm float64, actionID, _ string) {
	c, err := f.getCase(prop.CaseID)
	if err != nil {
		return
	}
	subjects := f.driftSubjects(prop, c)
	if len(prop.LessonIDs) == 0 && standingID == "" && len(subjects.checks) == 0 && len(subjects.rules) == 0 {
		return
	}
	for _, lessonID := range prop.LessonIDs {
		f.recordDriftSample(c.DomainID, lessonID, standingID, "", "", c.ID, prop.ID, actionID, kind, harm, subjects)
	}
	if len(prop.LessonIDs) == 0 && standingID != "" {
		f.recordDriftSample(c.DomainID, "", standingID, "", "", c.ID, prop.ID, actionID, kind, harm, subjects)
	}
	if len(prop.LessonIDs) == 0 && standingID == "" {
		f.recordDriftSample(c.DomainID, "", "", "", "", c.ID, prop.ID, actionID, kind, harm, subjects)
	}
}

type driftSubjectSet struct {
	lessons []string
	checks  []string
	rules   []string
}

func (f *Factory) driftSubjects(prop model.Proposal, c model.Case) driftSubjectSet {
	out := driftSubjectSet{lessons: append([]string{}, prop.LessonIDs...)}
	for _, result := range prop.CheckResults {
		if result.CheckName != "" {
			out.checks = append(out.checks, result.CheckName)
		}
	}
	return out
}

func (f *Factory) recordDriftSample(domainID, lessonID, standingID, checkID, ruleID, caseID, proposalID, actionID, kind string, harm float64, subjects driftSubjectSet) {
	sample := model.DriftSample{
		ID: ids.New("dft"), DomainID: domainID, LessonID: lessonID, StandingPermissionID: standingID,
		CheckID: checkID, RuleID: ruleID, CaseID: caseID, ProposalID: proposalID, ActionID: actionID,
		Kind: kind, Harm: harm, CoActiveLessonIDs: append([]string{}, subjects.lessons...),
		CoActiveCheckIDs: append([]string{}, subjects.checks...), CoActiveRuleIDs: append([]string{}, subjects.rules...),
		CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save("drift_sample", sample.ID, sample); err != nil {
		return
	}
	f.event("drift_sample", map[string]any{"id": sample.ID, "lesson_id": lessonID, "standing_permission_id": standingID, "check_id": checkID, "rule_id": ruleID, "kind": kind, "harm": harm})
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
	all := f.loadDriftSamples()
	samples := filterRecentDriftSamples(all, domainID, lessonID, standingID, "", "")
	harmEvents := 0
	rawSum := 0.0
	for _, sample := range samples {
		rawSum += sample.Harm
		if sample.Harm > 0 {
			harmEvents++
		}
	}
	rawHarm := 0.0
	if len(samples) > 0 {
		rawHarm = rawSum / float64(len(samples))
	}
	harm := rawHarm
	loo := false
	if lessonID != "" && coActiveLessonCount(samples) > 1 {
		harm = leaveOneOutHarmFrom(all, domainID, "lesson", lessonID, samples)
		loo = true
	}
	d, _ := f.getDomain(domainID)
	metric := model.DriftMetric{
		ID: driftMetricID(domainID, lessonID, standingID), DomainID: domainID, LessonID: lessonID,
		StandingPermissionID: standingID, Samples: len(samples), HarmEvents: harmEvents, Harm: harm,
		RawHarm: rawHarm, LeaveOneOut: loo, HMax: d.HMax, MinSamples: driftMinSamples, UpdatedAt: f.Clock.NowISO(),
	}
	_ = f.save("drift_metric", metric.ID, metric)
	return metric
}

func (f *Factory) loadDriftSamples() []model.DriftSample {
	tenant := ""
	if f.Store != nil {
		tenant = f.Store.CurrentTenant()
	}
	f.driftMu.Lock()
	if f.driftCacheOK && f.driftCacheTenant == tenant {
		out := append([]model.DriftSample{}, f.driftCache...)
		f.driftMu.Unlock()
		return out
	}
	f.driftMu.Unlock()
	all, _ := f.listKind("drift_sample")
	out := make([]model.DriftSample, 0, len(all))
	for _, raw := range all {
		sample, err := decode[model.DriftSample](raw)
		if err != nil {
			continue
		}
		out = append(out, sample)
	}
	f.driftMu.Lock()
	f.driftCache = append([]model.DriftSample{}, out...)
	f.driftCacheOK = true
	f.driftCacheTenant = tenant
	f.driftMu.Unlock()
	return out
}

func (f *Factory) recentDriftSamples(domainID, lessonID, standingID, checkID, ruleID string) []model.DriftSample {
	return filterRecentDriftSamples(f.loadDriftSamples(), domainID, lessonID, standingID, checkID, ruleID)
}

func filterRecentDriftSamples(all []model.DriftSample, domainID, lessonID, standingID, checkID, ruleID string) []model.DriftSample {
	var matched []model.DriftSample
	for _, sample := range all {
		if sample.DomainID != domainID {
			continue
		}
		if lessonID != "" && sample.LessonID != lessonID {
			continue
		}
		if standingID != "" && sample.StandingPermissionID != standingID {
			continue
		}
		if checkID != "" && sample.CheckID != checkID && !contains(sample.CoActiveCheckIDs, checkID) {
			continue
		}
		if ruleID != "" && sample.RuleID != ruleID && !contains(sample.CoActiveRuleIDs, ruleID) {
			continue
		}
		if lessonID == "" && standingID == "" && checkID == "" && ruleID == "" {
			continue
		}
		if standingID != "" || ((checkID != "" || ruleID != "") && sample.LessonID != "") {
			key := sample.CaseID + ":" + sample.ProposalID + ":" + sample.Kind
			dup := false
			for _, existing := range matched {
				if existing.CaseID+":"+existing.ProposalID+":"+existing.Kind == key {
					dup = true
					break
				}
			}
			if dup {
				continue
			}
		}
		matched = append(matched, sample)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].CreatedAt < matched[j].CreatedAt })
	if len(matched) > driftWindowSize {
		matched = matched[len(matched)-driftWindowSize:]
	}
	return matched
}

func (f *Factory) leaveOneOutHarm(domainID, kind, subjectID string, subjectSamples []model.DriftSample) float64 {
	return leaveOneOutHarmFrom(f.loadDriftSamples(), domainID, kind, subjectID, subjectSamples)
}

func leaveOneOutHarmFrom(all []model.DriftSample, domainID, kind, subjectID string, subjectSamples []model.DriftSample) float64 {
	if len(subjectSamples) == 0 {
		return 0
	}
	without := samplesWithoutSubjectFrom(all, domainID, kind, subjectID)
	raw := meanHarm(subjectSamples)
	if len(without) == 0 {
		isolated := isolatedSubjectSamples(kind, subjectID, subjectSamples)
		if len(isolated) > 0 && len(isolated) < len(subjectSamples) {
			return meanHarm(isolated)
		}
		return raw
	}
	marginal := raw - meanHarm(without)
	if marginal < 0 {
		return 0
	}
	return marginal
}

func isolatedSubjectSamples(kind, subjectID string, samples []model.DriftSample) []model.DriftSample {
	var out []model.DriftSample
	for _, sample := range samples {
		co := coActiveFor(kind, sample)
		if len(co) <= 1 {
			out = append(out, sample)
			continue
		}
		onlySelf := true
		for _, id := range co {
			if id != subjectID {
				onlySelf = false
				break
			}
		}
		if onlySelf {
			out = append(out, sample)
		}
	}
	return out
}

func coActiveFor(kind string, sample model.DriftSample) []string {
	switch kind {
	case "check":
		return sample.CoActiveCheckIDs
	case "rule":
		return sample.CoActiveRuleIDs
	default:
		if len(sample.CoActiveLessonIDs) > 0 {
			return sample.CoActiveLessonIDs
		}
		if sample.LessonID != "" {
			return []string{sample.LessonID}
		}
		return nil
	}
}

func (f *Factory) samplesWithoutSubject(domainID, kind, subjectID string) []model.DriftSample {
	return samplesWithoutSubjectFrom(f.loadDriftSamples(), domainID, kind, subjectID)
}

func samplesWithoutSubjectFrom(all []model.DriftSample, domainID, kind, subjectID string) []model.DriftSample {
	seen := map[string]bool{}
	var matched []model.DriftSample
	for _, sample := range all {
		if sample.DomainID != domainID {
			continue
		}
		key := sample.CaseID + ":" + sample.ProposalID + ":" + sample.Kind + ":" + sample.CreatedAt
		if seen[key] {
			continue
		}
		if !sampleHasKind(kind, sample) {
			continue
		}
		if subjectFired(kind, subjectID, sample) {
			continue
		}
		seen[key] = true
		matched = append(matched, sample)
	}
	sort.Slice(matched, func(i, j int) bool { return matched[i].CreatedAt < matched[j].CreatedAt })
	if len(matched) > driftWindowSize {
		matched = matched[len(matched)-driftWindowSize:]
	}
	return matched
}

func subjectFired(kind, subjectID string, sample model.DriftSample) bool {
	switch kind {
	case "check":
		return sample.CheckID == subjectID || contains(sample.CoActiveCheckIDs, subjectID)
	case "rule":
		return sample.RuleID == subjectID || contains(sample.CoActiveRuleIDs, subjectID)
	case "permission":
		return sample.StandingPermissionID == subjectID
	default:
		return sample.LessonID == subjectID || contains(sample.CoActiveLessonIDs, subjectID)
	}
}

func sampleHasKind(kind string, sample model.DriftSample) bool {
	switch kind {
	case "check":
		return sample.CheckID != "" || len(sample.CoActiveCheckIDs) > 0
	case "rule":
		return sample.RuleID != "" || len(sample.CoActiveRuleIDs) > 0
	case "permission":
		return sample.StandingPermissionID != ""
	default:
		return sample.LessonID != ""
	}
}

func meanHarm(samples []model.DriftSample) float64 {
	if len(samples) == 0 {
		return 0
	}
	sum := 0.0
	for _, sample := range samples {
		sum += sample.Harm
	}
	return sum / float64(len(samples))
}

// LeaveOneOutDrift returns marginal harm for active lessons, checks, and rules.
func (f *Factory) LeaveOneOutDrift(domainID string) ([]model.DriftAttribution, error) {
	if strings.TrimSpace(domainID) == "" {
		return nil, f.refuse("Pause", "domain_id is required")
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return nil, err
	}
	cfg, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return nil, err
	}
	all := f.loadDriftSamples()
	var out []model.DriftAttribution
	for _, lessonID := range cfg.ActiveLessonIDs {
		samples := filterRecentDriftSamples(all, domainID, lessonID, "", "", "")
		without := samplesWithoutSubjectFrom(all, domainID, "lesson", lessonID)
		out = append(out, model.DriftAttribution{
			DomainID: domainID, SubjectKind: "lesson", SubjectID: lessonID, Samples: len(samples),
			RawHarm: meanHarm(samples), MarginalHarm: leaveOneOutHarmFrom(all, domainID, "lesson", lessonID, samples),
			WithoutHarm: meanHarm(without), CoActiveIDs: coActiveUnion("lesson", samples), HMax: d.HMax,
		})
	}
	for _, raw := range d.Checks {
		id := checksID(raw)
		if id == "" {
			continue
		}
		samples := filterRecentDriftSamples(all, domainID, "", "", id, "")
		without := samplesWithoutSubjectFrom(all, domainID, "check", id)
		out = append(out, model.DriftAttribution{
			DomainID: domainID, SubjectKind: "check", SubjectID: id, Samples: len(samples),
			RawHarm: meanHarm(samples), MarginalHarm: leaveOneOutHarmFrom(all, domainID, "check", id, samples),
			WithoutHarm: meanHarm(without), CoActiveIDs: coActiveUnion("check", samples), HMax: d.HMax,
		})
	}
	for i, rule := range d.OfflineRules {
		id := strings.TrimSpace(fmt.Sprint(rule["id"]))
		if id == "" || id == "<nil>" {
			id = strings.TrimSpace(fmt.Sprint(rule["name"]))
		}
		if id == "" || id == "<nil>" {
			id = fmt.Sprintf("rule-%d", i)
		}
		samples := filterRecentDriftSamples(all, domainID, "", "", "", id)
		without := samplesWithoutSubjectFrom(all, domainID, "rule", id)
		out = append(out, model.DriftAttribution{
			DomainID: domainID, SubjectKind: "rule", SubjectID: id, Samples: len(samples),
			RawHarm: meanHarm(samples), MarginalHarm: leaveOneOutHarmFrom(all, domainID, "rule", id, samples),
			WithoutHarm: meanHarm(without), CoActiveIDs: coActiveUnion("rule", samples), HMax: d.HMax,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].SubjectKind == out[j].SubjectKind {
			return out[i].SubjectID < out[j].SubjectID
		}
		return out[i].SubjectKind < out[j].SubjectKind
	})
	return out, nil
}

func coActiveUnion(kind string, samples []model.DriftSample) []string {
	seen := map[string]bool{}
	var out []string
	for _, sample := range samples {
		for _, id := range coActiveFor(kind, sample) {
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	sort.Strings(out)
	return out
}

func coActiveLessonCount(samples []model.DriftSample) int {
	max := 0
	for _, sample := range samples {
		n := len(sample.CoActiveLessonIDs)
		if n == 0 && sample.LessonID != "" {
			n = 1
		}
		if n > max {
			max = n
		}
	}
	return max
}

func checksID(raw map[string]any) string {
	if raw == nil {
		return ""
	}
	if id, _ := raw["id"].(string); strings.TrimSpace(id) != "" {
		return strings.TrimSpace(id)
	}
	if name, _ := raw["name"].(string); strings.TrimSpace(name) != "" {
		return strings.TrimSpace(name)
	}
	return ""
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
	f.ruleMu.Lock()
	defer f.ruleMu.Unlock()
	return f.pauseLessonAs(lessonID, circuitActor, reason)
}

// pauseLessonAs needs ruleMu.
func (f *Factory) pauseLessonAs(lessonID, actor, reason string) (map[string]any, error) {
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
	markPaused(&lesson, actor, reason)
	if err := f.Store.ActivateConfiguration(d, lesson, cfg); err != nil {
		return nil, err
	}
	flag := "a lesson it used was paused by the live harm circuit-breaker"
	if actor != circuitActor {
		flag = "a rule it followed was paused: " + reason
	}
	return f.flagPaused(lessonID, cfg.ID, flag, reason), nil
}

func markPaused(lesson *model.Lesson, actor, reason string) {
	if lesson.Evidence == nil {
		lesson.Evidence = map[string]any{}
	}
	lesson.Evidence["paused_by"], lesson.Evidence["pause_reason"] = actor, reason
}

// flagPaused flags open work that used a lesson that is now off.
func (f *Factory) flagPaused(lessonID, configurationID, flag, reason string) map[string]any {
	flaggedProps, flaggedActs := f.flagLessonWork(lessonID, flag)
	result := map[string]any{"configuration_id": configurationID, "flagged_proposals": flaggedProps, "flagged_actions": flaggedActs, "reason": reason}
	f.event("pause_lesson", result)
	return result
}

func (f *Factory) flagLessonWork(lessonID, reason string) ([]string, []string) {
	var flaggedProps, flaggedActs []string
	usages, err := f.Store.ListLessonUsage(lessonID)
	if err != nil {
		return flaggedProps, flaggedActs
	}
	for _, usage := range usages {
		switch usage.SubjectKind {
		case "proposal":
			prop, getErr := f.getProposal(usage.SubjectID)
			if getErr != nil {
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
		case "action":
			action, getErr := f.getAction(usage.SubjectID)
			if getErr != nil {
				continue
			}
			if action.State == model.ActionProposed || action.State == model.ActionAuthorized {
				action.Flagged = true
				action.FlagReason = reason
				if err := f.save("action", action.ID, action); err == nil {
					flaggedActs = append(flaggedActs, action.ID)
				}
			}
		}
	}
	return flaggedProps, flaggedActs
}

func (f *Factory) ListDriftMetrics(domainID string) ([]model.DriftMetric, error) {
	all, err := f.findDomain("drift_metric", domainID)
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
	all, err := f.findDomain("circuit_breaker", domainID)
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
	all, err := f.findDomain("owner_notification", domainID)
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
