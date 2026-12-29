package engine

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/providers"
	"github.com/idristarwala/agent-factory/internal/store"
)

func openWikiFactory(t *testing.T) *Factory {
	t.Helper()
	f, err := Open(filepath.Join(t.TempDir(), "wiki.db"), providers.NewOffline(), clock.NewFrozen())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func defineWikiDomain(t *testing.T, f *Factory, mode string) model.Domain {
	t.Helper()
	d, _, err := f.Define(DefineInput{
		Goal: "Summarize source records", Examples: []map[string]any{{"id": "item-1"}},
		Authorities:    map[string][]string{"owner": {"decide", "act", "policy"}},
		People:         []model.Person{{ID: "owner-1", Name: "Owner", Authorities: []string{"owner", "decide", "policy"}}},
		AllowedAnswers: []string{"yes", "no"}, AllowedActions: []string{"mark"},
		CaseDefinition: "item", Risk: "low", SpendingLimit: 50, HMax: 0.05,
		ExpertTimeLimit: 20, CannotAnswerScore: 0, PersonMustDecideScore: 1,
		RandomReviewRate: Float64Ptr(-1), GovernanceMode: mode, MaxAttempts: 2,
		Memory: model.MemoryConfig{Enabled: true, GovernanceMode: mode},
	})
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestWikiSourceImmutableAndHashed(t *testing.T) {
	f := openWikiFactory(t)
	d := defineWikiDomain(t, f, model.GovernanceHybrid)
	src, err := f.IngestWikiSource(WikiSourceInput{DomainID: d.ID, Kind: model.WikiSourceDocument, Content: "Invoice total 42.50 for Alice Chen on 2026-03-15"})
	if err != nil {
		t.Fatal(err)
	}
	if src.ContentHash == "" || src.ContentHash != wikiContentHash(src.Content) {
		t.Fatalf("hash %#v", src)
	}
	again, err := f.IngestWikiSource(WikiSourceInput{DomainID: d.ID, Content: src.Content})
	if err != nil || again.ID != src.ID {
		t.Fatalf("idempotent ingest %#v %v", again, err)
	}
	if err := f.ModifyWikiSource(src.ID, "changed"); err == nil || !strings.Contains(err.Error(), "immutable") {
		t.Fatalf("modify %v", err)
	}
}

func TestWikiValidatorCitedUncitedMismatchAndDates(t *testing.T) {
	src := model.WikiSource{ID: "src-1", Content: "Alice Chen paid 42.50 on 2026-03-15. Backup date March 16, 2026 (2026-03-16)."}
	sources := map[string]model.WikiSource{"src-1": src}

	clean := "Alice Chen [[cite:src-1|Alice Chen]] paid 42.50 [[cite:src-1|42.50]] on March 15, 2026 [[cite:src-1|2026-03-15]]."
	_, findings := LintWikiText(clean, sources)
	if len(findings) != 0 {
		t.Fatalf("cited page findings %#v", findings)
	}

	uncited := "Alice Chen paid 42.50 on 03/15/2026."
	_, findings = LintWikiText(uncited, sources)
	if !hasWikiFinding(findings, model.WikiClaimName, "Alice Chen", model.WikiLintUncited) {
		t.Fatalf("expected uncited name %#v", findings)
	}
	if !hasWikiFinding(findings, model.WikiClaimNumber, "42.50", model.WikiLintUncited) {
		t.Fatalf("expected uncited number %#v", findings)
	}
	if !hasWikiFinding(findings, model.WikiClaimDate, "03/15/2026", model.WikiLintUncited) {
		t.Fatalf("expected uncited date %#v", findings)
	}

	mismatch := "Paid 99.00 [[cite:src-1|42.50]] on 15.03.2026 [[cite:src-1|2026-03-16]] for Bob Stone [[cite:src-1|Alice Chen]]."
	_, findings = LintWikiText(mismatch, sources)
	if !hasWikiFinding(findings, model.WikiClaimNumber, "99.00", model.WikiLintMismatch) {
		t.Fatalf("expected mismatched number %#v", findings)
	}
	if !hasWikiFinding(findings, model.WikiClaimDate, "15.03.2026", model.WikiLintMismatch) {
		t.Fatalf("expected mismatched date %#v", findings)
	}
	if !hasWikiFinding(findings, model.WikiClaimName, "Bob Stone", model.WikiLintMismatch) {
		t.Fatalf("expected mismatched name %#v", findings)
	}

	formats := []string{
		"Shipped 2026-03-15 [[cite:src-1|2026-03-15]]",
		"Shipped 03/15/2026 [[cite:src-1|2026-03-15]]",
		"Shipped 15.03.2026 [[cite:src-1|2026-03-15]]",
		"Shipped March 15, 2026 [[cite:src-1|2026-03-15]]",
		"Shipped 15 March 2026 [[cite:src-1|2026-03-15]]",
	}
	for _, body := range formats {
		_, findings = LintWikiText(body, sources)
		if len(findings) != 0 {
			t.Fatalf("date format %q findings %#v", body, findings)
		}
	}
}

func TestWikiFlaggedClaimsMarkAnswersUnverified(t *testing.T) {
	f := openWikiFactory(t)
	d := defineWikiDomain(t, f, model.GovernanceAutonomous)
	src, err := f.IngestWikiSource(WikiSourceInput{DomainID: d.ID, Content: "Alice Chen paid 42.50 on 2026-03-15"})
	if err != nil {
		t.Fatal(err)
	}
	page, lint, err := f.PutWikiPage(WikiPageInput{
		DomainID: d.ID, Path: "orders.md", Title: "Orders",
		Body: "Alice Chen paid 42.50 on 2026-03-15",
	})
	if err != nil {
		t.Fatal(err)
	}
	if lint.Status != "flagged" || page.LintStatus != "flagged" {
		t.Fatalf("expected flagged lint %#v %#v", page, lint)
	}
	answer, err := f.WikiAnswer(WikiAnswerInput{DomainID: d.ID, PageIDs: []string{page.ID}, Question: "Who paid?"})
	if err != nil {
		t.Fatal(err)
	}
	if !answer.Unverified || len(answer.FlaggedClaims) == 0 {
		t.Fatalf("expected unverified answer %#v", answer)
	}
	if len(answer.Sources) != 0 && answer.Sources[0].ID != src.ID {
		t.Fatalf("sources %#v", answer.Sources)
	}

	clean, cleanLint, err := f.PutWikiPage(WikiPageInput{
		DomainID: d.ID, Path: "orders.md", Title: "Orders",
		Body: "Alice Chen [[cite:" + src.ID + "|Alice Chen]] paid 42.50 [[cite:" + src.ID + "|42.50]] on 2026-03-15 [[cite:" + src.ID + "|2026-03-15]].",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleanLint.Status != "clean" {
		t.Fatalf("clean lint %#v", cleanLint)
	}
	verified, err := f.WikiAnswer(WikiAnswerInput{DomainID: d.ID, PageIDs: []string{clean.ID}})
	if err != nil {
		t.Fatal(err)
	}
	if verified.Unverified {
		t.Fatalf("clean answer marked unverified %#v", verified)
	}
	if len(verified.Sources) != 1 || verified.Sources[0].Content != src.Content {
		t.Fatalf("cited source missing %#v", verified.Sources)
	}
}

func TestWikiGovernanceModes(t *testing.T) {
	for _, mode := range []string{model.GovernanceAutonomous, model.GovernanceHybrid, model.GovernanceHumanGoverned} {
		f := openWikiFactory(t)
		d := defineWikiDomain(t, f, mode)
		src, err := f.IngestWikiSource(WikiSourceInput{DomainID: d.ID, Content: "Lot 7 closed on 2026-04-01"})
		if err != nil {
			t.Fatal(err)
		}
		page, _, err := f.PutWikiPage(WikiPageInput{
			DomainID: d.ID, Path: "lots.md", Title: "Lots",
			Body: "Lot 7 [[cite:" + src.ID + "|Lot 7]] closed on 2026-04-01 [[cite:" + src.ID + "|2026-04-01]].",
		})
		if err != nil {
			t.Fatalf("%s write %v", mode, err)
		}
		if mode == model.GovernanceHumanGoverned && page.Status != model.WikiPagePendingReview {
			t.Fatalf("%s status %s", mode, page.Status)
		}
		if mode != model.GovernanceHumanGoverned && page.Status == model.WikiPagePendingReview {
			t.Fatalf("%s unexpectedly pending", mode)
		}
	}
}

func TestWikiMemoryAndTenantIsolation(t *testing.T) {
	f := openWikiFactory(t)
	d := defineWikiDomain(t, f, model.GovernanceHybrid)
	src, err := f.IngestWikiSource(WikiSourceInput{DomainID: d.ID, Content: "raw transcript 12"})
	if err != nil {
		t.Fatal(err)
	}
	c := model.Case{ID: "case-1", DomainID: d.ID}
	if _, err := f.MemoryCommand(c, d, map[string]any{"command": "create", "path": "/memories/wiki/notes.md", "file_text": "Count 12 [[cite:" + src.ID + "|12]]"}); err != nil {
		t.Fatal(err)
	}
	view, err := f.MemoryCommand(c, d, map[string]any{"command": "view", "path": "/memories/sources/" + src.ID})
	if err != nil {
		t.Fatal(err)
	}
	if view.(map[string]any)["content"] != src.Content {
		t.Fatalf("source view %#v", view)
	}
	if _, err := f.MemoryCommand(c, d, map[string]any{"command": "str_replace", "path": "/memories/sources/" + src.ID, "old_str": "12", "new_str": "13"}); err == nil {
		t.Fatal("expected source memory modify refusal")
	}

	other := f.WithTenant(store.WithTenant(nil, "tenant-b"))
	if _, err := other.GetWikiSource(src.ID); err == nil {
		t.Fatal("tenant b should not read tenant a source")
	}
}

func hasWikiFinding(findings []model.WikiLintFinding, kind, claim, reason string) bool {
	for _, item := range findings {
		if item.Kind == kind && item.Claim == claim && item.Reason == reason {
			return true
		}
	}
	return false
}
