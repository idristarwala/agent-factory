package engine

import (
	"database/sql"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/target"
)

func configurationTeam(d model.Domain) []string {
	if d.TeamMode == model.TeamSpecialists {
		return []string{"specialist-team"}
	}
	return []string{"single-request"}
}

func (f *Factory) requirePolicyActor(actorID, op string) (model.Person, error) {
	person, err := f.person(actorID)
	if err != nil {
		return model.Person{}, f.refuse(op, "only an owner or policy actor can change domain runtime settings")
	}
	if !contains(person.Authorities, "owner") && !contains(person.Authorities, "policy") {
		return model.Person{}, f.refuse(op, "only an owner or policy actor can change domain runtime settings")
	}
	return person, nil
}

func (f *Factory) ListDomains() ([]model.Domain, error) {
	rows, err := f.Store.All("domain")
	if err != nil {
		return nil, err
	}
	out := make([]model.Domain, 0, len(rows))
	for _, raw := range rows {
		d, err := decode[model.Domain](raw)
		if err != nil {
			return nil, err
		}
		if d.ExecutionMode == "" {
			d.ExecutionMode = model.ModeLive
		}
		if d.TeamMode == "" {
			d.TeamMode = model.TeamSingle
		}
		out = append(out, d)
	}
	return out, nil
}

func (f *Factory) SetExecutionMode(domainID, actorID, mode string) (model.Domain, error) {
	if _, err := f.requirePolicyActor(actorID, "SetExecutionMode"); err != nil {
		return model.Domain{}, err
	}
	if !model.ValidExecutionMode(mode) || strings.TrimSpace(mode) == "" {
		return model.Domain{}, f.refuse("SetExecutionMode", "execution_mode must be live, practice, or shadow")
	}
	d, err := f.getDomain(domainID)
	if err != nil {
		return model.Domain{}, err
	}
	d.ExecutionMode = model.NormalizeExecutionMode(mode)
	if err := f.save("domain", d.ID, d); err != nil {
		return model.Domain{}, err
	}
	f.event("execution_mode", map[string]any{"domain_id": d.ID, "execution_mode": d.ExecutionMode, "actor_id": actorID})
	return d, nil
}

func (f *Factory) practiceDomain(d model.Domain) bool {
	return model.PracticeMode(d.ExecutionMode)
}

func (f *Factory) recordShadowProposalTx(tx *sql.Tx, d model.Domain, c model.Case, prop model.Proposal, dec model.Decision) error {
	answer := dec.ConfirmedAnswer
	if answer == nil {
		answer = prop.Answer
	}
	rec := model.ShadowRecord{
		ID: ids.New("shd"), DomainID: d.ID, CaseID: c.ID, ProposalID: prop.ID, Kind: "proposal",
		ProposedAnswer: answer, CreatedAt: f.Clock.NowISO(),
	}
	return f.Store.PutTx(tx, "shadow_record", rec.ID, rec)
}

func (f *Factory) recordShadowDelivery(d model.Domain, action model.Action, payload map[string]any) (model.ShadowRecord, error) {
	c, _ := f.getCase(action.CaseID)
	rec := model.ShadowRecord{
		ID: ids.New("shd"), DomainID: d.ID, CaseID: action.CaseID, ProposalID: c.ProposalID, ActionID: action.ID,
		Kind: "delivery", Target: action.Target, Payload: cloneMap(payload), ProposedAnswer: payloadAnswer(payload),
		CreatedAt: f.Clock.NowISO(),
	}
	if rec.ProposedAnswer == nil && c.ProposalID != "" {
		if prop, err := f.getProposal(c.ProposalID); err == nil {
			rec.ProposedAnswer = prop.Answer
		}
	}
	if err := f.save("shadow_record", rec.ID, rec); err != nil {
		return model.ShadowRecord{}, err
	}
	f.event("shadow_delivery", map[string]any{"shadow_id": rec.ID, "action_id": action.ID, "target": action.Target, "payload": payload})
	return rec, nil
}

func (f *Factory) ListShadowRecords(domainID string) ([]model.ShadowRecord, error) {
	rows, err := f.Store.All("shadow_record")
	if err != nil {
		return nil, err
	}
	out := make([]model.ShadowRecord, 0, len(rows))
	for _, raw := range rows {
		rec, err := decode[model.ShadowRecord](raw)
		if err != nil {
			return nil, err
		}
		if domainID != "" && rec.DomainID != domainID {
			continue
		}
		out = append(out, rec)
	}
	return out, nil
}

func (f *Factory) RecordShadowOutcome(shadowID, caseID, actorID string, observed any) (model.ShadowRecord, error) {
	if _, err := f.person(actorID); err != nil {
		return model.ShadowRecord{}, f.refuse("ShadowOutcome", "unknown actor")
	}
	var rec model.ShadowRecord
	found := false
	if shadowID != "" {
		raw, err := f.Store.Get("shadow_record", shadowID)
		if err != nil {
			return model.ShadowRecord{}, err
		}
		if raw == nil {
			return model.ShadowRecord{}, f.refuse("ShadowOutcome", "unknown shadow record")
		}
		rec, err = decode[model.ShadowRecord](raw)
		if err != nil {
			return model.ShadowRecord{}, err
		}
		found = true
	} else if caseID != "" {
		all, err := f.ListShadowRecords("")
		if err != nil {
			return model.ShadowRecord{}, err
		}
		for i := len(all) - 1; i >= 0; i-- {
			if all[i].CaseID == caseID {
				rec = all[i]
				found = true
				break
			}
		}
	}
	if !found {
		return model.ShadowRecord{}, f.refuse("ShadowOutcome", "shadow record is required")
	}
	if observed == nil {
		return model.ShadowRecord{}, f.refuse("ShadowOutcome", "an observed outcome is required")
	}
	proposed := rec.ProposedAnswer
	if proposed == nil {
		proposed = rec.Payload
	}
	rec.ObservedOutcome = observed
	rec.FieldDiffs = fieldDiffs(proposed, observed)
	rec.Agreement = diffsAgree(rec.FieldDiffs)
	rec.Compared = true
	rec.ComparedAt = f.Clock.NowISO()
	rec.ComparedBy = actorID
	if err := f.save("shadow_record", rec.ID, rec); err != nil {
		return model.ShadowRecord{}, err
	}
	f.event("shadow_compare", map[string]any{"shadow_id": rec.ID, "agreement": rec.Agreement, "actor_id": actorID})
	f.attributeShadowDrift(rec)
	return rec, nil
}

func (f *Factory) ShadowSummary(domainID string) (map[string]any, error) {
	records, err := f.ListShadowRecords(domainID)
	if err != nil {
		return nil, err
	}
	compared, agreed := 0, 0
	var diffs []model.FieldDiff
	for _, rec := range records {
		if !rec.Compared {
			continue
		}
		compared++
		if rec.Agreement {
			agreed++
		}
		diffs = append(diffs, rec.FieldDiffs...)
	}
	rate := 0.0
	if compared > 0 {
		rate = float64(agreed) / float64(compared)
	}
	pass := compared > 0 && agreed == compared
	return map[string]any{
		"domain_id": domainID, "records": len(records), "compared": compared, "agreed": agreed,
		"disagreed": compared - agreed, "agreement_rate": rate, "pass": pass, "fail": compared > 0 && !pass,
		"field_diffs": diffs, "shadow_records": records,
	}, nil
}

func (f *Factory) executeShadow(action model.Action, d model.Domain, send map[string]any) (model.Receipt, error) {
	action.Shadow = true
	action.State = model.ActionShadowed
	action.SentAt = f.Clock.NowISO()
	if _, err := f.recordShadowDelivery(d, action, send); err != nil {
		return model.Receipt{}, err
	}
	receipt := model.Receipt{
		ID: ids.New("rcp"), ActionID: action.ID, Outcome: model.ReceiptConfirmed,
		Proof: "shadow: recorded without sending", RecordedAt: f.Clock.NowISO(), Shadow: true, Payload: cloneMap(send),
	}
	if err := f.save("receipt", receipt.ID, receipt); err != nil {
		return model.Receipt{}, err
	}
	if err := f.save("action", action.ID, action); err != nil {
		return model.Receipt{}, err
	}
	f.event("execute", map[string]any{"action_id": action.ID, "outcome": receipt.Outcome, "shadow": true})
	return receipt, nil
}

func payloadAnswer(payload map[string]any) any {
	if payload == nil {
		return nil
	}
	if answer, ok := payload["answer"]; ok {
		return answer
	}
	if fields, ok := payload["fields"]; ok {
		return fields
	}
	return payload
}

func fieldDiffs(proposed, observed any) []model.FieldDiff {
	pm, pok := asStructuredMap(proposed)
	om, ook := asStructuredMap(observed)
	if pok || ook {
		if !pok {
			pm = map[string]any{"answer": proposed}
		}
		if !ook {
			om = map[string]any{"answer": observed}
		}
		keys := map[string]bool{}
		for k := range pm {
			keys[k] = true
		}
		for k := range om {
			keys[k] = true
		}
		out := make([]model.FieldDiff, 0, len(keys))
		for k := range keys {
			out = append(out, model.FieldDiff{Field: k, Proposed: pm[k], Observed: om[k], Match: scalarEqual(pm[k], om[k]) || answersEqual(pm[k], om[k])})
		}
		return out
	}
	return []model.FieldDiff{{Field: "answer", Proposed: proposed, Observed: observed, Match: answersEqual(proposed, observed) || fmt.Sprint(proposed) == fmt.Sprint(observed)}}
}

func diffsAgree(diffs []model.FieldDiff) bool {
	if len(diffs) == 0 {
		return false
	}
	for _, diff := range diffs {
		if !diff.Match {
			return false
		}
	}
	return true
}

func cloneMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

type missingPracticeTarget struct{ name string }

func (m missingPracticeTarget) Name() string { return m.name }
func (m missingPracticeTarget) Capabilities() target.Capabilities {
	return target.Capabilities{}
}
func (m missingPracticeTarget) ReadState() (map[string]any, error) {
	return map[string]any{}, nil
}
func (m missingPracticeTarget) Send(string, map[string]any, map[string]any) target.SendResult {
	return target.SendResult{Proof: "shadow target refused send"}
}
func (m missingPracticeTarget) Lookup(string) *target.SendResult { return nil }
func (m missingPracticeTarget) Remembers(string) bool            { return false }
