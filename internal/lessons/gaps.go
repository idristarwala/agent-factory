package lessons

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/checks"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/learning"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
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
func (s *Service) MineGaps(domainID, window string) ([]model.Gap, error) {
	if _, err := s.Host.GetDomain(domainID); err != nil {
		return nil, err
	}
	dur, label := parseMineWindow(window)
	cutoff := s.Clock().Now().Add(-dur)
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

	decisions, _ := s.Host.ListKind("decision")
	for _, raw := range decisions {
		dec, err := decode[model.Decision](raw)
		if err != nil {
			continue
		}
		c, err := s.Host.GetCase(dec.CaseID)
		if err != nil || c.DomainID != domainID || s.Host.ReadTheWeb(c) || !inMineWindow(dec.DecidedAt, cutoff) {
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

	props, _ := s.Host.ListKind("proposal")
	for _, raw := range props {
		prop, err := decode[model.Proposal](raw)
		if err != nil {
			continue
		}
		c, err := s.Host.GetCase(prop.CaseID)
		if err != nil || c.DomainID != domainID || s.Host.ReadTheWeb(c) || !inMineWindow(prop.CreatedAt, cutoff) {
			continue
		}
		for _, check := range prop.CheckResults {
			if check.Finding != model.CheckFailed {
				continue
			}
			add("check_failure", check.CheckName, c.ID, "passed", map[string]any{"check": check.CheckName, "detail": check.Detail})
		}
		if c.SnapshotID != "" {
			facts, _ := s.Host.SnapshotFacts(c.SnapshotID)
			for _, fact := range facts {
				if fact.Status == model.EvidenceUnknown || fact.Status == model.EvidenceFailed {
					add("evidence_gap", fact.Name+":"+string(fact.Status), c.ID, "unknown", map[string]any{"source": fact.Name, "status": fact.Status})
				}
			}
		}
	}

	shadows, _ := s.ListShadowRecords(domainID)
	for _, rec := range shadows {
		if !rec.Compared || rec.Agreement || !inMineWindow(first(rec.ComparedAt, rec.CreatedAt), cutoff) {
			continue
		}
		c, err := s.Host.GetCase(rec.CaseID)
		if err != nil || c.DomainID != domainID || s.Host.ReadTheWeb(c) {
			continue
		}
		add("shadow_disagreement", "shadow", rec.CaseID, "disagree", map[string]any{"shadow_id": rec.ID})
	}

	existing, _ := s.ListGaps(domainID)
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
			if err := s.Host.Save("gap", prev.ID, prev); err != nil {
				return nil, err
			}
			gaps = append(gaps, prev)
			continue
		}
		gap := model.Gap{
			ID: ids.New("gap"), DomainID: domainID, ExampleCaseIDs: b.cases,
			SuspectedMissing: learning.ClassifyGap(b.signals), CreatedAt: s.Clock().NowISO(),
			Kind: b.kind, ClusterKey: b.key, Window: label, Signals: uniqueGapStrings(b.signals),
			Status: "open", Detail: b.detail,
		}
		if err := s.Host.Save("gap", gap.ID, gap); err != nil {
			return nil, err
		}
		gaps = append(gaps, gap)
	}
	s.Host.Event("mine_gaps", map[string]any{"domain_id": domainID, "window": label, "gaps": len(gaps)})
	return gaps, nil
}

func (s *Service) MineAllDomains(window string) ([]model.Gap, error) {
	domains, err := s.Host.ListDomains()
	if err != nil {
		return nil, err
	}
	var all []model.Gap
	for _, d := range domains {
		gaps, err := s.MineGaps(d.ID, window)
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

func (s *Service) ListGaps(domainID string) ([]model.Gap, error) {
	all, err := s.Host.ListKind("gap")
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

func (s *Service) GetGap(id string) (model.Gap, error) {
	raw, err := s.Store().Get("gap", id)
	if err != nil {
		return model.Gap{}, err
	}
	if raw == nil {
		return model.Gap{}, s.Host.Refuse("Diagnose", "unknown gap")
	}
	return decode[model.Gap](raw)
}

// DraftFromGap asks the steward to draft a captured lesson or a declarative check.
func (s *Service) DraftFromGap(gapID, actorID, draftKind string) (map[string]any, error) {
	gap, err := s.GetGap(gapID)
	if err != nil {
		return nil, err
	}
	d, err := s.Host.GetDomain(gap.DomainID)
	if err != nil {
		return nil, err
	}
	if actorID != "" && actorID != "local" {
		person, err := s.Host.Person(actorID)
		if err != nil {
			return nil, err
		}
		if !hasAuthority(person, d, "decide") && !hasAuthority(person, d, "policy") {
			return nil, s.Host.Refuse("Diagnose", "drafting from a gap needs decide or policy authority")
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
		return nil, s.Host.Refuse("Diagnose", "draft kind must be lesson or check")
	}
	statement, check := s.StewardDraft(gap, d, kind)
	if kind == "lesson" {
		if learning.AsksToWidenPower(statement) {
			return nil, s.Host.Refuse("Diagnose", "a drafted lesson cannot widen access or skip safeguards")
		}
		lesson, err := s.CaptureLesson(gap.DomainID, statement, "owner", "", map[string]any{"kind": "all"}, "")
		if err != nil {
			return nil, err
		}
		lesson.Provenance, lesson.Source = "steward", model.RuleDiscovered
		if len(gap.ExampleCaseIDs) > 0 {
			lesson.OriginCaseID = gap.ExampleCaseIDs[0]
			lesson.DiscoveryCaseIDs = append([]string{}, gap.ExampleCaseIDs...)
		}
		if err := s.Host.Save("lesson", lesson.ID, lesson); err != nil {
			return nil, err
		}
		gap.DraftKind = "lesson"
		gap.DraftLessonID = lesson.ID
		gap.Status = "drafted"
		_ = s.Host.Save("gap", gap.ID, gap)
		s.Host.Event("gap_draft", map[string]any{"gap_id": gap.ID, "kind": "lesson", "lesson_id": lesson.ID})
		return map[string]any{"gap": gap, "lesson": lesson, "kind": "lesson"}, nil
	}
	if check == nil {
		check = fallbackGapCheck(gap)
	}
	if _, err := checks.Parse(check); err != nil {
		return nil, s.Host.Refuse("Diagnose", "drafted check is invalid: "+err.Error())
	}
	draft := model.CheckDraft{
		ID: ids.New("chkd"), DomainID: gap.DomainID, GapID: gap.ID, Check: check,
		State: "captured", Provenance: "steward", CreatedAt: s.Clock().NowISO(),
	}
	if err := s.Host.Save("check_draft", draft.ID, draft); err != nil {
		return nil, err
	}
	gap.DraftKind = "check"
	gap.DraftCheckID = draft.ID
	gap.Status = "drafted"
	_ = s.Host.Save("gap", gap.ID, gap)
	s.Host.Event("gap_draft", map[string]any{"gap_id": gap.ID, "kind": "check", "check_draft_id": draft.ID})
	return map[string]any{"gap": gap, "check_draft": draft, "kind": "check"}, nil
}

func (s *Service) StewardDraft(gap model.Gap, d model.Domain, kind string) (string, map[string]any) {
	fallbackLesson := fmt.Sprintf("When cases match gap %s, hold the answer for a person until the missing piece is supplied: %s", gap.ClusterKey, gap.SuspectedMissing)
	fallbackCheck := fallbackGapCheck(gap)
	steward := s.Host.ProviderFor(providers.RoleSteward)
	if steward == nil {
		if kind == "check" {
			return "", fallbackCheck
		}
		return fallbackLesson, nil
	}
	resp, err := steward.Complete(obs.WithDomain(s.Host.CallContext(""), d.ID), providers.Request{
		Purpose: "diagnose", Instructions: s.Host.WithRolePrompt(d.ID, "steward", "Draft either a lesson statement or a declarative check from this gap. Do not widen authority."),
		Snapshot: map[string]any{"gap": gap, "domain_id": d.ID, "kind": kind, "goal": d.Goal},
	})
	s.Host.Event("model_call", map[string]any{"role": "steward", "purpose": "diagnose", "gap_id": gap.ID})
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
func (s *Service) ConfirmCheckDraft(draftID, actorID string) (model.Configuration, error) {
	raw, err := s.Store().Get("check_draft", draftID)
	if err != nil {
		return model.Configuration{}, err
	}
	if raw == nil {
		return model.Configuration{}, s.Host.Refuse("Diagnose", "unknown check draft")
	}
	draft, err := decode[model.CheckDraft](raw)
	if err != nil {
		return model.Configuration{}, err
	}
	if _, err := s.Host.RequirePolicyActor(actorID, "ConfirmCheckDraft"); err != nil {
		return model.Configuration{}, err
	}
	d, err := s.Host.GetDomain(draft.DomainID)
	if err != nil {
		return model.Configuration{}, err
	}
	current, err := s.Host.GetConfig(d.CurrentConfigurationID)
	if err != nil {
		return model.Configuration{}, err
	}
	if draft.State == "confirmed" {
		return current, nil
	}
	if _, err := checks.Parse(draft.Check); err != nil {
		return model.Configuration{}, s.Host.Refuse("Diagnose", "check draft is invalid: "+err.Error())
	}
	report, err := s.BacktestCheckDraft(draft.ID)
	if err != nil {
		return model.Configuration{}, err
	}
	draft.Backtest = &report
	d.Checks = append(append([]map[string]any{}, d.Checks...), draft.Check)
	cfg := s.Host.NewConfiguration(d, &current, current.ActiveLessonIDs)
	d.CurrentConfigurationID = cfg.ID
	if err := s.Host.Save("domain", d.ID, d); err != nil {
		return model.Configuration{}, err
	}
	if err := s.Host.Save("configuration", cfg.ID, cfg); err != nil {
		return model.Configuration{}, err
	}
	draft.State = "confirmed"
	draft.ConfirmedBy = actorID
	if err := s.Host.Save("check_draft", draft.ID, draft); err != nil {
		return model.Configuration{}, err
	}
	s.Host.Event("confirm_check_draft", map[string]any{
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

func (s *Service) ListCheckDrafts(domainID string) ([]model.CheckDraft, error) {
	all, err := s.Host.ListKind("check_draft")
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
