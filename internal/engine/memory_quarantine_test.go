package engine

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
)

func settledMemoryCase(t *testing.T, f *Factory, d model.Domain, item, verdict, comment string) model.Case {
	t.Helper()
	c, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: item, AutoAdvance: boolPtr(false), Evidence: []InlineEvidence{
		{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
	}})
	if err != nil {
		t.Fatal(err)
	}
	p, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(p.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(p.ID, "owner-1", verdict, comment, ""); err != nil {
		t.Fatal(err)
	}
	return c
}

func memoryDomain(t *testing.T, f *Factory) model.Domain {
	t.Helper()
	d := defineWave120W5(t, f, "")
	d, err := f.SetDecisionMemory(d.ID, "owner-1", true, 10)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func quarantineCaseMemory(t *testing.T, f *Factory, d model.Domain, path string) {
	t.Helper()
	rec, err := f.Store.GetMemoryByPath(d.ID, path)
	if err != nil || rec == nil {
		t.Fatalf("memory %s: %v %v", path, rec, err)
	}
	if _, err := f.QuarantineMemory(rec.ID, "owner-1", "wrong"); err != nil {
		t.Fatal(err)
	}
}

func TestQuarantinedPrecedentStaysQuarantinedAfterSync(t *testing.T) {
	f, _ := openWave120W5(t)
	d := memoryDomain(t, f)
	c := settledMemoryCase(t, f, d, "one", "accept", "fine")
	if err := f.syncSettledMemory(d); err != nil {
		t.Fatal(err)
	}
	path := "/memories/precedents/" + c.ID + ".md"
	if _, _, err := f.readMemoryFile(d, path); err != nil {
		t.Fatalf("readable before quarantine: %v", err)
	}
	quarantineCaseMemory(t, f, d, path)
	rows, err := f.ListDomainMemories(d.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, rec := range rows {
		if rec.Path == path {
			found = rec.Quarantined
		}
	}
	if !found {
		t.Fatalf("listing memories cleared the quarantine: %#v", rows)
	}
	if _, _, err := f.readMemoryFile(d, path); err == nil {
		t.Fatal("a quarantined precedent can still be read")
	}

	rec, _ := f.Store.GetMemoryByPath(d.ID, path)
	rec.Quarantined, rec.Archived, rec.TrustTier = false, true, model.TrustReplayVerified
	if err := f.Store.PutMemory(*rec); err != nil {
		t.Fatal(err)
	}
	_ = f.syncSettledMemory(d)
	rec, _ = f.Store.GetMemoryByPath(d.ID, path)
	if !rec.Archived || rec.TrustTier != model.TrustReplayVerified {
		t.Fatalf("sync changed the archive flag or the trust tier: %#v", rec)
	}
}

func TestQuarantinedAntiPrecedentIsNotRetrieved(t *testing.T) {
	f, _ := openWave120W5(t)
	d := memoryDomain(t, f)
	old := settledMemoryCase(t, f, d, "one", "reject", "wrong lane")
	next, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "two", AutoAdvance: boolPtr(false), Evidence: []InlineEvidence{
		{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
	}})
	if err != nil {
		t.Fatal(err)
	}
	facts, err := f.SnapshotFacts(next.SnapshotID)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := f.retrieveDecisionMemory(context.Background(), next, d, facts); len(got) == 0 {
		t.Fatal("expected the rejection before the quarantine")
	}
	quarantineCaseMemory(t, f, d, antiPrecedentPath(old.ID))
	if got, _ := f.retrieveDecisionMemory(context.Background(), next, d, facts); len(got) != 0 {
		t.Fatalf("quarantined rejection was returned: %#v", got)
	}
	body, _, err := f.readMemoryFile(d, "/memories/precedents/"+old.ID+".md")
	if err == nil && strings.Contains(body, "anti-precedent") {
		t.Fatalf("the case file still carries the quarantined rejection: %s", body)
	}
}

func TestAsOfRunDoesNotSeeLaterAntiPrecedents(t *testing.T) {
	f, clk := openWave120W5(t)
	d := memoryDomain(t, f)
	before := clock.Format(clk.Now())
	clk.Advance(24 * time.Hour)
	old := settledMemoryCase(t, f, d, "one", "accept", "fine")
	prop, err := f.getProposal(mustCase(t, f, old.ID).ProposalID)
	if err != nil {
		t.Fatal(err)
	}
	// A rejected field on an accepted case is stored only as an anti-precedent.
	f.recordAntiPrecedent(d, mustCase(t, f, old.ID), prop, "owner-1", "field was wrong", "north")
	next, err := f.AdmitCase(AdmitOptions{DomainID: d.ID, ItemID: "two", AutoAdvance: boolPtr(false), Evidence: []InlineEvidence{
		{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
	}})
	if err != nil {
		t.Fatal(err)
	}
	facts, _ := f.SnapshotFacts(next.SnapshotID)
	d.DecisionMemory.MinSimilarity = 0.0001
	anti := 0
	live, _ := f.retrieveDecisionMemory(context.Background(), next, d, facts)
	for _, cite := range live {
		if cite.AntiPrecedent {
			anti++
		}
	}
	if anti == 0 {
		t.Fatalf("a live run should see the rejection: %#v", live)
	}
	if got, _ := f.retrieveDecisionMemory(WithAsOf(context.Background(), before, ""), next, d, facts); len(got) != 0 {
		t.Fatalf("an as-of run saw a later case: %#v", got)
	}
}

func mustCase(t *testing.T, f *Factory, id string) model.Case {
	t.Helper()
	c, err := f.getCase(id)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
