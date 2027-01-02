package engine

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/idristarwala/agent-factory/internal/economics"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

// PatternReviewView is the operator-facing pattern record.
type PatternReviewView struct {
	ID               string                      `json:"id"`
	DomainID         string                      `json:"domain_id"`
	FindingID        string                      `json:"finding_id,omitempty"`
	Statement        string                      `json:"statement"`
	Slice            string                      `json:"slice,omitempty"`
	Mechanism        string                      `json:"mechanism,omitempty"`
	Status           string                      `json:"status"`
	Verdict          string                      `json:"verdict,omitempty"`
	ValidationStatus string                      `json:"validation_status,omitempty"`
	External         bool                        `json:"external"`
	Untrusted        bool                        `json:"untrusted"`
	Confidence       float64                     `json:"confidence"`
	Reason           string                      `json:"reason,omitempty"`
	EventOver        bool                        `json:"event_over,omitempty"`
	RawP             float64                     `json:"raw_p"`
	AdjustedP        float64                     `json:"adjusted_p"`
	Holdout          map[string]any              `json:"holdout,omitempty"`
	Match            any                         `json:"match,omitempty"`
	Harm             any                         `json:"harm,omitempty"`
	Claimed          model.FindingStatistics     `json:"claimed_statistics,omitempty"`
	Verified         map[string]any              `json:"verified_statistics,omitempty"`
	Supporting       []model.FindingEvidence     `json:"supporting,omitempty"`
	Contradicting    []model.FindingEvidence     `json:"contradicting,omitempty"`
	Hypotheses       []DiscoveryHypothesis       `json:"hypotheses,omitempty"`
	Monitor          *model.PatternMonitorRecord `json:"monitor,omitempty"`
	Alerts           []model.PatternAlert        `json:"alerts,omitempty"`
	Audit            []model.PatternReviewAction `json:"audit,omitempty"`
	LessonID         string                      `json:"lesson_id,omitempty"`
	Summary          string                      `json:"summary,omitempty"`
	Scope            map[string]any              `json:"scope,omitempty"`
	Measure          string                      `json:"measure,omitempty"`
	Onset            string                      `json:"onset,omitempty"`
	Impact           *economics.Impact           `json:"impact,omitempty"`
	InvestigationID  string                      `json:"investigation_id,omitempty"`
	CreatedAt        string                      `json:"created_at"`
	UpdatedAt        string                      `json:"updated_at,omitempty"`
}

// ListPatternReviews returns discovered and submitted patterns for the review page.
func (f *Factory) ListPatternReviews(domainID, status, since string, minConfidence float64) ([]PatternReviewView, error) {
	findings, err := f.ListFindings(domainID, "")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []PatternReviewView
	for _, finding := range findings {
		view, err := f.patternReviewFromFinding(finding)
		if err != nil {
			continue
		}
		if status != "" && view.Status != status && view.ValidationStatus != status {
			continue
		}
		if since != "" && view.CreatedAt < since {
			continue
		}
		if minConfidence > 0 && view.Confidence < minConfidence {
			continue
		}
		out = append(out, view)
		if finding.PatternID != "" {
			seen[finding.PatternID] = true
		}
	}
	rows, err := f.listKind("pattern")
	if err != nil {
		return nil, err
	}
	for _, raw := range rows {
		pattern, err := decode[PatternValidation](raw)
		if err != nil || pattern.ID == "" || seen[pattern.ID] {
			continue
		}
		if domainID != "" && pattern.DomainID != domainID {
			continue
		}
		view := f.patternReviewFromValidation(pattern)
		if status != "" && view.Status != status && view.ValidationStatus != status {
			continue
		}
		if since != "" && view.CreatedAt < since {
			continue
		}
		if minConfidence > 0 && view.Confidence < minConfidence {
			continue
		}
		out = append(out, view)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt > out[j].CreatedAt })
	return out, nil
}

// GetPatternReview loads one pattern or finding with evidence, stats, and audit.
func (f *Factory) GetPatternReview(id string) (PatternReviewView, error) {
	if finding, err := f.GetFinding(id); err == nil && finding.ID != "" {
		return f.patternReviewFromFinding(finding)
	}
	pattern, err := f.GetPattern(id)
	if err != nil {
		return PatternReviewView{}, err
	}
	return f.patternReviewFromValidation(pattern), nil
}

// ReviewPattern applies an authorized governance action and records the actor.
func (f *Factory) ReviewPattern(id, actorID, action, reason, note string) (PatternReviewView, error) {
	action = strings.TrimSpace(strings.ToLower(action))
	view, err := f.GetPatternReview(id)
	if err != nil {
		return PatternReviewView{}, err
	}
	d, err := f.getDomain(view.DomainID)
	if err != nil {
		return PatternReviewView{}, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return PatternReviewView{}, f.refuse("PatternReview", "unknown actor")
	}
	switch action {
	case "approve", "reject", "annotate", "investigate", "pause", "withdraw":
	default:
		return PatternReviewView{}, f.refuse("PatternReview", "action must be approve, reject, annotate, investigate, pause, or withdraw")
	}
	if action != "annotate" && !hasAuthority(person, d, "decide") && !hasAuthority(person, d, "policy") && !contains(person.Authorities, "owner") {
		return PatternReviewView{}, f.refuse("PatternReview", "review needs decide or policy authority")
	}
	if (action == "reject" || action == "withdraw") && strings.TrimSpace(reason) == "" {
		return PatternReviewView{}, f.refuse("PatternReview", "a reason is required")
	}

	finding, findingErr := f.findingForReview(view)
	switch action {
	case "approve":
		if view.ValidationStatus != "supports" && view.Status != model.FindingValidated && view.Status != model.FindingApproved {
			return PatternReviewView{}, f.refuse("PatternReview", "only a validated pattern can be approved")
		}
		lesson, capErr := f.CaptureLesson(view.DomainID, view.Statement, actorID, view.FindingID, patternApprovalScope(d, view.Slice), model.LessonJudgment)
		if capErr != nil {
			return PatternReviewView{}, capErr
		}
		lesson.UntrustedSource = view.Untrusted
		lesson.Provenance = "pattern_review"
		lesson.Source, lesson.SourceFindingID = model.RuleDiscovered, view.ID
		_ = f.save("lesson", lesson.ID, lesson)
		if findingErr == nil {
			finding.LessonID = lesson.ID
			finding.Status = model.FindingApproved
			finding.UpdatedAt = f.Clock.NowISO()
			_ = f.save("finding", finding.ID, finding)
		}
		_ = f.ensurePatternMonitor(view, lesson.ID)
	case "reject":
		if findingErr == nil {
			finding.Status = model.FindingRejected
			finding.UpdatedAt = f.Clock.NowISO()
			_ = f.save("finding", finding.ID, finding)
		}
	case "investigate":
		_, _ = f.StartInvestigation(InvestigationRequest{DomainID: view.DomainID, Question: first(note, view.Statement), Wait: false})
		if findingErr == nil {
			finding.Status = model.FindingInvestigate
			finding.UpdatedAt = f.Clock.NowISO()
			_ = f.save("finding", finding.ID, finding)
		}
	case "pause":
		for _, lesson := range f.patternLessons(view) {
			if lesson.State != model.LessonActive {
				continue
			}
			if _, err := f.PauseLesson(lesson.ID, actorID); err != nil {
				return PatternReviewView{}, err
			}
		}
		if findingErr == nil {
			finding.Status = model.FindingPaused
			finding.UpdatedAt = f.Clock.NowISO()
			_ = f.save("finding", finding.ID, finding)
		}
	case "withdraw":
		for _, lesson := range f.patternLessons(view) {
			if lesson.State == model.LessonClosed {
				continue
			}
			if _, err := f.WithdrawLesson(lesson.ID, actorID); err != nil {
				return PatternReviewView{}, err
			}
		}
		if findingErr == nil {
			finding.Status = model.FindingWithdrawn
			finding.UpdatedAt = f.Clock.NowISO()
			_ = f.save("finding", finding.ID, finding)
		}
	}
	_ = f.appendPatternAudit(view.ID, view.FindingID, action, actorID, reason, note)
	f.event("pattern_review", map[string]any{"id": view.ID, "action": action, "actor_id": actorID, "reason": reason})
	return f.GetPatternReview(id)
}

func (f *Factory) findingForReview(view PatternReviewView) (model.FindingSubmission, error) {
	if view.FindingID != "" {
		return f.GetFinding(view.FindingID)
	}
	if finding, err := f.GetFinding(view.ID); err == nil {
		return finding, nil
	}
	return f.GetFinding(patternFindingID(view.ID))
}

func (f *Factory) patternReviewFromFinding(finding model.FindingSubmission) (PatternReviewView, error) {
	view := PatternReviewView{
		ID: finding.ID, DomainID: finding.DomainID, FindingID: finding.ID,
		Statement: finding.Statement, Slice: finding.Slice, Mechanism: finding.Mechanism,
		Status: finding.Status, Verdict: finding.ValidationStatus, ValidationStatus: finding.ValidationStatus,
		External: finding.External, Untrusted: finding.UntrustedSource, Confidence: finding.Confidence,
		Claimed: finding.ClaimedStatistics, Verified: finding.VerifiedStatistics,
		Supporting: finding.Supporting, Contradicting: finding.Contradicting,
		LessonID: finding.LessonID, CreatedAt: finding.CreatedAt, UpdatedAt: finding.UpdatedAt,
	}
	if finding.PatternID != "" {
		if pattern, err := f.GetPattern(finding.PatternID); err == nil {
			view.RawP = pattern.RawP
			view.AdjustedP = pattern.AdjustedP
			view.Holdout = pattern.Holdout
			view.Reason, view.EventOver = pattern.Reason, pattern.EventOver
			view.Match = pattern.Match
			view.Harm = pattern.Harm
			view.addPlainFacts(pattern)
			if pattern.DiscoveryRunID != "" {
				if run, err := f.getDiscoveryRun(pattern.DiscoveryRunID); err == nil {
					view.Hypotheses = run.Hypotheses
				}
			}
		}
	}
	view.Monitor = f.monitorFor(finding.PatternID, finding.ID)
	view.Alerts = f.alertsFor(finding.PatternID, finding.ID)
	view.Audit = f.auditFor(finding.ID)
	return view, nil
}

func (f *Factory) patternReviewFromValidation(pattern PatternValidation) PatternReviewView {
	view := PatternReviewView{
		ID: pattern.ID, DomainID: pattern.DomainID, Statement: pattern.Statement, Slice: pattern.Slice, Mechanism: pattern.Mechanism,
		Status: pattern.Verdict, Verdict: pattern.Verdict, ValidationStatus: pattern.Verdict, Confidence: 1 - pattern.AdjustedP,
		RawP: pattern.RawP, AdjustedP: pattern.AdjustedP, Holdout: pattern.Holdout, Match: pattern.Match, Harm: pattern.Harm,
		Reason: pattern.Reason, EventOver: pattern.EventOver, CreatedAt: pattern.CreatedAt,
	}
	view.addPlainFacts(pattern)
	if view.Confidence < 0 {
		view.Confidence = 0
	}
	if pattern.DiscoveryRunID != "" {
		if run, err := f.getDiscoveryRun(pattern.DiscoveryRunID); err == nil {
			view.Hypotheses = run.Hypotheses
		}
	}
	view.Monitor = f.monitorFor(pattern.ID, "")
	view.Alerts = f.alertsFor(pattern.ID, "")
	view.Audit = f.auditFor(pattern.ID)
	if linked := f.patternLessons(view); len(linked) > 0 {
		view.LessonID = linked[0].ID
	}
	return view
}

func (v *PatternReviewView) addPlainFacts(pattern PatternValidation) {
	v.Summary, v.Scope, v.Measure, v.Onset, v.Impact = pattern.Summary, pattern.Scope, pattern.Measure, pattern.Onset, pattern.Impact
	v.Mechanism = first(v.Mechanism, pattern.Mechanism)
	if strings.HasPrefix(pattern.DiscoveryRunID, "inv") {
		v.InvestigationID = pattern.DiscoveryRunID
	}
}

// RankPatternsByImpact puts what matters most in money first. Findings nobody can
// value come before those that are known to be worth little.
func RankPatternsByImpact(rows []PatternReviewView) {
	sort.SliceStable(rows, func(i, j int) bool { return economics.Compare(rows[i].Impact, rows[j].Impact) < 0 })
}

// patternLessons are the lessons captured from a pattern, the one in use first
// and then the newest. A pattern approved twice has two, and stopping the
// pattern has to stop both.
func (f *Factory) patternLessons(view PatternReviewView) []model.Lesson {
	linked := map[string]bool{view.LessonID: view.LessonID != ""}
	if view.Monitor != nil && view.Monitor.LessonID != "" {
		linked[view.Monitor.LessonID] = true
	}
	rows, _ := f.findDomain("lesson", view.DomainID)
	var out []model.Lesson
	for _, raw := range rows {
		lesson, err := decode[model.Lesson](raw)
		if err != nil || lesson.ID == "" {
			continue
		}
		if linked[lesson.ID] || lesson.SourceFindingID != "" && lesson.SourceFindingID == view.ID {
			out = append(out, lesson)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if a, b := out[i].State == model.LessonActive, out[j].State == model.LessonActive; a != b {
			return a
		}
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (f *Factory) appendPatternAudit(patternID, findingID, action, actorID, reason, note string) error {
	rec := model.PatternReviewAction{
		ID: ids.New("pra"), PatternID: patternID, FindingID: findingID, Action: action,
		ActorID: actorID, Reason: reason, Note: note, CreatedAt: f.Clock.NowISO(),
	}
	return f.save("pattern_audit", rec.ID, rec)
}

func (f *Factory) auditFor(id string) []model.PatternReviewAction {
	rows, _ := f.listKind("pattern_audit")
	var out []model.PatternReviewAction
	for _, raw := range rows {
		item, err := decode[model.PatternReviewAction](raw)
		if err != nil {
			continue
		}
		if item.PatternID == id || item.FindingID == id {
			out = append(out, item)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out
}

func (f *Factory) monitorFor(patternID, findingID string) *model.PatternMonitorRecord {
	rows, _ := f.listKind("pattern_monitor")
	for _, raw := range rows {
		item, err := decode[model.PatternMonitorRecord](raw)
		if err != nil {
			continue
		}
		if (patternID != "" && item.PatternID == patternID) || (findingID != "" && item.FindingID == findingID) {
			cp := item
			return &cp
		}
	}
	return nil
}

func (f *Factory) alertsFor(patternID, findingID string) []model.PatternAlert {
	rows, _ := f.listKind("pattern_alert")
	var out []model.PatternAlert
	for _, raw := range rows {
		item, err := decode[model.PatternAlert](raw)
		if err != nil {
			continue
		}
		if (patternID != "" && item.PatternID == patternID) || (findingID != "" && item.FindingID == findingID) {
			out = append(out, item)
		}
	}
	return out
}

func (f *Factory) ListPatternAlerts(domainID string) ([]model.PatternAlert, error) {
	rows, err := f.listKind("pattern_alert")
	if err != nil {
		return nil, err
	}
	out := make([]model.PatternAlert, 0, len(rows))
	for _, raw := range rows {
		item, err := decode[model.PatternAlert](raw)
		if err != nil {
			continue
		}
		if domainID != "" && item.DomainID != domainID {
			continue
		}
		out = append(out, item)
	}
	return out, nil
}

func (f *Factory) AckPatternAlert(id, actorID string) (model.PatternAlert, error) {
	raw, err := f.Store.Get("pattern_alert", id)
	if err != nil {
		return model.PatternAlert{}, err
	}
	if raw == nil {
		return model.PatternAlert{}, f.refuse("PatternAlert", "unknown alert")
	}
	alert, err := decode[model.PatternAlert](raw)
	if err != nil {
		return model.PatternAlert{}, err
	}
	alert.Acknowledged = true
	alert.AcknowledgedBy = actorID
	if err := f.save("pattern_alert", alert.ID, alert); err != nil {
		return alert, err
	}
	f.event("pattern_alert_acked", map[string]any{"id": alert.ID, "actor_id": actorID})
	return alert, nil
}

// sliceText writes a slice so that patternApprovalScope can read it back.
func sliceText(slice map[string]any) string {
	if len(slice) == 0 {
		return ""
	}
	raw, err := json.Marshal(slice)
	if err != nil {
		return ""
	}
	return string(raw)
}

func patternApprovalScope(d model.Domain, slice string) map[string]any {
	slice = strings.TrimSpace(slice)
	if slice == "" {
		return map[string]any{"kind": "all"}
	}
	var obj map[string]any
	if strings.HasPrefix(slice, "{") && json.Unmarshal([]byte(slice), &obj) == nil && len(obj) > 0 {
		parts := make([]any, 0, len(obj))
		keys := make([]string, 0, len(obj))
		for key := range obj {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		for _, key := range keys {
			parts = append(parts, map[string]any{"kind": "field", "field": key, "equals": obj[key]})
		}
		if len(parts) == 1 {
			return parts[0].(map[string]any)
		}
		return map[string]any{"all": parts}
	}
	for _, sep := range []string{"=", ":"} {
		if key, value, ok := strings.Cut(slice, sep); ok && strings.TrimSpace(key) != "" && strings.TrimSpace(value) != "" {
			return map[string]any{"kind": "field", "field": strings.TrimSpace(key), "equals": strings.TrimSpace(value)}
		}
	}
	field := strings.TrimSpace(d.Discovery.SliceKey)
	if field == "" {
		field = "slice"
	}
	return map[string]any{"kind": "field", "field": field, "equals": slice}
}
