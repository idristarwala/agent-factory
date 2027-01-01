package decide_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func wave8Admit(t *testing.T, f *engine.Factory, domainID, itemID string) (model.Case, model.Proposal) {
	t.Helper()
	auto := false
	c, err := f.AdmitCase(engine.AdmitOptions{
		DomainID: domainID, ItemID: itemID, AutoAdvance: &auto,
		Evidence: []engine.InlineEvidence{
			{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal},
			{Name: "destination", Status: model.EvidencePresent, Value: "north", Source: "label", Sensitivity: model.SensitivityInternal},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	prop, err := f.Propose(c.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	return c, prop
}

func TestPinnedHumanDecisionBlocksLaterAutomatedOverwrite(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	c, prop := wave8Admit(t, f, d.ID, "parcel-pin")
	if _, err := f.Check(prop.ID, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := f.RecordFeedbackPin(owner().ID, "Keep this parcel incomplete", nil, c.ID, prop.ID, "incomplete", true, "human chose incomplete"); err != nil {
		t.Fatal(err)
	}
	pins, err := f.ListPins(d.ID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(pins) == 0 {
		t.Fatal("expected an active pin")
	}
	c2, prop2 := wave8Admit(t, f, d.ID, "parcel-pin")
	_ = c2
	explained := f.Explain(prop2.ID)
	proposal, _ := explained["proposal"].(model.Proposal)
	if !proposal.HeldForPin && len(proposal.PinConflicts) == 0 {
		raw, _ := f.Store.Get("proposal", prop2.ID)
		if raw["held_for_pin"] != true {
			t.Fatalf("later automated proposal should be held for the pin: %#v", raw)
		}
	}
	if _, err := f.Decide(prop2.ID, owner().ID, "accept", "overwrite", ""); err == nil {
		t.Fatal("accepting a value that overwrites a pin must refuse")
	}
	if _, err := f.ReleasePin(pins[0].ID, owner().ID, "ready to change"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Decide(prop2.ID, owner().ID, "accept", "after release", ""); err != nil {
		t.Fatal(err)
	}
}

func TestBulkDecideRequiresPerChangePreview(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	_, prop1 := wave8Admit(t, f, d.ID, "parcel-bulk-1")
	_, prop2 := wave8Admit(t, f, d.ID, "parcel-bulk-2")
	if _, err := f.BulkDecide(owner().ID, "missing", "hash", "accept", "ok", "ok", nil); err == nil {
		t.Fatal("bulk decide without preview must refuse")
	}
	preview, err := f.BulkPreview(owner().ID, "", []string{prop1.ID, prop2.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.Items) != 2 || preview.ContentHash == "" {
		t.Fatalf("preview %#v", preview)
	}
	if _, err := f.BulkDecide(owner().ID, preview.ID, "wrong", "accept", "ok", "reviewed both", nil); err == nil {
		t.Fatal("mismatched preview hash must refuse")
	}
	items := []engine.BulkDecideItem{
		{ProposalID: preview.Items[0].ProposalID, ExpectedVersion: preview.Items[0].ExpectedVersion},
		{ProposalID: preview.Items[1].ProposalID, ExpectedVersion: preview.Items[1].ExpectedVersion},
	}
	result, err := f.BulkDecide(owner().ID, preview.ID, preview.ContentHash, "accept", "reviewed both", "same proposed answer", items)
	if err != nil {
		t.Fatal(err)
	}
	rows, _ := result["results"].([]map[string]any)
	if len(rows) != 2 {
		t.Fatalf("results %#v", result["results"])
	}
	for _, row := range rows {
		if row["ok"] != true {
			t.Fatalf("bulk item failed: %#v", row)
		}
	}
}

func TestProposalSetSettlesAtomicallyAndHoldsOnPinConflict(t *testing.T) {
	f := openFactory(t)
	d := define(t, f)
	set, err := f.CreateProposalSet(engine.CreateSetInput{
		DomainID: d.ID, Title: "related parcels",
		Members: []engine.SetMemberInput{
			{ItemID: "parcel-set-a", Evidence: []engine.InlineEvidence{{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal}}},
			{ItemID: "parcel-set-b", Evidence: []engine.InlineEvidence{{Name: "weight", Status: model.EvidencePresent, Value: 3, Source: "scale", Sensitivity: model.SensitivityInternal}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(set.ProposalIDs) != 2 {
		t.Fatalf("set %#v", set)
	}
	if _, err := f.Decide(set.ProposalIDs[0], owner().ID, "accept", "one", ""); err == nil {
		t.Fatal("a set member must not be decided alone")
	}
	accepted, err := f.DecideProposalSet(set.ID, owner().ID, "accept", "both together", set.Version)
	if err != nil {
		t.Fatal(err)
	}
	if accepted.State != model.SetAccepted {
		t.Fatalf("state=%s", accepted.State)
	}
	for _, caseID := range accepted.CaseIDs {
		raw, _ := f.Store.Get("case", caseID)
		if raw["condition"] != string(model.CaseCompleted) {
			t.Fatalf("member case not completed: %#v", raw)
		}
	}

	if _, err := f.PinValue(d.ID, "parcel-set-c", model.PinFieldAnswer, owner().ID, "keep incomplete", "incomplete"); err != nil {
		t.Fatal(err)
	}
	blocked, err := f.CreateProposalSet(engine.CreateSetInput{
		DomainID: d.ID, Title: "blocked set",
		Members: []engine.SetMemberInput{
			{ItemID: "parcel-set-c", Evidence: []engine.InlineEvidence{{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal}}},
			{ItemID: "parcel-set-d", Evidence: []engine.InlineEvidence{{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	held, err := f.DecideProposalSet(blocked.ID, owner().ID, "accept", "try", blocked.Version)
	if err == nil {
		t.Fatal("set with a pin conflict must not approve")
	}
	if held.State != model.SetHeld {
		got, _ := f.Store.GetProposalSet(blocked.ID)
		if got == nil || got.State != model.SetHeld {
			t.Fatalf("expected held set, got %#v err=%v", held, err)
		}
	}
	for _, proposalID := range blocked.ProposalIDs {
		decs, _ := f.Store.Find("decision", "proposal_id", proposalID)
		if len(decs) != 0 {
			t.Fatalf("held set must not partially decide %s", proposalID)
		}
	}
}

func TestPostgresWave1Governance(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	f, err := engine.Open(dsn, offline(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := define(t, f)
	suffix := filepath.Base(dsn) + "-wave8"
	_, prop := wave8Admit(t, f, d.ID, "parcel-pg-"+suffix)
	if _, err := f.DecidePinned(prop.ID, owner().ID, "accept", "pin", "", nil, true, "keep"); err != nil {
		t.Fatal(err)
	}
	pins, err := f.ListPins(d.ID, true)
	if err != nil || len(pins) == 0 {
		t.Fatalf("postgres pins %#v %v", pins, err)
	}
}
