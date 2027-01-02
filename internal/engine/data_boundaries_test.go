package engine

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestDeletingPersonalDataNeedsAuthorityAndOwnData(t *testing.T) {
	f := openWikiFactory(t)
	defineWikiDomain(t, f, model.GovernanceHybrid)
	for id, role := range map[string]string{"clerk-1": "clerk", "decider-1": "decide"} {
		if err := f.RegisterPerson(model.Person{ID: id, Name: id, Authorities: []string{role}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.StorePersonal("person-a", "payload"); err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"", "nobody", "clerk-1", "decider-1"} {
		if _, err := f.DeletePersonal("person-a", actor); err == nil {
			t.Fatalf("%q deleted personal data", actor)
		}
	}
	other := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	if err := other.RegisterPerson(model.Person{ID: "owner-b", Name: "Owner B", Authorities: []string{"owner"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := other.DeletePersonal("person-a", "owner-b"); err == nil {
		t.Fatal("another tenant's data was reported as deleted")
	}
	if held, err := f.Store.HasPersonal("person-a"); err != nil || !held {
		t.Fatalf("held = %v, %v", held, err)
	}
	if _, err := f.DeletePersonal("person-a", "owner-1"); err != nil {
		t.Fatal(err)
	}
}

func TestExportRefusesAnUnknownClearance(t *testing.T) {
	f := openWikiFactory(t)
	for _, s := range []model.Sensitivity{model.SensitivityPublic, model.SensitivityInternal, model.SensitivityPrivate, model.SensitivitySecret} {
		id := "ev-" + string(s)
		if err := f.Store.Put("evidence", id, model.Evidence{ID: id, Name: id, Value: "v", Status: model.EvidencePresent, Sensitivity: s}); err != nil {
			t.Fatal(err)
		}
	}
	for clearance, want := range map[model.Sensitivity]int{model.SensitivityPublic: 1, model.SensitivityInternal: 2, model.SensitivityPrivate: 3, model.SensitivitySecret: 3} {
		rows, err := f.ExportRecord(clearance)
		if err != nil || len(rows) != want {
			t.Fatalf("%s exported %d rows, %v; want %d", clearance, len(rows), err, want)
		}
	}
	for _, clearance := range []model.Sensitivity{"", "everything", "Public"} {
		if rows, err := f.ExportRecord(clearance); err == nil || len(rows) != 0 {
			t.Fatalf("clearance %q exported %d rows", clearance, len(rows))
		}
	}
}

func TestACaseReachesOnlyItsOwnDomainsWiki(t *testing.T) {
	f := openWikiFactory(t)
	mine, theirs := defineWikiDomain(t, f, model.GovernanceHybrid), defineWikiDomain(t, f, model.GovernanceHybrid)
	src, err := f.IngestWikiSource(WikiSourceInput{DomainID: theirs.ID, Content: "salary 90000"})
	if err != nil {
		t.Fatal(err)
	}
	page, _, err := f.PutWikiPage(WikiPageInput{DomainID: theirs.ID, Path: "pay.md", Title: "Pay", Body: "Salary 90000 [[cite:" + src.ID + "|90000]]"})
	if err != nil {
		t.Fatal(err)
	}
	c := model.Case{ID: "case-1", DomainID: mine.ID}
	for name, args := range map[string]map[string]any{
		"get source":    {"tool": toolWikiGetSrc, "id": src.ID},
		"get page":      {"tool": toolWikiGet, "id": page.ID},
		"lint page":     {"tool": toolWikiLint, "id": page.ID},
		"answer":        {"tool": toolWikiAnswer, "page_ids": []any{page.ID}},
		"list":          {"tool": toolWikiList, "domain_id": theirs.ID},
		"write":         {"tool": toolWikiPut, "domain_id": theirs.ID, "path": "x.md", "title": "x", "body": "x"},
		"overwrite":     {"tool": toolWikiPut, "id": page.ID, "path": "pay.md", "title": "x", "body": "x"},
		"ingest source": {"tool": toolWikiIngest, "domain_id": theirs.ID, "content": "planted"},
	} {
		t.Run(name, func(t *testing.T) {
			tool := args["tool"].(string)
			delete(args, "tool")
			out, handled, err := f.handleWikiTool(c, mine, tool, args)
			if !handled || err == nil {
				t.Fatalf("handled=%v err=%v out=%#v", handled, err, out)
			}
		})
	}
	for _, path := range []string{"/memories/sources/" + src.ID, "/memories/wiki/" + page.ID} {
		if out, err := f.MemoryCommand(c, mine, map[string]any{"command": "view", "path": path}); err == nil {
			t.Fatalf("read %s of another domain: %#v", path, out)
		}
	}
	// A page may cite a source id of another domain, but never gets its content.
	cites, _, err := f.PutWikiPage(WikiPageInput{DomainID: mine.ID, Path: "copy.md", Title: "Copy", Body: "Salary 90000 [[cite:" + src.ID + "|90000]]"})
	if err != nil {
		t.Fatal(err)
	}
	sources, err := f.citedWikiSources(cites)
	if err != nil || len(sources) != 0 {
		t.Fatalf("sources = %#v, %v", sources, err)
	}
	// Its own domain still works, with or without the domain id.
	if _, _, err := f.handleWikiTool(model.Case{ID: "case-2", DomainID: theirs.ID}, theirs, toolWikiGet, map[string]any{"id": page.ID}); err != nil {
		t.Fatal(err)
	}
}

func TestReviewingAWikiPageNeedsAuthority(t *testing.T) {
	f := openWikiFactory(t)
	d := defineWikiDomain(t, f, model.GovernanceHumanGoverned)
	d.Authorities["reviewer"] = []string{"decide"}
	if err := f.save("domain", d.ID, d); err != nil {
		t.Fatal(err)
	}
	for id, role := range map[string]string{"clerk-1": "clerk", "reviewer-1": "reviewer"} {
		if err := f.RegisterPerson(model.Person{ID: id, Name: id, Authorities: []string{role}}); err != nil {
			t.Fatal(err)
		}
	}
	page, _, err := f.PutWikiPage(WikiPageInput{DomainID: d.ID, Path: "note.md", Title: "Note", Body: "Plain words."})
	if err != nil {
		t.Fatal(err)
	}
	for _, actor := range []string{"", "nobody", "clerk-1"} {
		if _, err := f.ReviewWikiPage(actor, page.ID, "accept"); err == nil {
			t.Fatalf("%q reviewed the page", actor)
		}
	}
	for _, actor := range []string{"owner-1", "reviewer-1"} {
		if _, err := f.ReviewWikiPage(actor, page.ID, "accept"); err != nil {
			t.Fatalf("%s: %v", actor, err)
		}
	}
}

func TestProposalSetRunsTheDoneGateBeforeDownstream(t *testing.T) {
	offline := providers.NewOffline()
	offline.DefaultAnswer = "yes"
	f, err := Open(filepath.Join(t.TempDir(), "set.db"), offline, clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	up := defineDoneDomain(t, f, model.GovernanceHybrid, &model.DoneCriteria{Checks: []model.DoneCheck{{
		ID: "acc", Kind: model.DoneCheckMetric, Metric: "holdout_accuracy", Operator: ">=", Value: ptrDone(0.90),
	}}})
	down := defineDoneDomain(t, f, model.GovernanceHybrid, nil)
	if _, err := f.SetPipelineLinks(up.ID, "owner-1", []model.PipelineLink{{ID: "to-down", DomainID: down.ID, When: "approved", FieldMap: map[string]string{"sku": "answer"}}}); err != nil {
		t.Fatal(err)
	}
	evidence := []InlineEvidence{{Name: "weight", Status: model.EvidencePresent, Value: 2, Source: "scale", Sensitivity: model.SensitivityInternal}}
	set, err := f.CreateProposalSet(CreateSetInput{DomainID: up.ID, Title: "pair", Members: []SetMemberInput{
		{ItemID: "fails", Evidence: evidence, Input: map[string]any{"holdout_accuracy": 0.5}},
		{ItemID: "passes", Evidence: evidence, Input: map[string]any{"holdout_accuracy": 0.95}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.DecideProposalSet(set.ID, "owner-1", "accept", "both", set.Version); err != nil {
		t.Fatal(err)
	}
	for i, want := range []struct {
		completed bool
		edges     int
	}{{false, 0}, {true, 1}} {
		c, err := f.getCase(set.CaseIDs[i])
		if err != nil {
			t.Fatal(err)
		}
		lineage, err := f.CaseLineage(c.ID)
		if err != nil {
			t.Fatal(err)
		}
		edges, _ := lineage["edges"].([]model.LineageEdge)
		if got := c.Condition == model.CaseCompleted; got != want.completed || len(edges) != want.edges {
			t.Errorf("member %s: condition=%s edges=%d, want completed=%v edges=%d", fmt.Sprint(c.Members), c.Condition, len(edges), want.completed, want.edges)
		}
	}
}
