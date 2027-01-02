package observe

import (
	"context"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func (s *Service) Observe(caseID string, names []string) (model.Snapshot, error) {
	return s.observe(s.caseContext(caseID), caseID, names, nil)
}

func (s *Service) ObserveRecords(caseID string, records []InlineEvidence) (model.Snapshot, error) {
	return s.observe(s.caseContext(caseID), caseID, nil, records)
}

// ObserveCase records a snapshot for a case.
func (s *Service) ObserveCase(ctx context.Context, caseID string, names []string, records []InlineEvidence) (model.Snapshot, error) {
	return s.observe(ctx, caseID, names, records)
}

func (s *Service) observe(ctx context.Context, caseID string, names []string, records []InlineEvidence) (model.Snapshot, error) {
	c, err := s.Host.GetCase(caseID)
	if err != nil {
		return model.Snapshot{}, err
	}
	d, err := s.Host.GetDomain(c.DomainID)
	if err != nil {
		return model.Snapshot{}, err
	}
	src := s.Host.SourceFor(c.DomainID)
	if src == nil {
		src = source.NewMemory()
	}
	lookupReq := func(name string) source.Lookup {
		return s.Host.LookupSourceAsOf(ctx, src, source.Request{CaseID: c.ID, Members: c.Members, Fact: name, Input: c.Input, Metadata: c.Metadata})
	}
	if len(names) == 0 {
		for _, item := range d.Sources {
			if name, ok := item["name"].(string); ok {
				names = append(names, name)
			}
		}
		if len(names) == 0 {
			names = []string{"status"}
		}
	}
	now := s.Host.Clock().NowISO()
	var evidenceIDs []string
	saveFact := func(lookup source.Lookup) error {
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
			return err
		}
		if err := s.Host.Save("evidence", ev.ID, ev); err != nil {
			return err
		}
		evidenceIDs = append(evidenceIDs, ev.ID)
		return nil
	}
	if len(records) > 0 {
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
				return model.Snapshot{}, s.Host.Refuse("Observe", "inline evidence needs a name")
			}
			if lookup.Source == "" {
				lookup.Source = "inline"
			}
			if lookup.Provenance == "" {
				lookup.Provenance = lookup.Source
			}
			if err := saveFact(lookup); err != nil {
				return model.Snapshot{}, err
			}
		}
		s.rememberSubmittedEvidence(&c, records, now)
	} else {
		if len(c.SubmittedEvidence) == 0 {
			s.rememberSnapshotEvidence(ctx, &c)
		}
		for _, name := range names {
			if err := saveFact(s.reuseRetainedLookup(ctx, c, lookupReq(name))); err != nil {
				return model.Snapshot{}, err
			}
		}
		for name, kept := range s.retainedFactsByName(ctx, c) {
			seen := false
			for _, existing := range names {
				if existing == name {
					seen = true
					break
				}
			}
			if !seen {
				if err := saveFact(kept); err != nil {
					return model.Snapshot{}, err
				}
			}
		}
	}
	snap := model.Snapshot{ID: ids.New("snap"), CaseID: c.ID, EvidenceIDs: evidenceIDs, CreatedAt: now}
	if err := s.Host.Save("snapshot", snap.ID, snap); err != nil {
		return snap, err
	}
	c.SnapshotID = snap.ID
	c.EvidenceVersion = snap.ID
	c.UpdatedAt = now
	if err := s.Host.Save("case", c.ID, c); err != nil {
		return snap, err
	}
	s.Host.Event("observe", map[string]any{"case_id": c.ID, "snapshot_id": snap.ID, "provenance": s.Host.EvidenceProvenance(evidenceIDs)})
	return snap, nil
}

func (s *Service) MutateSnapshot(snapshotID string, evidenceIDs []string) error {
	raw, err := s.Host.Store().Get("snapshot", snapshotID)
	if err != nil || raw == nil {
		return errs.Refuse("unknown snapshot")
	}
	snap, err := decode[model.Snapshot](raw)
	if err != nil {
		return err
	}
	if snap.Frozen || snap.UsedByProposalID != "" {
		return s.Host.Refuse("Observe", "a snapshot never changes after use")
	}
	snap.EvidenceIDs = evidenceIDs //invariant:allow versionwrites -- refused above once a proposal used the snapshot
	return s.Host.Save("snapshot", snap.ID, snap)
}

func (s *Service) SnapshotFacts(snapshotID string) ([]model.Evidence, error) {
	return s.snapshotFacts(s.caseContext(""), snapshotID)
}

// SnapshotFactsCtx returns snapshot evidence under ctx.
func (s *Service) SnapshotFactsCtx(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	return s.snapshotFacts(ctx, snapshotID)
}

func (s *Service) snapshotFacts(ctx context.Context, snapshotID string) ([]model.Evidence, error) {
	raw, err := s.Host.Store().Get("snapshot", snapshotID)
	if err != nil || raw == nil {
		return nil, errs.Refuse("unknown snapshot")
	}
	snap, err := decode[model.Snapshot](raw)
	if err != nil {
		return nil, err
	}
	var facts []model.Evidence
	for _, id := range snap.EvidenceIDs {
		er, _ := s.Host.Store().Get("evidence", id)
		if er == nil {
			continue
		}
		ev, err := decode[model.Evidence](er)
		if err != nil {
			return nil, err
		}
		facts = append(facts, ev)
	}
	return s.Host.FilterEvidenceAsOf(ctx, facts), nil
}
