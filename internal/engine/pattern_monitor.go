package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (f *Factory) monitorPolicy(d model.Domain) model.PatternMonitorConfig {
	cfg := d.PatternMonitor
	if cfg.MinSamples <= 0 {
		cfg.MinSamples = 5
	}
	if cfg.WeakenWindows <= 0 {
		cfg.WeakenWindows = 1
	}
	if cfg.ExpireWindows <= 0 {
		cfg.ExpireWindows = 2
	}
	if cfg.Alpha <= 0 {
		cfg.Alpha = learning.DefaultAlpha
	}
	return cfg
}

func (f *Factory) ensurePatternMonitor(view PatternReviewView, lessonID string) error {
	if view.EventOver {
		// Nothing is left to watch. Normal new rows would only mark it as expired.
		return nil
	}
	rec := model.PatternMonitorRecord{
		ID: ids.New("pmon"), PatternID: first(view.ID, view.FindingID), FindingID: view.FindingID,
		DomainID: view.DomainID, LessonID: lessonID, State: model.PatternHealthy,
		BaselineP: view.AdjustedP, BaselineEffect: view.Confidence, BaselineSupport: len(view.Supporting),
		UpdatedAt: f.Clock.NowISO(),
	}
	if rec.BaselineSupport == 0 {
		rec.BaselineSupport = 1
	}
	return f.save("pattern_monitor", rec.ID, rec)
}

// MonitorConfirmedPatterns revalidates approved patterns on newly arrived data.
func (f *Factory) MonitorConfirmedPatterns() ([]model.PatternMonitorRecord, error) {
	if _, err := f.ExpireDeferredPauses(); err != nil {
		return nil, err
	}
	rows, err := f.listKind("pattern_monitor")
	if err != nil {
		return nil, err
	}
	var out []model.PatternMonitorRecord
	for _, raw := range rows {
		rec, err := decode[model.PatternMonitorRecord](raw)
		if err != nil || rec.ID == "" {
			continue
		}
		updated, monErr := f.revalidatePattern(rec)
		if monErr != nil {
			continue
		}
		out = append(out, updated)
	}
	_ = f.expirePatternLessons()
	return out, nil
}

func (f *Factory) revalidatePattern(rec model.PatternMonitorRecord) (model.PatternMonitorRecord, error) {
	d, err := f.getDomain(rec.DomainID)
	if err != nil {
		return rec, err
	}
	policy := f.monitorPolicy(d)
	support, effect, direction, residual, p := f.livePatternStats(rec)
	sample := model.PatternMonitorSample{
		At: f.Clock.NowISO(), Support: support, EffectSize: effect, Direction: direction,
		Residual: residual, PValue: p, BaselineP: rec.BaselineP, BaselineEffect: rec.BaselineEffect,
	}
	prev := rec.State
	switch {
	case support < policy.MinSamples:
		sample.State = model.PatternInsufficientData
		rec.State = model.PatternInsufficientData
	case p > policy.Alpha || (rec.BaselineEffect > 0 && effect < rec.BaselineEffect*0.5) || (direction == "reversed"):
		weakCount := 1
		for i := len(rec.History) - 1; i >= 0; i-- {
			if rec.History[i].State == model.PatternWeakening || rec.History[i].State == model.PatternExpired {
				weakCount++
				continue
			}
			break
		}
		if weakCount >= policy.ExpireWindows {
			sample.State = model.PatternExpired
			rec.State = model.PatternExpired
		} else {
			sample.State = model.PatternWeakening
			rec.State = model.PatternWeakening
		}
	default:
		sample.State = model.PatternHealthy
		rec.State = model.PatternHealthy
	}
	rec.History = append(rec.History, sample)
	if len(rec.History) > 50 {
		rec.History = rec.History[len(rec.History)-50:]
	}
	rec.UpdatedAt = sample.At
	if err := f.save("pattern_monitor", rec.ID, rec); err != nil {
		return rec, err
	}
	if rec.State == model.PatternHealthy && (prev == model.PatternWeakening || prev == model.PatternExpired) {
		_ = f.recordPatternAlert(rec, "recovery", prev, sample)
		rec.LastAlertKey = ""
		_ = f.save("pattern_monitor", rec.ID, rec)
	}
	if rec.State == model.PatternWeakening || rec.State == model.PatternExpired {
		key := rec.PatternID + ":" + rec.State
		if rec.LastAlertKey != key {
			_ = f.recordPatternAlert(rec, rec.State, prev, sample)
			rec.LastAlertKey = key
			_ = f.save("pattern_monitor", rec.ID, rec)
		}
		if rec.State == model.PatternExpired && policy.PauseOnExpire && rec.LessonID != "" {
			_, _ = f.pauseLessonAutomatic(rec.LessonID, "confirmed pattern expired")
		}
	}
	if finding, err := f.GetFinding(rec.FindingID); err == nil && finding.ID != "" {
		finding.MonitorState = rec.State
		finding.UpdatedAt = rec.UpdatedAt
		_ = f.save("finding", finding.ID, finding)
	}
	return rec, nil
}

func (f *Factory) livePatternStats(rec model.PatternMonitorRecord) (support int, effect float64, direction string, residual float64, p float64) {
	rows, _ := f.listKind("case")
	better, worse := 0, 0
	for _, raw := range rows {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != rec.DomainID {
			continue
		}
		support++
		truth, ok := f.groundTruth(c, AssessOptions{HeldOut: true, IncludeProposed: true})
		if !ok {
			continue
		}
		if c.Metadata != nil {
			if fmt.Sprint(c.Metadata["pattern_support"]) == "worse" {
				worse++
				continue
			}
			if fmt.Sprint(c.Metadata["pattern_support"]) == "better" {
				better++
				continue
			}
		}
		if truth != nil {
			better++
		}
	}
	if support == 0 {
		return 0, 0, "unknown", 0, 1
	}
	n := better + worse
	if n == 0 {
		n = support
		better = support
	}
	p = learning.BinomialTail(better, n)
	effect = float64(better) / float64(n)
	direction = "holds"
	if rec.BaselineEffect > 0 && effect+0.15 < rec.BaselineEffect {
		direction = "weakened"
	}
	if worse > better {
		direction = "reversed"
	}
	residual = rec.BaselineEffect - effect
	return support, effect, direction, residual, p
}

func (f *Factory) recordPatternAlert(rec model.PatternMonitorRecord, kind, prev string, sample model.PatternMonitorSample) error {
	alert := model.PatternAlert{
		ID: ids.New("pal"), PatternID: rec.PatternID, FindingID: rec.FindingID, DomainID: rec.DomainID,
		Kind: kind, State: rec.State,
		Title:     "Confirmed pattern " + rec.State,
		Body:      fmt.Sprintf("Pattern %s moved from %s to %s. Original p=%.4f effect=%.3f; current p=%.4f effect=%.3f support=%d.", rec.PatternID, first(prev, "healthy"), rec.State, rec.BaselineP, rec.BaselineEffect, sample.PValue, sample.EffectSize, sample.Support),
		Original:  map[string]any{"p_value": rec.BaselineP, "effect_size": rec.BaselineEffect, "support": rec.BaselineSupport},
		Current:   map[string]any{"p_value": sample.PValue, "effect_size": sample.EffectSize, "support": sample.Support, "direction": sample.Direction, "residual": sample.Residual},
		CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save("pattern_alert", alert.ID, alert); err != nil {
		return err
	}
	note := model.OwnerNotification{
		ID: ids.New("ntf"), DomainID: rec.DomainID, Kind: "pattern_" + kind,
		Title: alert.Title, Body: alert.Body, RefID: alert.ID,
		Payload:   map[string]any{"pattern_id": rec.PatternID, "state": rec.State, "original": alert.Original, "current": alert.Current},
		CreatedAt: alert.CreatedAt,
	}
	_ = f.save("owner_notification", note.ID, note)
	f.event("pattern_alert", map[string]any{"id": alert.ID, "pattern_id": rec.PatternID, "state": rec.State, "kind": kind})
	f.event("owner_notification", map[string]any{"id": note.ID, "kind": note.Kind, "pattern_id": rec.PatternID})
	if d, err := f.getDomain(rec.DomainID); err == nil {
		webhook := strings.TrimSpace(d.PatternMonitor.Webhook)
		if webhook == "" {
			webhook = strings.TrimSpace(d.ReviewOps.NotifyWebhook)
		}
		if webhook != "" {
			go f.postPatternWebhook(webhook, alert)
		}
	}
	return nil
}

func (f *Factory) postPatternWebhook(url string, alert model.PatternAlert) {
	body, _ := json.Marshal(alert)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		f.event("pattern_alert_webhook_failed", map[string]any{"id": alert.ID, "error": err.Error()})
		return
	}
	_ = resp.Body.Close()
}

func (f *Factory) expirePatternLessons() error {
	rows, err := f.listKind("pattern_monitor")
	if err != nil {
		return err
	}
	now := f.Clock.Now()
	for _, raw := range rows {
		rec, err := decode[model.PatternMonitorRecord](raw)
		if err != nil || rec.LessonID == "" {
			continue
		}
		d, err := f.getDomain(rec.DomainID)
		if err != nil {
			continue
		}
		ttl := d.PatternMonitor.LessonTTLSeconds
		if ttl <= 0 {
			continue
		}
		lesson, err := f.getLesson(rec.LessonID)
		if err != nil || lesson.State != model.LessonActive {
			continue
		}
		created, parseErr := time.Parse(time.RFC3339Nano, lesson.CreatedAt)
		if parseErr != nil {
			created, parseErr = time.Parse(time.RFC3339, lesson.CreatedAt)
		}
		if parseErr != nil {
			continue
		}
		if now.Sub(created) >= time.Duration(ttl)*time.Second {
			_, _ = f.pauseLessonAutomatic(lesson.ID, "pattern lesson expired")
			f.event("pattern_lesson_expired", map[string]any{"lesson_id": lesson.ID, "pattern_id": rec.PatternID})
		}
	}
	return nil
}

// ReactivatePatternLesson requires a fresh validation before a paused pattern can return.
func (f *Factory) ReactivatePatternLesson(findingID, actorID string) (model.FindingSubmission, error) {
	finding, err := f.GetFinding(findingID)
	if err != nil {
		return finding, err
	}
	validated, err := f.ValidatePattern(finding.DomainID, finding.Statement, finding.Slice, finding.DiscoveryRunID, nil, nil, nil)
	if err != nil {
		return finding, err
	}
	if validated.Verdict != "supports" {
		return finding, f.refuse("PatternMonitor", "reactivation requires fresh validation")
	}
	finding.PatternID = validated.ID
	finding.ValidationStatus = validated.Verdict
	finding.Status = model.FindingValidated
	finding.UpdatedAt = f.Clock.NowISO()
	_ = f.save("finding", finding.ID, finding)
	_ = f.appendPatternAudit(finding.ID, finding.ID, "revalidate", actorID, "fresh validation", "")
	return finding, nil
}
