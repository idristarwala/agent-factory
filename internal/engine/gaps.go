package engine

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
)

const defaultMineWindow = 24 * time.Hour

type gapBucket struct {
	kind    string
	key     string
	cases   []string
	signals []string
	detail  map[string]any
}

// MineGaps clusters repeated live failures into persisted Gap records.
func (f *Factory) MineGaps(domainID, window string) ([]model.Gap, error) {
	if _, err := f.getDomain(domainID); err != nil {
		return nil, err
	}
	dur, label := parseMineWindow(window)
	cutoff := f.Clock.Now().Add(-dur)
	buckets := map[string]*gapBucket{}
	add := func(kind, key, caseID, signal string, detail map[string]any) {
		if caseID == "" || key == "" {
			return
		}
		id := kind + ":" + key
		b := buckets[id]
		if b == nil {
			b = &gapBucket{kind: kind, key: key, detail: detail}
			buckets[id] = b
		}
		if !contains(b.cases, caseID) {
			b.cases = append(b.cases, caseID)
		}
		if signal != "" {
			b.signals = append(b.signals, signal)
		}
	}

	decisions, _ := f.listKind("decision")
	for _, raw := range decisions {
		dec, err := decode[model.Decision](raw)
		if err != nil {
			continue
		}
		c, err := f.getCase(dec.CaseID)
		if err != nil || c.DomainID != domainID || f.readTheWeb(c) || !inMineWindow(dec.DecidedAt, cutoff) {
			continue
		}
		if dec.Verdict == "reject" {
			add("rejected_proposal", "reject", c.ID, "repeat disagree", map[string]any{"verdict": "reject"})
		}
		for _, field := range dec.FieldDecisions {
			verdict := strings.ToLower(field.Verdict)
			if verdict == "corrected" || verdict == "correct" {
				add("field_correction", field.Field, c.ID, "repeat", map[string]any{"field": field.Field})
			}
		}
	}

	props, _ := f.listKind("proposal")
	for _, raw := range props {
		prop, err := decode[model.Proposal](raw)
		if err != nil {
			continue
		}
		c, err := f.getCase(prop.CaseID)
		if err != nil || c.DomainID != domainID || f.readTheWeb(c) || !inMineWindow(prop.CreatedAt, cutoff) {
			continue
		}
		for _, check := range prop.CheckResults {
			if check.Finding != model.CheckFailed {
				continue
			}
			add("check_failure", check.CheckName, c.ID, "passed", map[string]any{"check": check.CheckName, "detail": check.Detail})
		}
		if c.SnapshotID != "" {
			facts, _ := f.SnapshotFacts(c.SnapshotID)
			for _, fact := range facts {
				if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
					add("evidence_gap", fact.Name+":"+string(fact.Status), c.ID, "unknown", map[string]any{"source": fact.Name, "status": fact.Status})
				}
			}
		}
	}

	shadows, _ := f.ListShadowRecords(domainID)
	for _, rec := range shadows {
		if !rec.Compared || rec.Agreement || !inMineWindow(first(rec.ComparedAt, rec.CreatedAt), cutoff) {
			continue
		}
		c, err := f.getCase(rec.CaseID)
		if err != nil || c.DomainID != domainID || f.readTheWeb(c) {
			continue
		}
		add("shadow_disagreement", "shadow", rec.CaseID, "disagree", map[string]any{"shadow_id": rec.ID})
	}

	existing, _ := f.ListGaps(domainID)
	seen := map[string]model.Gap{}
	for _, gap := range existing {
		seen[gap.Kind+"|"+gap.ClusterKey] = gap
	}
	var gaps []model.Gap
	keys := make([]string, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		b := buckets[key]
		if len(b.cases) < 2 {
			continue
		}
		sort.Strings(b.cases)
		if prev, ok := seen[b.kind+"|"+b.key]; ok {
			prev.ExampleCaseIDs = b.cases
			prev.Signals = uniqueGapStrings(append(prev.Signals, b.signals...))
			prev.Window = label
			prev.Detail = b.detail
			if err := f.save("gap", prev.ID, prev); err != nil {
				return nil, err
			}
			gaps = append(gaps, prev)
			continue
		}
		gap := model.Gap{
			ID: ids.New("gap"), DomainID: domainID, ExampleCaseIDs: b.cases,
			SuspectedMissing: learning.ClassifyGap(b.signals), CreatedAt: f.Clock.NowISO(),
			Kind: b.kind, ClusterKey: b.key, Window: label, Signals: uniqueGapStrings(b.signals),
			Status: "open", Detail: b.detail,
		}
		if err := f.save("gap", gap.ID, gap); err != nil {
			return nil, err
		}
		gaps = append(gaps, gap)
	}
	f.event("mine_gaps", map[string]any{"domain_id": domainID, "window": label, "gaps": len(gaps)})
	return gaps, nil
}

func (f *Factory) MineAllDomains(window string) ([]model.Gap, error) {
	domains, err := f.ListDomains()
	if err != nil {
		return nil, err
	}
	var all []model.Gap
	for _, d := range domains {
		gaps, err := f.MineGaps(d.ID, window)
		if err != nil {
			return all, err
		}
		all = append(all, gaps...)
	}
	return all, nil
}

func parseMineWindow(window string) (time.Duration, string) {
	window = strings.TrimSpace(window)
	if window == "" {
		return defaultMineWindow, "24h"
	}
	if d, err := time.ParseDuration(window); err == nil && d > 0 {
		return d, window
	}
	return defaultMineWindow, "24h"
}

func inMineWindow(stamp string, cutoff time.Time) bool {
	if stamp == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		t, err = time.Parse(time.RFC3339, stamp)
	}
	if err != nil {
		return true
	}
	return !t.Before(cutoff)
}

func uniqueGapStrings(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, item := range in {
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func (f *Factory) ListGaps(domainID string) ([]model.Gap, error) {
	all, err := f.listKind("gap")
	if err != nil {
		return nil, err
	}
	out := make([]model.Gap, 0, len(all))
	for _, raw := range all {
		gap, err := decode[model.Gap](raw)
		if err != nil {
			continue
		}
		if domainID != "" && gap.DomainID != domainID {
			continue
		}
		out = append(out, gap)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt < out[j].CreatedAt })
	return out, nil
}

func (f *Factory) getGap(id string) (model.Gap, error) {
	raw, err := f.Store.Get("gap", id)
	if err != nil {
		return model.Gap{}, err
	}
	if raw == nil {
		return model.Gap{}, f.refuse("Diagnose", "unknown gap")
	}
	return decode[model.Gap](raw)
}

// DraftFromGap asks the steward to draft a captured lesson or a declarative check.
func (f *Factory) DraftFromGap(gapID, actorID, draftKind string) (map[string]any, error) {
	gap, err := f.getGap(gapID)
	if err != nil {
		return nil, err
	}
	d, err := f.getDomain(gap.DomainID)
	if err != nil {
		return nil, err
	}
	if actorID != "" && actorID != "local" {
		person, err := f.person(actorID)
		if err != nil {
			return nil, err
		}
		if !hasAuthority(person, d, "decide") && !hasAuthority(person, d, "policy") {
			return nil, f.refuse("Diagnose", "drafting from a gap needs decide or policy authority")
		}
	}
	kind := strings.ToLower(strings.TrimSpace(draftKind))
	if kind == "" {
		if gap.Kind == "check_failure" {
			kind = "check"
		} else {
			kind = "lesson"
		}
	}
	if kind != "lesson" && kind != "check" {
		return nil, f.refuse("Diagnose", "draft kind must be lesson or check")
	}
	statement, check := f.stewardDraft(gap, d, kind)
	if kind == "lesson" {
		if learning.AsksToWidenPower(statement) {
			return nil, f.refuse("Diagnose", "a drafted lesson cannot widen access or skip safeguards")
		}
		lesson, err := f.CaptureLesson(gap.DomainID, statement, "owner", "", map[string]any{"kind": "all"}, "")
		if err != nil {
			return nil, err
		}
		lesson.Provenance, lesson.Source = "steward", model.RuleDiscovered
		if len(gap.ExampleCaseIDs) > 0 {
			lesson.OriginCaseID = gap.ExampleCaseIDs[0]
			lesson.DiscoveryCaseIDs = append([]string{}, gap.ExampleCaseIDs...)
		}
		if err := f.save("lesson", lesson.ID, lesson); err != nil {
			return nil, err
		}
		gap.DraftKind = "lesson"
		gap.DraftLessonID = lesson.ID
		gap.Status = "drafted"
		_ = f.save("gap", gap.ID, gap)
		f.event("gap_draft", map[string]any{"gap_id": gap.ID, "kind": "lesson", "lesson_id": lesson.ID})
		return map[string]any{"gap": gap, "lesson": lesson, "kind": "lesson"}, nil
	}
	if check == nil {
		check = fallbackGapCheck(gap)
	}
	if _, err := checks.Parse(check); err != nil {
		return nil, f.refuse("Diagnose", "drafted check is invalid: "+err.Error())
	}
	draft := model.CheckDraft{
		ID: ids.New("chkd"), DomainID: gap.DomainID, GapID: gap.ID, Check: check,
		State: "captured", Provenance: "steward", CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save("check_draft", draft.ID, draft); err != nil {
		return nil, err
	}
	gap.DraftKind = "check"
	gap.DraftCheckID = draft.ID
	gap.Status = "drafted"
	_ = f.save("gap", gap.ID, gap)
	f.event("gap_draft", map[string]any{"gap_id": gap.ID, "kind": "check", "check_draft_id": draft.ID})
	return map[string]any{"gap": gap, "check_draft": draft, "kind": "check"}, nil
}

func (f *Factory) stewardDraft(gap model.Gap, d model.Domain, kind string) (string, map[string]any) {
	fallbackLesson := fmt.Sprintf("When cases match gap %s, hold the answer for a person until the missing piece is supplied: %s", gap.ClusterKey, gap.SuspectedMissing)
	fallbackCheck := fallbackGapCheck(gap)
	steward := f.ProviderFor(providers.RoleSteward)
	if steward == nil {
		if kind == "check" {
			return "", fallbackCheck
		}
		return fallbackLesson, nil
	}
	resp, err := steward.Complete(context.Background(), providers.Request{
		Purpose: "diagnose", Instructions: f.withRolePrompt(d.ID, "steward", "Draft either a lesson statement or a declarative check from this gap. Do not widen authority."),
		Snapshot: map[string]any{"gap": gap, "domain_id": d.ID, "kind": kind, "goal": d.Goal},
	})
	f.event("model_call", map[string]any{"role": "steward", "purpose": "diagnose", "gap_id": gap.ID})
	if err != nil || resp.Failed || resp.Parsed == nil {
		if kind == "check" {
			return "", fallbackCheck
		}
		return fallbackLesson, nil
	}
	if kind == "check" {
		if raw, ok := resp.Parsed["check"].(map[string]any); ok && len(raw) > 0 {
			if _, err := checks.Parse(raw); err == nil {
				return "", raw
			}
		}
		return "", fallbackCheck
	}
	if statement := strings.TrimSpace(fmt.Sprint(resp.Parsed["statement"])); statement != "" && statement != "<nil>" {
		return learning.ScrubPersonal(statement), nil
	}
	if statement := strings.TrimSpace(resp.Text); statement != "" {
		return learning.ScrubPersonal(statement), nil
	}
	return fallbackLesson, nil
}

// ConfirmCheckDraft merges a confirmed steward check into a new domain configuration.
func (f *Factory) ConfirmCheckDraft(draftID, actorID string) (model.Configuration, error) {
	raw, err := f.Store.Get("check_draft", draftID)
	if err != nil {
		return model.Configuration{}, err
	}
	if raw == nil {
		return model.Configuration{}, f.refuse("Diagnose", "unknown check draft")
	}
	draft, err := decode[model.CheckDraft](raw)
	if err != nil {
		return model.Configuration{}, err
	}
	if _, err := f.requirePolicyActor(actorID, "ConfirmCheckDraft"); err != nil {
		return model.Configuration{}, err
	}
	d, err := f.getDomain(draft.DomainID)
	if err != nil {
		return model.Configuration{}, err
	}
	current, err := f.getConfig(d.CurrentConfigurationID)
	if err != nil {
		return model.Configuration{}, err
	}
	if draft.State == "confirmed" {
		return current, nil
	}
	if _, err := checks.Parse(draft.Check); err != nil {
		return model.Configuration{}, f.refuse("Diagnose", "check draft is invalid: "+err.Error())
	}
	report, err := f.BacktestCheckDraft(draft.ID)
	if err != nil {
		return model.Configuration{}, err
	}
	draft.Backtest = &report
	d.Checks = append(append([]map[string]any{}, d.Checks...), draft.Check)
	cfg := f.newConfiguration(d, &current, current.ActiveLessonIDs)
	d.CurrentConfigurationID = cfg.ID
	if err := f.save("domain", d.ID, d); err != nil {
		return model.Configuration{}, err
	}
	if err := f.save("configuration", cfg.ID, cfg); err != nil {
		return model.Configuration{}, err
	}
	draft.State = "confirmed"
	draft.ConfirmedBy = actorID
	if err := f.save("check_draft", draft.ID, draft); err != nil {
		return model.Configuration{}, err
	}
	f.event("confirm_check_draft", map[string]any{
		"check_draft_id": draft.ID, "configuration_id": cfg.ID, "confirmed_by": actorID,
		"backtest_id": report.ID, "false_positive_rate": report.FalsePositiveRate,
		"precision": report.Precision, "recall": report.Recall, "cases": report.Cases,
	})
	return cfg, nil
}

func fallbackGapCheck(gap model.Gap) map[string]any {
	field := strings.TrimSpace(gap.ClusterKey)
	if gap.Kind == "evidence_gap" {
		field = strings.Split(field, ":")[0]
	}
	if field == "" || field == "reject" || field == "shadow" {
		field = "answer"
	}
	return map[string]any{
		"id": "gap_" + strings.ReplaceAll(strings.ReplaceAll(gap.ClusterKey, ":", "_"), " ", "_"), "action": "block",
		"message": first(gap.SuspectedMissing, "repeated failure needs a check"),
		"assert":  map[string]any{"field": field, "op": "present"},
	}
}

func (f *Factory) ListCheckDrafts(domainID string) ([]model.CheckDraft, error) {
	all, err := f.listKind("check_draft")
	if err != nil {
		return nil, err
	}
	out := make([]model.CheckDraft, 0, len(all))
	for _, raw := range all {
		draft, err := decode[model.CheckDraft](raw)
		if err != nil {
			continue
		}
		if domainID != "" && draft.DomainID != domainID {
			continue
		}
		out = append(out, draft)
	}
	return out, nil
}
