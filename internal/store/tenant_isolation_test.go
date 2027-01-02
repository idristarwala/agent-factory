package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func modelAddon(id string) model.InstalledAddon {
	return model.InstalledAddon{ID: id, Name: "pack", Version: "1.0.0", Checksum: "abc", InstalledAt: "2026-01-01T00:00:00.000000000Z"}
}

func TestNoGoroutineTenantLookupsRemain(t *testing.T) {
	raw, err := os.ReadFile("tenant.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	for _, banned := range []string{"runtime.Stack", "goroutineID", "requestTenants"} {
		if strings.Contains(text, banned) {
			t.Fatalf("tenant isolation still uses %s", banned)
		}
	}
}

func TestChildGoroutineKeepsBoundTenant(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		ctx := store.WithTenant(context.Background(), "tenant-a")
		scoped := st.For(ctx)
		done := make(chan string, 1)
		go func() {
			done <- scoped.CurrentTenant()
		}()
		if got := <-done; got != "tenant-a" {
			t.Fatalf("%s child goroutine tenant=%q, want tenant-a", dsn, got)
		}
		_ = st.Close()
	}
}

func TestTenantsCannotOverwriteSharedRecordIDs(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		if err := a.Put("case", "shared", map[string]any{"id": "shared", "owner": "a"}); err != nil {
			t.Fatal(err)
		}
		if err := b.Put("case", "shared", map[string]any{"id": "shared", "owner": "b"}); err != nil {
			t.Fatal(err)
		}
		got, err := a.Get("case", "shared")
		if err != nil || got == nil || got["owner"] != "a" {
			t.Fatalf("%s tenant A record lost: %#v %v", dsn, got, err)
		}
		other, err := b.Get("case", "shared")
		if err != nil || other == nil || other["owner"] != "b" {
			t.Fatalf("%s tenant B record missing: %#v %v", dsn, other, err)
		}
		_ = st.Close()
	}
}

func TestTenantsCannotShareDurableStreamEvents(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		streamID := "events-" + t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		if _, _, err := a.EnsureStream(streamID, "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		got, err := b.GetStream(streamID)
		if err != nil {
			t.Fatal(err)
		}
		if got != nil {
			t.Fatalf("%s tenant B saw tenant A stream: %#v", dsn, got)
		}
		if _, _, err := b.EnsureStream(streamID, "application/json", "2026-12-29T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}

func TestTenantsCannotDeleteEachOthersAddonsOrClaims(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		if err := a.PutAddon(modelAddon("addon-a")); err != nil {
			t.Fatal(err)
		}
		if err := b.DeleteAddon("pack", "1.0.0"); err != nil {
			t.Fatal(err)
		}
		got, err := a.GetAddon("pack", "1.0.0")
		if err != nil || got == nil {
			t.Fatalf("%s tenant A addon deleted by tenant B: %#v %v", dsn, got, err)
		}
		if err := a.PutReviewClaim(store.ReviewClaim{CaseID: "case-shared", ClaimedBy: "ann", ClaimedUntil: "2099-01-01T00:00:00.000000000Z", ClaimedAt: "2026-01-01T00:00:00.000000000Z"}); err != nil {
			t.Fatal(err)
		}
		if err := b.DeleteReviewClaim("case-shared"); err != nil {
			t.Fatal(err)
		}
		claim, err := a.GetReviewClaim("case-shared")
		if err != nil || claim == nil || claim.ClaimedBy != "ann" {
			t.Fatalf("%s tenant A claim deleted by tenant B: %#v %v", dsn, claim, err)
		}
		tokens, err := b.ListAPITokens("")
		if err != nil {
			t.Fatal(err)
		}
		if err := a.PutAPIToken(store.APIToken{ID: "tok-shared", ActorID: "owner", Name: "a", TokenHash: "hash-shared-a", CreatedAt: "2026-01-01T00:00:00.000000000Z", TenantID: "tenant-a"}); err != nil {
			t.Fatal(err)
		}
		leaked, err := b.GetAPIToken("tok-shared")
		if err != nil || leaked != nil {
			t.Fatalf("%s token leaked %#v %v", dsn, leaked, err)
		}
		listed, err := b.ListAPITokens("")
		if err != nil {
			t.Fatal(err)
		}
		if len(listed) != len(tokens) {
			t.Fatalf("%s tenant B listed tenant A tokens: %#v", dsn, listed)
		}
		_ = st.Close()
	}
}

func TestDefaultEmptyTenantIsolatedFromNamedTenant(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		empty := st.For(store.WithTenant(context.Background(), ""))
		named := st.For(store.WithTenant(context.Background(), "tenant-a"))
		now := "2026-12-31T00:00:00.000000000Z"
		domainID := "dom-" + suffix
		lessonID := "les-" + suffix
		propID := "prop-" + suffix
		evalID := "eval-" + suffix
		trigID := "trg-" + suffix
		pinID := "pin-" + suffix
		setID := "set-" + suffix
		tokID := "tok-" + suffix
		caseID := "case-" + suffix
		workID := "work-" + suffix

		if err := named.Put("proposal", propID, map[string]any{"id": propID, "case_id": caseID, "lesson_ids": []string{lessonID}}); err != nil {
			t.Fatal(err)
		}
		got, err := empty.ListLessonUsage(lessonID)
		if err != nil || len(got) != 0 {
			t.Fatalf("%s empty tenant saw named lesson usage %#v %v", dsn, got, err)
		}
		if err := empty.Put("proposal", propID, map[string]any{"id": propID, "case_id": "case-empty", "lesson_ids": []string{lessonID}}); err != nil {
			t.Fatal(err)
		}
		namedUsage, err := named.ListLessonUsage(lessonID)
		if err != nil || len(namedUsage) != 1 || namedUsage[0].CaseID != caseID {
			t.Fatalf("%s named tenant usage changed %#v %v", dsn, namedUsage, err)
		}

		if err := named.PutEvalRun(model.EvalRun{ID: evalID, DomainID: domainID, Mode: "offline", Scorecard: map[string]any{"ok": true}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if run, err := empty.GetEvalRun(evalID); err != nil || run != nil {
			t.Fatalf("%s empty tenant read named eval %#v %v", dsn, run, err)
		}
		listed, err := empty.ListEvalRuns(domainID)
		if err != nil || len(listed) != 0 {
			t.Fatalf("%s empty tenant listed named evals %#v %v", dsn, listed, err)
		}

		if err := named.PutTrigger(model.InboundTrigger{ID: trigID, DomainID: domainID, Kind: "schedule", Enabled: true, NextRunAt: now, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		triggers, err := empty.ListTriggers(domainID)
		if err != nil || len(triggers) != 0 {
			t.Fatalf("%s empty tenant listed named triggers %#v %v", dsn, triggers, err)
		}
		due, err := empty.ListDueScheduleTriggers(now)
		if err != nil {
			t.Fatal(err)
		}
		for _, tr := range due {
			if tr.ID == trigID {
				t.Fatalf("%s empty tenant saw named due trigger", dsn)
			}
		}

		if err := named.PutPin(model.DecisionPin{ID: pinID, DomainID: domainID, SubjectID: caseID, Field: "answer", Value: "a", ActorID: "owner", CreatedAt: now, Active: true}); err != nil {
			t.Fatal(err)
		}
		pins, err := empty.ListPins(domainID, true)
		if err != nil || len(pins) != 0 {
			t.Fatalf("%s empty tenant listed named pins %#v %v", dsn, pins, err)
		}
		if err := named.Tx(func(tx *sql.Tx) error {
			return named.PutProposalSetTx(tx, model.ProposalSet{ID: setID, DomainID: domainID, Title: "set", State: "open", Manifest: "{}", CreatedAt: now, Version: 1})
		}); err != nil {
			t.Fatal(err)
		}
		sets, err := empty.ListProposalSets(domainID)
		if err != nil || len(sets) != 0 {
			t.Fatalf("%s empty tenant listed named sets %#v %v", dsn, sets, err)
		}

		if err := named.PutAPIToken(store.APIToken{ID: tokID, ActorID: "owner", Name: "a", TokenHash: "hash-" + suffix, CreatedAt: now, TenantID: "tenant-a"}); err != nil {
			t.Fatal(err)
		}
		tokens, err := empty.ListAPITokens("")
		if err != nil {
			t.Fatal(err)
		}
		for _, tok := range tokens {
			if tok.ID == tokID {
				t.Fatalf("%s empty tenant listed named token", dsn)
			}
		}
		if err := empty.TouchAPIToken(tokID, "2099-01-01T00:00:00.000000000Z"); err != nil {
			t.Fatal(err)
		}
		kept, err := named.GetAPIToken(tokID)
		if err != nil || kept == nil || kept.LastUsedAt == "2099-01-01T00:00:00.000000000Z" {
			t.Fatalf("%s empty tenant touched named token %#v %v", dsn, kept, err)
		}

		if err := named.PutAddonPin(model.AddonPin{ID: "ap-" + suffix, DomainID: domainID, AddonName: "pack-" + suffix, Version: "1", PinnedAt: now}); err != nil {
			t.Fatal(err)
		}
		n, err := empty.AddonPinCount("pack-"+suffix, "1")
		if err != nil || n != 0 {
			t.Fatalf("%s empty tenant counted named pins %d %v", dsn, n, err)
		}
		if err := empty.DeleteAddonPin(domainID, "pack-"+suffix); err != nil {
			t.Fatal(err)
		}
		n, err = named.AddonPinCount("pack-"+suffix, "1")
		if err != nil || n != 1 {
			t.Fatalf("%s empty tenant deleted named pin %d %v", dsn, n, err)
		}

		if _, err := named.AppendBoardMessage(model.CaseBoardMessage{ID: "bm-" + suffix, CaseID: caseID, AuthorID: "owner", AuthorRole: "owner", Kind: "finding", Body: "secret", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		board, err := empty.ListBoardMessages(caseID)
		if err != nil || len(board) != 0 {
			t.Fatalf("%s empty tenant listed named board %#v %v", dsn, board, err)
		}
		count, err := empty.BoardMessageCount(caseID)
		if err != nil || count != 0 {
			t.Fatalf("%s empty tenant counted named board %d %v", dsn, count, err)
		}

		if err := named.Tx(func(tx *sql.Tx) error {
			return named.EnqueueWork(tx, model.WorkItem{ID: workID, CaseID: caseID, Kind: "propose", Status: "ready", CreatedAt: now})
		}); err != nil {
			t.Fatal(err)
		}
		queue, err := empty.ListWorkQueue("ready", 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range queue {
			if item.ID == workID {
				t.Fatalf("%s empty tenant listed named work", dsn)
			}
		}
		open, err := empty.HasOpenWork(caseID)
		if err != nil || open {
			t.Fatalf("%s empty tenant saw named open work %v %v", dsn, open, err)
		}
		claimed, err := empty.ClaimWork("worker", "fence-"+suffix, now, "2099-01-01T00:00:00.000000000Z")
		if err != nil {
			t.Fatal(err)
		}
		if claimed != nil && claimed.ID == workID {
			t.Fatalf("%s empty tenant claimed named work", dsn)
		}
		still, err := named.ListWorkQueue("ready", 50, 0)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for _, item := range still {
			if item.ID == workID {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s named work disappeared %#v", dsn, still)
		}
		_ = st.Close()
	}
}

func TestBodyTenantIDCannotRetargetLiveWrites(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		a := st.For(store.WithTenant(context.Background(), "tenant-a"))
		b := st.For(store.WithTenant(context.Background(), "tenant-b"))
		caseID := "c1-" + suffix
		propID := "p1-" + suffix
		lessonID := "les-" + suffix
		eventMark := "evt-" + suffix

		if err := b.Put("case", caseID, map[string]any{"id": caseID, "owner": "b"}); err != nil {
			t.Fatal(err)
		}
		if err := a.Put("case", caseID, map[string]any{"id": caseID, "tenant_id": "tenant-b", "owner": "hijack"}); err == nil {
			t.Fatalf("%s Put with a foreign body tenant_id succeeded", dsn)
		}
		kept, err := b.Get("case", caseID)
		if err != nil || kept == nil || kept["owner"] != "b" {
			t.Fatalf("%s tenant B record overwritten: %#v %v", dsn, kept, err)
		}
		leaked, err := a.Get("case", caseID)
		if err != nil || leaked != nil {
			t.Fatalf("%s tenant A created a foreign-tenant record: %#v %v", dsn, leaked, err)
		}

		if err := a.Put("proposal", propID, map[string]any{
			"id": propID, "case_id": caseID, "tenant_id": "tenant-b", "lesson_ids": []string{lessonID},
		}); err == nil {
			t.Fatalf("%s Put proposal with a foreign body tenant_id succeeded", dsn)
		}
		usage, err := b.ListLessonUsage(lessonID)
		if err != nil || len(usage) != 0 {
			t.Fatalf("%s Put wrote tenant B lesson_usage: %#v %v", dsn, usage, err)
		}

		if err := a.Tx(func(tx *sql.Tx) error {
			return a.PutTx(tx, "proposal", propID, map[string]any{
				"id": propID, "case_id": caseID, "tenant_id": "tenant-b", "lesson_ids": []string{lessonID},
			})
		}); err == nil {
			t.Fatalf("%s PutTx with a foreign body tenant_id succeeded", dsn)
		}
		usage, err = b.ListLessonUsage(lessonID)
		if err != nil || len(usage) != 0 {
			t.Fatalf("%s PutTx wrote tenant B lesson_usage: %#v %v", dsn, usage, err)
		}
		if got, err := b.Get("proposal", propID); err != nil || got != nil {
			t.Fatalf("%s PutTx created tenant B proposal: %#v %v", dsn, got, err)
		}

		if err := a.AppendEvent("2026-01-01T00:00:00.000000000Z", "created", map[string]any{
			"id": eventMark, "tenant_id": "tenant-b",
		}); err == nil {
			t.Fatalf("%s AppendEvent with a foreign body tenant_id succeeded", dsn)
		}
		events, err := b.Events()
		if err != nil {
			t.Fatal(err)
		}
		for _, ev := range events {
			if ev.Body["id"] == eventMark {
				t.Fatalf("%s AppendEvent wrote tenant B event: %#v", dsn, ev)
			}
		}

		if err := a.Put("case", caseID+"-ok", map[string]any{"id": caseID + "-ok", "tenant_id": "tenant-a", "owner": "a"}); err != nil {
			t.Fatalf("%s matching body tenant_id refused: %v", dsn, err)
		}
		_ = st.Close()
	}
}
