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
	if c.Images, err = s.prepareImages(c.ID, in.Images); err != nil {
		return model.Case{}, err
	}
	if err := s.Host.AttachAdmitCriteria(&c, d, in.DoneCriteria); err != nil {
		return model.Case{}, err
	}
	if err := s.startCaseIntake(&c, d, in.Intake, first(in.Question, first(stringFromMap(in.Input, "question"), stringFromMap(in.Input, "goal"))), in.Unattended, in.AutoAdvance != nil && !*in.AutoAdvance); err != nil {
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
		c.SubmittedEvidence = submittedFromInline(records, now)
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
		if err := s.storeImagesTx(tx, c.Images, now); err != nil {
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
		return s.enqueueAdvance(tx, c.ID, now, c.Traceparent)
	})
	if err != nil {
		return model.Case{}, s.Host.Refuse("Admit", err.Error())
	}
	s.Host.Event("admit", map[string]any{"case_id": c.ID, "members": members, "inline_evidence": len(records) > 0, "auto_advance": autoAdvance, "images": len(c.Images)})
	if c.SnapshotID != "" {
		s.Host.Event("observe", map[string]any{"case_id": c.ID, "snapshot_id": c.SnapshotID})
	}
	return c, nil
}

// enqueueAdvance queues the next step of a case. trace is the work that caused it.
func (s *Service) enqueueAdvance(tx *sql.Tx, caseID, now, trace string) error {
	return s.Host.Store().EnqueueWork(tx, model.WorkItem{
		ID: ids.New("work"), CaseID: caseID, Kind: "advance", Status: "ready", NextAttemptAt: now, CreatedAt: now, Trace: trace,
	})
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
			RowCount: lookup.RowCount, Truncated: lookup.Truncated, Complete: lookup.Complete, NextCursor: lookup.NextCursor, Warning: lookup.Warning, Untrusted: lookup.Untrusted,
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

// setCondition moves a case to cond. Each also runs in the same transaction.
func (s *Service) setCondition(c model.Case, cond model.CaseCondition, reason string, also ...func(*sql.Tx) error) (model.Case, error) {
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
		for _, step := range also {
			if err := step(tx); err != nil {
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
	stored, err := s.Host.GetCase(caseID)
	if err != nil {
		return stored, err
	}
	c := stored
	if c.Condition != model.CaseCompleted && c.Condition != model.CaseFailed {
		return c, s.Host.Refuse("reopen", "only a completed or failed case can be reopened")
	}
	if c.Condition == model.CaseFailed {
		c.Attempts, c.FailureReason = 0, ""
		delete(c.Metadata, "check_retries")
		delete(c.Metadata, "check_retry_reasons")
	}
	reopened := c.DecisionID
	if reopened != "" {
		c.HistoryDecisionIDs = append(append([]string{}, c.HistoryDecisionIDs...), reopened)
	}
	c.Condition = model.CaseInProgress
	if c.SnapshotID != "" {
		c.RetainedSnapshotID = c.SnapshotID
		s.rememberSnapshotEvidence(s.caseContext(c.ID), &c)
	}
	c.SnapshotID, c.ProposalID, c.EvidenceVersion = "", "", ""
	c.UpdatedAt = s.Host.Clock().NowISO()
	now := c.UpdatedAt
	var held error
	err = s.Host.Store().Tx(func(tx *sql.Tx) error {
		held = nil
		if err := s.Host.Store().CloseMembers(tx, c.ID); err != nil {
			return err
		}
		if err := s.Host.Store().InsertOpenMembers(tx, c.DomainID, c.Kind, c.ID, c.Members); err != nil {
			held = err
			return err
		}
		if reopened != "" {
			raw, err := s.Host.Store().GetTxForUpdate(tx, "decision", reopened)
			if err != nil {
				return err
			}
			if raw != nil {
				dec, err := decode[model.Decision](raw)
				if err != nil {
					return err
				}
				dec.Reopened = true
				if err := s.Host.Store().PutTx(tx, "decision", dec.ID, dec); err != nil {
					return err
				}
			}
		}
		if err := s.Host.Store().PutTx(tx, "case", c.ID, c); err != nil {
			return err
		}
		return s.enqueueAdvance(tx, c.ID, now, obs.Traceparent(obs.CaseContext(c.ID)))
	})
	if held != nil {
		// Refusing writes an event, so it waits until the transaction is over.
		return stored, s.Host.Refuse("reopen", held.Error())
	}
	if err != nil {
		return stored, err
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
