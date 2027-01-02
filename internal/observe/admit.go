package observe

import (
	"database/sql"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/obs"
	"github.com/idristarwala/agent-factory/internal/source"
)

type AdmitOptions struct {
	DomainID     string
	ItemID       string
	Related      []string
	Kind         string
	Evidence     []InlineEvidence
	Observations []InlineEvidence
	AutoAdvance  *bool
	Input        map[string]any
	Metadata     map[string]any
	Images       []model.ImageEvidence
	DoneCriteria *model.DoneCriteria
	Intake       *bool
	Question     string
	Unattended   bool
	// Traceparent is the trace that the case belongs to.
	Traceparent string
}

func (s *Service) Admit(domainID, itemID string, related []string, kind string) (model.Case, error) {
	return s.AdmitCase(AdmitOptions{DomainID: domainID, ItemID: itemID, Related: related, Kind: kind})
}

func (s *Service) AdmitCase(in AdmitOptions) (model.Case, error) {
	d, err := s.Host.GetDomain(in.DomainID)
	if err != nil {
		return model.Case{}, err
	}
	kind := in.Kind
	if kind == "" {
		kind = d.CaseDefinition
	}
	members := unique(append([]string{in.ItemID}, in.Related...))
	now := s.Host.Clock().NowISO()
	c := model.Case{
		ID: ids.New("case"), DomainID: in.DomainID, Kind: kind, Members: members,
		Condition: model.CaseInProgress, ConfigurationID: d.CurrentConfigurationID,
		CreatedAt: now, UpdatedAt: now, Input: in.Input, Metadata: in.Metadata,
		RootCaseID: "", HopDepth: 0, Traceparent: in.Traceparent,
	}
	c.TraceID = obs.CaseTraceID(s.Host.Store().CurrentTenant(), c.ID, c.Traceparent)
	c.RootCaseID = c.ID
	if err := s.Host.AttachAdmitCriteria(&c, d, in.DoneCriteria); err != nil {
		return model.Case{}, err
	}
	if err := s.startCaseIntake(&c, d, in.Intake, first(in.Question, first(stringFromMap(in.Input, "question"), stringFromMap(in.Input, "goal"))), in.Unattended); err != nil {
		return model.Case{}, err
	}
	if c.IntakeStatus == model.IntakeStatusPending {
		auto := false
		in.AutoAdvance = &auto
	}
	records := in.Evidence
	if len(records) == 0 {
		records = in.Observations
	}
	if len(records) > 0 {
		c.SubmittedEvidence = submittedFromInline(records)
	}
	autoAdvance := true
	if in.AutoAdvance != nil {
		autoAdvance = *in.AutoAdvance
	}
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		if err := s.Host.Store().InsertOpenMembers(tx, in.DomainID, kind, c.ID, members); err != nil {
			return err
		}
		if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		if len(records) > 0 {
			snap, facts, err := s.buildInlineSnapshot(c, records, now)
			if err != nil {
				return err
			}
			for _, ev := range facts {
				if err := s.Host.Store().PutTx(tx, "evidence", ev.ID, ev); err != nil {
					return err
				}
			}
			if err := s.Host.Store().PutTx(tx, "snapshot", snap.ID, snap); err != nil {
				return err
			}
			c.SnapshotID = snap.ID
			c.EvidenceVersion = snap.ID
			c.UpdatedAt = now
			if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
				return err
			}
		}
		if !autoAdvance {
			return nil
		}
		work := model.WorkItem{ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready", NextAttemptAt: now, CreatedAt: now, Trace: c.Traceparent}
		return s.Host.Store().EnqueueWork(tx, work)
	})
	if err != nil {
		return model.Case{}, s.Host.Refuse("Admit", err.Error())
	}
	if len(in.Images) > 0 {
		if err := s.attachImages(&c, in.Images); err != nil {
			return model.Case{}, err
		}
	}
	s.Host.Event("admit", map[string]any{"case_id": c.ID, "members": members, "inline_evidence": len(records) > 0, "auto_advance": autoAdvance, "images": len(c.Images)})
	if c.SnapshotID != "" {
		s.Host.Event("observe", map[string]any{"case_id": c.ID, "snapshot_id": c.SnapshotID})
	}
	return c, nil
}

func (s *Service) buildInlineSnapshot(c model.Case, records []InlineEvidence, now string) (model.Snapshot, []model.Evidence, error) {
	var facts []model.Evidence
	var evidenceIDs []string
	for _, rec := range records {
		status := rec.Status
		if status == "" {
			status = model.EvidenceUnknown
		}
		lookup := source.Lookup{
			Name: rec.Name, Status: status, Value: rec.Value, Source: rec.Source,
			Sensitivity: rec.Sensitivity, Provenance: rec.Provenance,
		}
		if lookup.Name == "" {
			return model.Snapshot{}, nil, fmt.Errorf("inline evidence needs a name")
		}
		if lookup.Source == "" {
			lookup.Source = "inline"
		}
		if lookup.Provenance == "" {
			lookup.Provenance = lookup.Source
		}
		if lookup.Status != model.EvidencePresent {
			lookup.Value = nil
		}
		ev := model.Evidence{
			ID: ids.New("ev"), CaseID: c.ID, Name: lookup.Name, Value: lookup.Value, Source: lookup.Source,
			ObservedAt: now, Status: lookup.Status, Sensitivity: lookup.Sensitivity, Provenance: lookup.Provenance, CopiedFrom: lookup.CopiedFrom,
			RowCount: lookup.RowCount, Truncated: lookup.Truncated, Complete: lookup.Complete, NextCursor: lookup.NextCursor, Warning: lookup.Warning,
		}
		if ev.Sensitivity == "" {
			ev.Sensitivity = model.SensitivityInternal
		}
		if err := ev.Validate(); err != nil {
			return model.Snapshot{}, nil, err
		}
		facts = append(facts, ev)
		evidenceIDs = append(evidenceIDs, ev.ID)
	}
	snap := model.Snapshot{ID: ids.New("snap"), CaseID: c.ID, EvidenceIDs: evidenceIDs, CreatedAt: now}
	return snap, facts, nil
}

func unique(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	return out
}

func (s *Service) setCondition(c model.Case, cond model.CaseCondition, reason string) (model.Case, error) {
	c = s.Host.PreserveSettledCase(c)
	if !c.Condition.Open() && cond.Open() {
		return c, nil
	}
	if cond == model.CaseCompleted {
		gated, allowed, err := s.Host.GateCaseCompletion(c)
		if err != nil {
			return gated, err
		}
		if !allowed {
			return gated, nil
		}
		c = gated
	}
	c.Condition = cond
	if cond == model.CaseFailed {
		c.FailureReason = reason
	}
	c.UpdatedAt = s.Host.Clock().NowISO()
	err := s.Host.Store().Tx(func(tx *sql.Tx) error {
		if !cond.Open() {
			if err := s.Host.Store().CloseMembers(tx, c.ID); err != nil {
				return err
			}
		}
		return s.Host.Store().PutTx(tx, "case", c.ID, c)
	})
	s.Host.Event("case_condition", map[string]any{"case_id": c.ID, "condition": cond, "reason": reason})
	if err == nil && cond == model.CaseWaitingForPerson {
		c = s.Host.BeginHumanReview(c)
	}
	return c, err
}

func (s *Service) Cancel(caseID, reason string) (model.Case, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return c, err
	}
	return s.setCondition(c, model.CaseCancelled, reason)
}

func (s *Service) Reopen(caseID, reason string) (model.Case, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return c, err
	}
	if c.Condition != model.CaseCompleted {
		return c, s.Host.Refuse("reopen", "only a completed case can be reopened")
	}
	if c.DecisionID != "" {
		c.HistoryDecisionIDs = append(c.HistoryDecisionIDs, c.DecisionID)
		raw, err := s.Host.Store().Get("decision", c.DecisionID)
		if err != nil {
			return c, err
		}
		if raw != nil {
			dec, err := decode[model.Decision](raw)
			if err != nil {
				return c, err
			}
			dec.Reopened = true
			if err := s.Host.Save("decision", dec.ID, dec); err != nil {
				return c, err
			}
		}
	}
	c.Condition = model.CaseInProgress
	if c.SnapshotID != "" {
		c.RetainedSnapshotID = c.SnapshotID
		s.rememberSnapshotEvidence(&c)
	}
	c.SnapshotID, c.ProposalID, c.EvidenceVersion = "", "", ""
	c.UpdatedAt = s.Host.Clock().NowISO()
	now := c.UpdatedAt
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		for _, member := range c.Members {
			if _, err := s.Host.Store().ExecTx(tx, `INSERT INTO open_members(domain_id, case_kind, member_id, case_id, tenant_id) VALUES (?, ?, ?, ?, ?)
				ON CONFLICT(tenant_id, domain_id, case_kind, member_id) DO UPDATE SET case_id = excluded.case_id`, c.DomainID, c.Kind, member, c.ID, s.Host.Store().CurrentTenant()); err != nil {
				return err
			}
		}
		if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		work := model.WorkItem{ID: ids.New("work"), CaseID: c.ID, Kind: "advance", Status: "ready", NextAttemptAt: now, CreatedAt: now, Trace: obs.Traceparent(obs.CaseContext(c.ID))}
		return s.Host.Store().EnqueueWork(tx, work)
	})
	if err != nil {
		return c, err
	}
	s.Host.Event("reopen", map[string]any{"case_id": c.ID, "reason": reason})
	return c, nil
}

func (s *Service) ContradictWithEvidence(caseID, reason string) (model.Case, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return c, err
	}
	if c.DecisionID == "" {
		return c, s.Host.Refuse("reopen", "there is no person's decision to reopen")
	}
	return s.Reopen(caseID, reason)
}
