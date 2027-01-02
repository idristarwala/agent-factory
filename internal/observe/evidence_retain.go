package observe

import (
	"context"
	"sort"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/source"
)

func submittedFromInline(records []InlineEvidence, now string) []model.SubmittedEvidence {
	out := make([]model.SubmittedEvidence, 0, len(records))
	for _, rec := range records {
		status := rec.Status
		if status == "" {
			status = model.EvidenceUnknown
		}
		value := rec.Value
		if status != model.EvidencePresent {
			value = nil
		}
		src := rec.Source
		if src == "" {
			src = "inline"
		}
		prov := rec.Provenance
		if prov == "" {
			prov = src
		}
		sens := rec.Sensitivity
		if sens == "" {
			sens = model.SensitivityInternal
		}
		out = append(out, model.SubmittedEvidence{
			Name: rec.Name, Status: status, Value: value, Source: src, Sensitivity: sens, Provenance: prov, ObservedAt: now,
		})
	}
	return out
}

func submittedFromFacts(facts []model.Evidence) []model.SubmittedEvidence {
	out := make([]model.SubmittedEvidence, 0, len(facts))
	for _, fact := range facts {
		out = append(out, model.SubmittedEvidence{
			Name: fact.Name, Status: fact.Status, Value: fact.Value, Source: fact.Source,
			Sensitivity: fact.Sensitivity, Provenance: fact.Provenance,
			ObservedAt: fact.ObservedAt, AvailableAt: fact.AvailableAt, EventAt: fact.EventAt,
		})
	}
	return out
}

// submittedAsOf returns the submitted evidence that ctx may see. In an as-of
// run that leaves out what was observed after the cutoff.
func (s *Service) submittedAsOf(ctx context.Context, c model.Case) []model.SubmittedEvidence {
	facts := make([]model.Evidence, 0, len(c.SubmittedEvidence))
	for _, item := range c.SubmittedEvidence {
		facts = append(facts, model.Evidence{
			CaseID: c.ID, Name: item.Name, Status: item.Status, Value: item.Value, Source: item.Source,
			Sensitivity: item.Sensitivity, Provenance: item.Provenance,
			ObservedAt: item.ObservedAt, AvailableAt: item.AvailableAt, EventAt: item.EventAt,
		})
	}
	return submittedFromFacts(s.Host.FilterEvidenceAsOf(ctx, facts))
}

func lookupFromSubmitted(item model.SubmittedEvidence) source.Lookup {
	return source.Lookup{
		Name: item.Name, Status: item.Status, Value: item.Value, Source: first(item.Source, "inline"),
		Sensitivity: item.Sensitivity, Provenance: first(item.Provenance, first(item.Source, "inline")),
	}
}

func lookupFromFact(fact model.Evidence) source.Lookup {
	return source.Lookup{
		Name: fact.Name, Status: fact.Status, Value: fact.Value, Source: fact.Source,
		Sensitivity: fact.Sensitivity, Provenance: fact.Provenance, CopiedFrom: fact.ID,
		RowCount: fact.RowCount, Truncated: fact.Truncated, Complete: fact.Complete,
		NextCursor: fact.NextCursor, Warning: fact.Warning, Untrusted: fact.Untrusted,
	}
}

func (s *Service) retainedFactsByName(ctx context.Context, c model.Case) map[string]source.Lookup {
	out := map[string]source.Lookup{}
	for _, snapID := range []string{c.SnapshotID, c.RetainedSnapshotID} {
		if snapID == "" {
			continue
		}
		facts, err := s.snapshotFacts(ctx, snapID)
		if err != nil {
			continue
		}
		for _, fact := range facts {
			current, exists := out[fact.Name]
			if exists && current.Status == model.EvidencePresent {
				continue
			}
			if !exists || fact.Status == model.EvidencePresent {
				out[fact.Name] = lookupFromFact(fact)
			}
		}
	}
	for _, item := range s.submittedAsOf(ctx, c) {
		current, exists := out[item.Name]
		if !exists || (current.Status != model.EvidencePresent && item.Status == model.EvidencePresent) {
			out[item.Name] = lookupFromSubmitted(item)
		}
	}
	return out
}

func (s *Service) reuseRetainedLookup(ctx context.Context, c model.Case, lookup source.Lookup) source.Lookup {
	if lookup.Status != model.EvidenceUnknown {
		return lookup
	}
	retained := s.retainedFactsByName(ctx, c)
	if kept, ok := retained[lookup.Name]; ok && kept.Status != model.EvidenceUnknown {
		return kept
	}
	return lookup
}

func (s *Service) rememberSubmittedEvidence(c *model.Case, records []InlineEvidence, now string) {
	if c == nil || len(records) == 0 {
		return
	}
	c.SubmittedEvidence = submittedFromInline(records, now)
}

func (s *Service) rememberSnapshotEvidence(ctx context.Context, c *model.Case) {
	if c == nil || c.SnapshotID == "" {
		return
	}
	facts, err := s.snapshotFacts(ctx, c.SnapshotID)
	if err != nil || len(facts) == 0 {
		return
	}
	if len(c.SubmittedEvidence) == 0 {
		c.SubmittedEvidence = submittedFromFacts(facts)
		return
	}
	have := map[string]bool{}
	for _, item := range c.SubmittedEvidence {
		have[item.Name] = true
	}
	for _, fact := range facts {
		if !have[fact.Name] && fact.Status == model.EvidencePresent {
			c.SubmittedEvidence = append(c.SubmittedEvidence, submittedFromFacts([]model.Evidence{fact})...)
		}
	}
}

func (s *Service) caseEvidenceMissing(ctx context.Context, c model.Case) (bool, string) {
	if c.SnapshotID == "" {
		if c.RetainedSnapshotID != "" || len(c.SubmittedEvidence) > 0 {
			return true, "snapshot is missing after reopen or correction"
		}
		return true, "case has no snapshot"
	}
	facts, err := s.snapshotFacts(ctx, c.SnapshotID)
	if err != nil || len(facts) == 0 {
		return true, "snapshot has no evidence"
	}
	current := map[string]model.Evidence{}
	for _, fact := range facts {
		current[fact.Name] = fact
	}
	prior := s.retainedFactsByName(ctx, c)
	var lost []string
	for name, kept := range prior {
		if kept.Status != model.EvidencePresent {
			continue
		}
		got, ok := current[name]
		if !ok || got.Status != model.EvidencePresent {
			lost = append(lost, name)
		}
	}
	if len(lost) > 0 {
		sort.Strings(lost)
		return true, "missing previously present evidence: " + lost[0]
	}
	present := 0
	unknownOrFailed := 0
	for _, fact := range facts {
		switch fact.Status {
		case model.EvidencePresent, model.EvidenceAbsent:
			present++
		case model.EvidenceUnknown, model.EvidenceFailed:
			unknownOrFailed++
		}
	}
	if present == 0 && unknownOrFailed > 0 && (len(c.SubmittedEvidence) > 0 || c.RetainedSnapshotID != "") {
		return true, "case evidence is missing"
	}
	return false, ""
}

func excludedMissingEvidence(items []map[string]any) []map[string]any {
	if len(items) == 0 {
		return nil
	}
	sort.Slice(items, func(i, j int) bool {
		return stringifyID(items[i]["case_id"]) < stringifyID(items[j]["case_id"])
	})
	return items
}

func stringifyID(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}
