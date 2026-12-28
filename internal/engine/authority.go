package engine

import (
	"fmt"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

func (f *Factory) requireOwnerOrPolicy(actorID, op string) error {
	person, err := f.person(actorID)
	if err != nil {
		return f.refuse(op, "unknown actor")
	}
	if contains(person.Authorities, "owner") || contains(person.Authorities, "policy") {
		return nil
	}
	return f.refuse(op, "owner or policy authority is required")
}

func (f *Factory) requireDecideAuthority(actorID, op string) error {
	person, err := f.person(actorID)
	if err != nil {
		return f.refuse(op, "unknown actor")
	}
	if contains(person.Authorities, "owner") || contains(person.Authorities, "policy") || contains(person.Authorities, "decide") || contains(person.Authorities, "expert") {
		return nil
	}
	return f.refuse(op, "decide authority is required")
}

func (f *Factory) GrantStanding(grantor, domainID, caseKind, action string, min, max int, amount float64, endsAt string, errorLimit float64) (model.StandingPermission, error) {
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.StandingPermission{}, err
	}
	person, err := f.person(grantor)
	if err != nil {
		return model.StandingPermission{}, err
	}
	if !hasAuthority(person, d, action) && !hasAuthority(person, d, "decide") {
		return model.StandingPermission{}, f.refuse("standing", "granted only by a person who holds that authority")
	}
	perm := model.StandingPermission{
		ID: ids.New("perm"), DomainID: domainID, GrantorID: grantor, CaseKind: caseKind, Action: action,
		ConfigurationMin: min, ConfigurationMax: max, MaxAmount: amount, EndsAt: endsAt, ErrorLimit: errorLimit,
		Active: true, CreatedAt: f.Clock.NowISO(),
	}
	if err := f.save("permission", perm.ID, perm); err != nil {
		return model.StandingPermission{}, err
	}
	f.event("standing_granted", map[string]any{"permission_id": perm.ID})
	return perm, nil
}

func (f *Factory) getPermission(id string) (model.StandingPermission, error) {
	raw, _ := f.Store.Get("permission", id)
	if raw == nil {
		return model.StandingPermission{}, errs.Refuse("unknown standing permission")
	}
	return decode[model.StandingPermission](raw)
}

func (f *Factory) matchingPermission(d model.Domain, c model.Case, action string) *model.StandingPermission {
	all, _ := f.Store.Find("permission", "domain_id", d.ID)
	for _, raw := range all {
		perm, err := decode[model.StandingPermission](raw)
		if err != nil {
			continue
		}
		if f.assertPermission(perm, d, c, action, 0) == nil {
			return &perm
		}
	}
	return nil
}

func (f *Factory) assertPermission(perm model.StandingPermission, d model.Domain, c model.Case, action string, amount float64) error {
	if perm.Withdrawn || !perm.Active {
		return fmt.Errorf("standing permission was withdrawn or stopped")
	}
	if perm.DomainID != d.ID {
		return fmt.Errorf("standing permission does not cover this domain")
	}
	if perm.CaseKind != c.Kind && perm.CaseKind != "*" {
		return fmt.Errorf("standing permission does not cover this kind of case")
	}
	if perm.Action != action && perm.Action != "*" {
		return fmt.Errorf("standing permission does not cover this action")
	}
	if perm.MaxAmount > 0 && amount > perm.MaxAmount {
		return fmt.Errorf("standing permission does not cover this amount")
	}
	if perm.EndsAt != "" && clock.After(f.Clock.NowISO(), perm.EndsAt) {
		return fmt.Errorf("standing permission expired")
	}
	if c.ConfigurationID != "" {
		cfg, err := f.getConfig(c.ConfigurationID)
		if err == nil && (cfg.Version < perm.ConfigurationMin || cfg.Version > perm.ConfigurationMax) {
			return fmt.Errorf("configuration left the standing permission range")
		}
	}
	return nil
}

func (f *Factory) RecordPermissionError(id string) (model.StandingPermission, error) {
	perm, err := f.getPermission(id)
	if err != nil {
		return perm, err
	}
	perm.Errors++
	if perm.Uses > 0 && float64(perm.Errors)/float64(perm.Uses) > perm.ErrorLimit {
		perm.Active = false
		perm.Narrowed = true
	}
	if err := f.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}

func (f *Factory) NoteUnfamiliarCase(id string) (model.StandingPermission, error) {
	perm, err := f.getPermission(id)
	if err != nil {
		return perm, err
	}
	perm.Active = false
	perm.Narrowed = true
	if err := f.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}

func (f *Factory) WithdrawStanding(id, actorID string) (model.StandingPermission, error) {
	perm, err := f.getPermission(id)
	if err != nil {
		return perm, err
	}
	if err := f.requireOwnerOrPolicy(actorID, "standing"); err != nil {
		return perm, err
	}
	perm.Withdrawn = true
	perm.Active = false
	if err := f.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	actions, err := f.Store.Find("action", "standing_permission_id", id)
	if err != nil {
		return perm, err
	}
	for _, raw := range actions {
		action, err := decode[model.Action](raw)
		if err != nil {
			return perm, err
		}
		if action.State == model.ActionProposed || action.State == model.ActionAuthorized {
			action.State = model.ActionVoid
			if err := f.save("action", action.ID, action); err != nil {
				return perm, err
			}
			if action.AuthorizationID != "" {
				ar, err := f.Store.Get("authorization", action.AuthorizationID)
				if err != nil {
					return perm, err
				}
				if ar != nil {
					auth, err := decode[model.Authorization](ar)
					if err != nil {
						return perm, err
					}
					auth.Void = true
					auth.VoidReason = "standing permission withdrawn"
					if err := f.save("authorization", auth.ID, auth); err != nil {
						return perm, err
					}
				}
			}
		}
	}
	return perm, nil
}

func (f *Factory) WidenStanding(id string) error {
	return f.refuse("standing", "a standing permission never widens by itself")
}

func (f *Factory) ExtendFreedom(permissionID, actorID string) (model.StandingPermission, error) {
	perm, err := f.getPermission(permissionID)
	if err != nil {
		return perm, err
	}
	d, err := f.getDomain(perm.DomainID)
	if err != nil {
		return perm, err
	}
	person, err := f.person(actorID)
	if err != nil {
		return perm, err
	}
	if !hasAuthority(person, d, "decide") {
		return perm, f.refuse("standing", "only a person can extend freedom")
	}
	if perm.Withdrawn {
		return perm, f.refuse("standing", "a withdrawn standing permission cannot be extended")
	}
	cases, _ := f.Store.All("case")
	n := 0
	for _, raw := range cases {
		c, err := decode[model.Case](raw)
		if err != nil || c.DomainID != d.ID || c.ReviewRoute != "random" || c.DecisionID == "" {
			continue
		}
		decRaw, _ := f.Store.Get("decision", c.DecisionID)
		if decRaw == nil {
			continue
		}
		dec, err := decode[model.Decision](decRaw)
		if err != nil || dec.Verdict != "accept" || dec.Reopened {
			continue
		}
		n++
	}
	if n < 30 {
		return perm, f.refuse("standing", "freedom is earned from random review, not from acceptance alone")
	}
	perm.Active = true
	perm.Narrowed = false
	if err := f.save("permission", perm.ID, perm); err != nil {
		return perm, err
	}
	return perm, nil
}

func (f *Factory) Explain(subjectID string) map[string]any {
	if raw, _ := f.Store.Get("proposal", subjectID); raw != nil {
		prop, _ := decode[model.Proposal](raw)
		return f.explainProposal(prop)
	}
	if raw, _ := f.Store.Get("decision", subjectID); raw != nil {
		dec, _ := decode[model.Decision](raw)
		prop, _ := f.getProposal(dec.ProposalID)
		out := f.explainProposal(prop)
		out["decision"] = raw
		return out
	}
	if raw, _ := f.Store.Get("action", subjectID); raw != nil {
		receipts, _ := f.Store.Find("receipt", "action_id", subjectID)
		if receipts == nil {
			receipts = []map[string]any{}
		}
		return map[string]any{"action": raw, "receipts": receipts, "missing": []string{}}
	}
	if raw, _ := f.Store.Get("case", subjectID); raw != nil {
		c, _ := decode[model.Case](raw)
		if c.ProposalID != "" {
			prop, _ := f.getProposal(c.ProposalID)
			return f.explainProposal(prop)
		}
		return map[string]any{"case": raw, "missing": []string{"proposal"}}
	}
	if raw, _ := f.Store.Get("lesson", subjectID); raw != nil {
		return f.explainLesson(raw)
	}
	if raw, _ := f.Store.Get("shadow_record", subjectID); raw != nil {
		return map[string]any{"shadow_record": raw, "missing": []string{}}
	}
	if raw, _ := f.Store.Get("specialist_trace", subjectID); raw != nil {
		return map[string]any{"specialist_trace": raw, "missing": []string{}}
	}
	return map[string]any{"missing": []string{"history"}, "subject_id": subjectID}
}

func (f *Factory) explainLesson(raw map[string]any) map[string]any {
	lesson, err := decode[model.Lesson](raw)
	missing := []string{}
	if err != nil {
		return map[string]any{"missing": []string{"lesson"}, "generated_by_model": false}
	}
	preview, _ := f.Store.Get("activation_preview", lesson.ID)
	if preview == nil {
		missing = append(missing, "activation_preview")
	}
	assessment := map[string]any{}
	if lesson.Evidence != nil {
		for _, key := range []string{"assessment", "held_out", "replay_cases", "baseline", "candidate", "judge", "verdict", "shadow_gate"} {
			if value, ok := lesson.Evidence[key]; ok {
				assessment[key] = value
			}
		}
	}
	return map[string]any{
		"lesson": lesson, "scope": lesson.Scope, "statement": lesson.Statement, "state": lesson.State,
		"assessment": assessment, "activation_preview": preview, "runtime_active": f.LessonRuntimeActive(lesson),
		"missing": missing, "generated_by_model": false,
	}
}

func (f *Factory) explainProposal(prop model.Proposal) map[string]any {
	missing := []string{}
	snap, _ := f.Store.Get("snapshot", prop.SnapshotID)
	if snap == nil {
		missing = append(missing, "snapshot")
	}
	cfg, _ := f.Store.Get("configuration", prop.ConfigurationID)
	if cfg == nil {
		missing = append(missing, "configuration")
	}
	var facts []map[string]any
	if snap != nil {
		for _, id := range stringSlice(snap["evidence_ids"]) {
			raw, _ := f.Store.Get("evidence", id)
			if raw == nil {
				missing = append(missing, "evidence:"+id)
				continue
			}
			removed, _ := f.Store.PersonalRemoved(id)
			if removed || raw["removed"] == true {
				raw = clone(raw)
				raw["value"] = "removed"
			}
			facts = append(facts, raw)
		}
	}
	var lessons []map[string]any
	for _, id := range prop.LessonIDs {
		raw, _ := f.Store.Get("lesson", id)
		if raw == nil {
			missing = append(missing, "lesson:"+id)
		} else {
			lessons = append(lessons, raw)
		}
	}
	var decision map[string]any
	all, _ := f.Store.Find("decision", "proposal_id", prop.ID)
	if len(all) > 0 {
		decision = all[len(all)-1]
	}
	checks, _ := f.Store.Find("check", "proposal_id", prop.ID)
	if checks == nil {
		checks = []map[string]any{}
	}
	var caseRecord map[string]any
	if c, err := f.getCase(prop.CaseID); err == nil {
		caseRecord = map[string]any{
			"id": c.ID, "domain_id": c.DomainID, "kind": c.Kind, "members": c.Members,
			"condition": c.Condition, "input": c.Input, "metadata": c.Metadata,
		}
	}
	var pins []model.DecisionPin
	if c, err := f.getCase(prop.CaseID); err == nil {
		pins, _ = f.activePinsForCase(c)
	}
	if pins == nil {
		pins = []model.DecisionPin{}
	}
	out := map[string]any{
		"proposal": prop, "snapshot": snap, "evidence": facts, "configuration": cfg,
		"lessons": lessons, "decision": decision, "checks": checks, "case": caseRecord,
		"pins": pins, "pin_conflicts": prop.PinConflicts, "proposal_set_id": prop.ProposalSetID,
		"missing": missing, "generated_by_model": false,
	}
	if c, err := f.getCase(prop.CaseID); err == nil {
		out["images"] = f.caseImages(c)
		if lineage, linErr := f.CaseLineage(c.ID); linErr == nil {
			out["lineage"] = lineage
		}
	}
	return out
}

func clone(in map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range in {
		out[k] = v
	}
	return out
}

func (f *Factory) StorePersonal(id, payload string) error { return f.Store.StorePersonal(id, payload) }

func (f *Factory) DeletePersonal(id, actorID string) (map[string]any, error) {
	if _, err := f.person(actorID); err != nil {
		return nil, f.refuse("delete", "deletion requires an authorized person")
	}
	if err := f.Store.DeletePersonal(id); err != nil {
		return nil, err
	}
	var lessons, tests []string
	allLessons, _ := f.Store.All("lesson")
	for _, raw := range allLessons {
		if containsText(raw, id) {
			lessons = append(lessons, fmt.Sprint(raw["id"]))
		}
	}
	allTests, _ := f.Store.All("testset")
	for _, raw := range allTests {
		if containsText(raw, id) {
			tests = append(tests, fmt.Sprint(raw["id"]))
		}
	}
	if ev, _ := f.Store.Get("evidence", id); ev != nil {
		ev["value"] = nil
		ev["removed"] = true
		if err := f.save("evidence", id, ev); err != nil {
			return nil, err
		}
	}
	result := map[string]any{"removed": id, "history": "removed", "affected_lessons": lessons, "affected_test_sets": tests}
	f.event("deletion", result)
	return result, nil
}

func containsText(v any, needle string) bool {
	return fmt.Sprint(v) != "" && (len(needle) > 0) && (stringContains(fmt.Sprint(v), needle))
}

func stringContains(s, needle string) bool {
	return len(s) >= len(needle) && (s == needle || len(needle) == 0 || (len(s) > 0 && (indexOf(s, needle) >= 0)))
}

func indexOf(s, needle string) int {
	for i := 0; i+len(needle) <= len(s); i++ {
		if s[i:i+len(needle)] == needle {
			return i
		}
	}
	return -1
}

func (f *Factory) ExportRecord(clearance model.Sensitivity) []map[string]any {
	order := []model.Sensitivity{model.SensitivityPublic, model.SensitivityInternal, model.SensitivityPrivate, model.SensitivitySecret}
	allowed := map[model.Sensitivity]bool{}
	for _, s := range order {
		allowed[s] = true
		if s == clearance {
			break
		}
	}
	var out []map[string]any
	all, _ := f.Store.All("evidence")
	for _, raw := range all {
		sens := model.Sensitivity(fmt.Sprint(raw["sensitivity"]))
		if allowed[sens] && sens != model.SensitivitySecret {
			out = append(out, asMap(redact.Value(raw)))
		}
	}
	return out
}

func (f *Factory) TokenUsage() map[string]int {
	totals := map[string]int{"prompt_tokens": 0, "completion_tokens": 0, "reasoning_tokens": 0, "total_tokens": 0, "calls": 0}
	if snap, err := f.Store.UsageTotals(""); err == nil && snap["calls"] > 0 {
		totals["calls"] = int(snap["calls"])
		totals["prompt_tokens"] = int(snap["prompt_tokens"])
		totals["completion_tokens"] = int(snap["completion_tokens"])
		totals["reasoning_tokens"] = int(snap["reasoning_tokens"])
		totals["total_tokens"] = int(snap["total_tokens"])
		return totals
	}
	events, err := f.Store.Events()
	if err != nil {
		return totals
	}
	for _, ev := range events {
		if ev.Kind != "model_call" {
			continue
		}
		totals["calls"]++
		totals["prompt_tokens"] += int(asFloat(ev.Body["prompt_tokens"]))
		totals["completion_tokens"] += int(asFloat(ev.Body["completion_tokens"]))
		totals["reasoning_tokens"] += int(asFloat(ev.Body["reasoning_tokens"]))
		totals["total_tokens"] += int(asFloat(ev.Body["total_tokens"]))
	}
	return totals
}

func (f *Factory) CaseCounts(domainID string) map[string]int {
	counts := map[string]int{"admitted": 0, "in_progress": 0, "waiting": 0, "completed": 0, "failed": 0, "cancelled": 0}
	grouped, err := f.Store.GroupCount("case", "condition", domainID)
	if err != nil {
		return counts
	}
	for condition, n := range grouped {
		counts["admitted"] += n
		switch model.CaseCondition(condition) {
		case model.CaseInProgress:
			counts["in_progress"] += n
		case model.CaseWaitingForPerson, model.CaseWaitingForOutside:
			counts["waiting"] += n
		case model.CaseCompleted:
			counts["completed"] += n
		case model.CaseFailed:
			counts["failed"] += n
		case model.CaseCancelled:
			counts["cancelled"] += n
		}
	}
	sum := counts["in_progress"] + counts["waiting"] + counts["completed"] + counts["failed"] + counts["cancelled"]
	counts["sum"] = sum
	if counts["admitted"] == sum {
		counts["holds"] = 1
	}
	return counts
}

func (f *Factory) SafeError(err error) string {
	if err == nil {
		return ""
	}
	return redact.Text(err.Error())
}
