package engine

import (
	"fmt"
	"slices"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
)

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

// DeletePersonal removes one personal payload or evidence value of this tenant.
// Only an owner or policy person may do it, because it cannot be undone.
func (f *Factory) DeletePersonal(id, actorID string) (map[string]any, error) {
	if err := f.gov().RequireOwnerOrPolicy(actorID, "delete"); err != nil {
		return nil, err
	}
	held, err := f.Store.HasPersonal(id)
	if err != nil {
		return nil, err
	}
	if !held {
		ev, err := f.Store.Get("evidence", id)
		if err != nil {
			return nil, err
		}
		if ev == nil {
			return nil, f.refuse("delete", "no personal data with this id belongs to this tenant")
		}
	}
	if err := f.Store.DeletePersonal(id); err != nil {
		return nil, err
	}
	var lessons, tests []string
	allLessons, _ := f.listKind("lesson")
	for _, raw := range allLessons {
		if containsText(raw, id) {
			lessons = append(lessons, fmt.Sprint(raw["id"]))
		}
	}
	allTests, _ := f.listKind("testset")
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

// ExportRecord returns evidence up to and including the clearance. Secret values
// are never exported.
func (f *Factory) ExportRecord(clearance model.Sensitivity) ([]map[string]any, error) {
	order := []model.Sensitivity{model.SensitivityPublic, model.SensitivityInternal, model.SensitivityPrivate, model.SensitivitySecret}
	if !slices.Contains(order, clearance) {
		return nil, f.refuse("export", "unknown clearance "+string(clearance))
	}
	allowed := map[model.Sensitivity]bool{}
	for _, s := range order {
		allowed[s] = true
		if s == clearance {
			break
		}
	}
	var out []map[string]any
	all, err := f.listKind("evidence")
	if err != nil {
		return nil, err
	}
	for _, raw := range all {
		sens := model.Sensitivity(fmt.Sprint(raw["sensitivity"]))
		if allowed[sens] && sens != model.SensitivitySecret {
			out = append(out, asMap(redact.Value(raw)))
		}
	}
	return out, nil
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
