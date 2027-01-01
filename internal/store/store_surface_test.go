package store_test

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestStoreSurfaceRoundTrip(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		domainID := "dom-" + suffix
		now := "2026-12-31T00:00:00.000000000Z"

		if err := st.Ping(context.Background()); err != nil {
			t.Fatal(err)
		}
		if _, err := st.MigrationStatus(); err != nil {
			t.Fatal(err)
		}
		if err := st.Put("case", "case-"+suffix, map[string]any{"id": "case-" + suffix, "domain_id": domainID, "condition": "open", "created_at": now}); err != nil {
			t.Fatal(err)
		}
		if n, err := st.Count("case"); err != nil || n < 1 {
			t.Fatalf("count %d %v", n, err)
		}
		if _, err := st.CountWhere("case", []store.FieldFilter{{Field: "domain_id", Value: domainID}}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListAfter("case", "", 10); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Find("case", "domain_id", domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.AppendEvent(now, "created", map[string]any{"id": suffix}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Events(); err != nil {
			t.Fatal(err)
		}
		if err := st.PutCredential("actor-"+suffix, "hash-"+suffix, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.HasCredential("actor-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CredentialCount(); err != nil {
			t.Fatal(err)
		}
		if err := st.PutSession("ses-"+suffix, "actor-"+suffix, "tok", "2099-01-01T00:00:00.000000000Z", now); err != nil {
			t.Fatal(err)
		}
		if _, _, _, err := st.GetSession("ses-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutGovernance("k-"+suffix, "v"); err != nil {
			t.Fatal(err)
		}
		if got, err := st.GetGovernance("k-" + suffix); err != nil || got != "v" {
			t.Fatalf("governance %q %v", got, err)
		}
		if _, err := st.ReserveBudget("dom-"+suffix, 1, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := st.BudgetSnapshot("dom-"+suffix, 10); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordUsage("use-"+suffix, domainID, "worker", 1, 1, 0, 2, 0.1, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UsageTotals(domainID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.UsageByDomainRole(); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.WorkQueueStats(time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.CountActiveLessons(); err != nil {
			t.Fatal(err)
		}
		lease, ok, err := st.AcquireLease("lease-"+suffix, "holder", "fence", time.Minute, time.Now().UTC())
		if err != nil || !ok || lease.Name == "" {
			t.Fatalf("lease %#v %v %v", lease, ok, err)
		}
		if _, err := st.GetLease("lease-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutMemory(model.MemoryRecord{ID: "mem-" + suffix, DomainID: domainID, Path: "/a", Kind: "note", Body: "hi", TrustTier: "quarantine", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetMemory("mem-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetMemoryByPath(domainID, "/a"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutAntiPrecedent(model.AntiPrecedent{ID: "anti-" + suffix, DomainID: domainID, CaseID: "case-" + suffix, ProposalID: "prop", RejectedValue: "x", Rationale: "no", ActorID: "owner", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListAntiPrecedents(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.InsertWikiSource(model.WikiSource{ID: "ws-" + suffix, DomainID: domainID, Kind: "note", Content: "hi", ContentHash: "h-" + suffix, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetWikiSource("ws-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetWikiSourceByHash(domainID, "h-"+suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutWikiPage(model.WikiPage{ID: "wp-" + suffix, DomainID: domainID, Path: "/p", Title: "t", Body: "b", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetWikiPage("wp-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetWikiPageByPath(domainID, "/p"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutDeferred(model.DeferredToolRequest{ID: "def-" + suffix, CaseID: "case-" + suffix, RunID: "run", Turn: 1, ToolName: "tool", Kind: "approval", Status: "pending", Request: map[string]any{"n": 1}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetDeferred("def-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListDeferred("pending", "case-"+suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutCheckpoint(model.StepCheckpoint{ID: "cp-" + suffix, CaseID: "case-" + suffix, RunID: "run", Turn: 1, Step: 1, Kind: "llm", Status: "completed", Payload: map[string]any{"ok": true}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetCheckpoint("case-"+suffix, "run", 1, 1, "llm"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListCheckpoints("case-"+suffix, "run"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.LatestRunID("case-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutReviewClaim(store.ReviewClaim{CaseID: "case-" + suffix, ClaimedBy: "ann", ClaimedUntil: "2099-01-01T00:00:00.000000000Z", ClaimedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListReviewClaims(); err != nil {
			t.Fatal(err)
		}
		if err := st.PutForceOverride(store.ForceOverride{ID: "fo-" + suffix, Kind: "force", SubjectID: "case-" + suffix, DomainID: domainID, ActorID: "ann", Signature: "sig", Reason: "why", Payload: "{}", Status: "pending", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListForceOverrides("pending"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListWorkQueue("", 10, 0); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.PendingProposals(10, 0, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteSession("ses-" + suffix); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}
