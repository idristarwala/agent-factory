package store_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestStoreUncoveredSurface(t *testing.T) {
	t.Setenv("AGENT_FACTORY_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("AGENT_FACTORY_RETENTION_EVENTS", "24h")
	_ = store.RetentionFromEnv()
	_ = store.BindRequestTenant(context.Background())
	if kind, _, err := store.ParseStreamOffset("now"); err != nil || kind != "now" {
		t.Fatalf("offset %s %v", kind, err)
	}
	if _, err := store.EncodeStreamJSON(map[string]any{"ok": true}); err != nil {
		t.Fatal(err)
	}
	_ = store.MustJSON(map[string]any{"a": 1})
	_ = store.ParseTime("2026-12-31T00:00:00.000000000Z")
	_ = store.UnmarshalMap(`{"a":1}`)

	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		suffix := t.Name() + "-" + filepath.Base(dsn) + "-" + fmt.Sprintf("%d", time.Now().UnixNano())
		now := "2026-12-31T00:00:00.000000000Z"
		domainID := "dom-" + suffix
		caseID := "case-" + suffix
		propID := "prop-" + suffix

		if err := st.Put("proposal", propID, map[string]any{"id": propID, "case_id": caseID, "domain_id": domainID, "lesson_ids": []string{"les"}}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.All("proposal"); err != nil {
			t.Fatal(err)
		}
		if _, err := store.GetTyped[model.Proposal](st, "proposal", propID); err != nil {
			t.Fatal(err)
		}
		if _, err := store.FindTyped[model.Proposal](st, "proposal", "case_id", caseID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GroupCount("proposal", "domain_id", domainID); err != nil {
			t.Fatal(err)
		}
		decoded, err := store.Decode[model.Proposal](map[string]any{"id": propID, "case_id": caseID})
		if err != nil || decoded.ID != propID {
			t.Fatalf("decode %#v %v", decoded, err)
		}
		if err := st.PutPin(model.DecisionPin{ID: "pin-" + suffix, DomainID: domainID, SubjectID: caseID, Field: "price", Value: 1, ActorID: "owner", CreatedAt: now, Active: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetPin("pin-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ActivePin(domainID, caseID, "price"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListPins(domainID, true); err != nil {
			t.Fatal(err)
		}
		if err := st.Tx(func(tx *sql.Tx) error {
			return st.ReleasePinTx(tx, "pin-"+suffix, "owner", now)
		}); err != nil {
			t.Fatal(err)
		}

		if err := st.Tx(func(tx *sql.Tx) error {
			if err := st.PutProposalSetTx(tx, model.ProposalSet{ID: "set-" + suffix, DomainID: domainID, Title: "set", State: "open", Manifest: "{}", CreatedAt: now, Version: 1}); err != nil {
				return err
			}
			return st.PutProposalSetMemberTx(tx, "set-"+suffix, propID, caseID, 1)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetProposalSet("set-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListProposalSets(domainID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.SetIDForProposal(propID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutBulkPreview(model.BulkPreview{ID: "bp-" + suffix, ActorID: "owner", ContentHash: "h", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetBulkPreview("bp-" + suffix); err != nil {
			t.Fatal(err)
		}

		rsv, err := st.ReserveBudget(domainID, 1, 10)
		if err != nil {
			t.Fatal(err)
		}
		actual := 0.5
		if err := st.SettleBudget(rsv, &actual); err != nil {
			t.Fatal(err)
		}
		rsv2, err := st.ReserveBudget(domainID, 1, 10)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.ReleaseBudget(rsv2); err != nil {
			t.Fatal(err)
		}
		if err := st.RecordSpending(domainID, 0.1, 10); err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateBudgetLimit(domainID, 12); err != nil {
			t.Fatal(err)
		}

		if err := st.Tx(func(tx *sql.Tx) error {
			if err := st.InsertOpenMembers(tx, domainID, "order", caseID, []string{"m1"}); err != nil {
				return err
			}
			if err := st.RecordDecision(tx, propID, "dec-"+suffix); err != nil {
				return err
			}
			return st.CloseMembers(tx, caseID)
		}); err != nil {
			t.Fatal(err)
		}

		if err := st.Tx(func(tx *sql.Tx) error {
			return st.EnqueueWork(tx, model.WorkItem{ID: "work-" + suffix, CaseID: caseID, Kind: "propose", Status: "ready", CreatedAt: now})
		}); err != nil {
			t.Fatal(err)
		}
		claimed, err := st.ClaimWork("worker", "fence-"+suffix, now, "2099-01-01T00:00:00.000000000Z")
		if err != nil {
			t.Fatal(err)
		}
		if claimed != nil {
			if _, err := st.WorkFenceMatches(claimed.ID, "fence-"+suffix); err != nil {
				t.Fatal(err)
			}
			if _, err := st.RenewLease(claimed.ID, "fence-"+suffix, "2099-01-01T00:00:00.000000000Z"); err != nil {
				t.Fatal(err)
			}
			if _, err := st.HasOpenWork(caseID); err != nil {
				t.Fatal(err)
			}
			if _, err := st.LiveLeasedCases(now); err != nil {
				t.Fatal(err)
			}
			if _, err := st.CompleteWork(claimed.ID, "fence-"+suffix, map[string]any{"ok": true}); err != nil {
				t.Fatal(err)
			}
		}
		if err := st.RecoverLeases(now); err != nil {
			t.Fatal(err)
		}

		if _, _, err := st.InsertHypothesis(model.HypothesisRecord{ID: "hyp-" + suffix, DomainID: domainID, InvestigationID: "inv-" + suffix, Fingerprint: "fp-" + suffix, SnapshotHash: "snap", Status: "tried", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateHypothesis(model.HypothesisRecord{ID: "hyp-" + suffix, Status: "confirmed", UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetHypothesisByFingerprint(domainID, "snap", "fp-"+suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListHypotheses(domainID, "inv-"+suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.CountTriedHypotheses(domainID, "inv-"+suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutFinding(model.InvestigationFinding{ID: "find-" + suffix, InvestigationID: "inv-" + suffix, DomainID: domainID, Round: 1, AuthorID: "a", Kind: "note", ExecutionStatus: "ok", Body: "b", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListFindings("inv-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutRound(model.InvestigationRound{ID: "rnd-" + suffix, InvestigationID: "inv-" + suffix, Round: 1, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListRounds("inv-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutPartition(model.InvestigationPartition{ID: "part-" + suffix, InvestigationID: "inv-" + suffix, PartitionKey: "p1", Status: "pending", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListPartitions("inv-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.ClaimPartition("inv-"+suffix, "p1", "holder", "fence", time.Minute, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}

		if _, err := st.ListMemories(domainID, "", true, true); err != nil {
			t.Fatal(err)
		}
		if err := st.PutMemoryEmbedding(model.MemoryEmbedding{ID: "emb-" + suffix, DomainID: domainID, Vector: []float64{0.1}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetMemoryEmbedding("emb-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutMemoryRecall(model.MemoryRecall{ID: "rec-" + suffix, DomainID: domainID, CaseID: caseID, MemoryID: "mem", Source: "search", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListMemoryRecalls(caseID); err != nil {
			t.Fatal(err)
		}

		if err := st.PutCaseImage(model.ImageEvidence{ID: "img-" + suffix, CaseID: caseID, URL: "https://example.test/a.png"}, "", now); err != nil {
			t.Fatal(err)
		}
		if err := st.BindImagesToProposal(caseID, propID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListCaseImages(caseID); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.PutLineageEdge(model.LineageEdge{ID: "lin-" + suffix, RootCaseID: caseID, ParentCaseID: caseID, ChildCaseID: "child-" + suffix, LinkID: "link", FromDomainID: domainID, ToDomainID: domainID, HopDepth: 1, Trigger: "approve", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListLineageByRoot(caseID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListLineageByCase(caseID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutAddon(model.InstalledAddon{ID: "ad-" + suffix, Name: "pack-" + suffix, Version: "1", Checksum: "c", InstalledAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListAddons(); err != nil {
			t.Fatal(err)
		}
		if err := st.PutAddonPin(model.AddonPin{ID: "ap-" + suffix, DomainID: domainID, AddonName: "pack-" + suffix, Version: "1", PinnedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListAddonPins(domainID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddonPinCount("pack-"+suffix, "1"); err != nil {
			t.Fatal(err)
		}

		if err := st.PutEvalRun(model.EvalRun{ID: "ev-" + suffix, DomainID: domainID, Mode: "offline", Scorecard: map[string]any{"ok": true}, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetEvalRun("ev-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListEvalRuns(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutTrigger(model.InboundTrigger{ID: "tr-" + suffix, DomainID: domainID, Kind: "schedule", Enabled: true, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListTriggers(domainID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListDueScheduleTriggers(now); err != nil {
			t.Fatal(err)
		}

		if err := st.PutProveItRun(store.ProveItRun{ID: "pi-" + suffix, Kind: "baseline", Status: "done", Body: map[string]any{}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListProveItRuns("baseline"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutSealedHoldoutAccess(store.SealedHoldoutAccess{ID: "sh-" + suffix, DomainID: domainID, SplitID: "s", ActorID: "owner", Purpose: "eval", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListSealedHoldoutAccess(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutReleaseFreeze(store.ReleaseFreeze{ID: "rf-" + suffix, ReleaseID: "rel-" + suffix, ConfigHash: "h", Status: "frozen", Body: map[string]any{}, CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetReleaseFreeze("rel-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListReleaseFreezes(); err != nil {
			t.Fatal(err)
		}

		if err := st.PutBusinessValueRun(model.BusinessValueRun{ID: "bv-" + suffix, DatasetID: "ds", Method: "m", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListBusinessValueRuns("ds"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutReplicationGate(model.ReplicationGate{ID: "rg-" + suffix, DomainID: domainID, SubjectKind: "lesson", SubjectID: "les", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListEvaluatorLocks(""); err != nil {
			t.Fatal(err)
		}
		if err := st.PutTriageRun(model.TriageRun{ID: "tg-" + suffix, DomainID: domainID, Status: "done"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListTriageRuns(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutIntakeRecord(model.IntakeRecord{ID: "in-" + suffix, DomainID: domainID, SubjectKind: "case", SubjectID: caseID, Status: "open"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListIntakeRecords(domainID, ""); err != nil {
			t.Fatal(err)
		}
		if err := st.PutToolTrust(model.ToolTrustRecord{ID: "tt-" + suffix, DomainID: domainID, AgentID: "a", ToolName: "tool", Tier: "review"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListToolTrust(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutCriticReview(model.CriticReview{ID: "cr-" + suffix, CaseID: caseID, DomainID: domainID, Trigger: "cost"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListCriticReviews(caseID); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListReplicationGates("lesson", "les"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListWikiPages(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutWikiLintResult(model.WikiLintResult{ID: "wl-" + suffix, DomainID: domainID, PageID: "wp", Status: "ok", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListWikiLintResults(domainID, ""); err != nil {
			t.Fatal(err)
		}

		if _, _, err := st.EnsureStream("cov-"+suffix, "application/json", now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.AppendStream("cov-"+suffix, []byte(`{"n":1}`), model.StreamAppend{At: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.CloseStream("cov-"+suffix, now); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListStreamMessages("cov-"+suffix, 0, 10); err != nil {
			t.Fatal(err)
		}

		if err := st.StorePersonal("p-"+suffix, "secret"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeletePersonal("p-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.PersonalRemoved("p-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.SetMeta("k-"+suffix, "v"); err != nil {
			t.Fatal(err)
		}
		if err := st.PutConnectorSecret("mcp", "srv-"+suffix, "token", "plain"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListConnectorSecrets(); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteConnectorSecret("mcp", "srv-"+suffix, "token"); err != nil {
			t.Fatal(err)
		}
		if err := st.TouchAPIToken("missing", now); err != nil {
			t.Fatal(err)
		}
		if err := st.ReleaseLease("lease-"+suffix, "holder", "fence"); err != nil {
			t.Fatal(err)
		}
		if _, err := st.LastBoardSeq("cases/" + caseID); err != nil {
			t.Fatal(err)
		}
		ch, cancel := st.SubscribeNotify("work")
		cancel()
		_ = ch
		if err := st.ActivateConfiguration(model.Domain{ID: domainID}, model.Lesson{ID: "les-" + suffix, DomainID: domainID, Statement: "s", State: "active"}, model.Configuration{ID: "cfg-" + suffix, DomainID: domainID, CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		// The lesson that goes off changes together with the one that goes on, or not at all.
		old := model.Lesson{ID: "les-old-" + suffix, DomainID: domainID, Statement: "old", State: model.LessonPaused}
		broken := model.Configuration{ID: "cfg-broken-" + suffix, DomainID: domainID, CreatedAt: now, Models: map[string]any{"x": make(chan int)}}
		next := model.Lesson{ID: "les-next-" + suffix, DomainID: domainID, Statement: "next", State: model.LessonActive}
		if err := st.ActivateConfiguration(model.Domain{ID: domainID}, next, broken, old); err == nil {
			t.Fatal("a configuration that cannot be stored was activated")
		}
		for _, id := range []string{old.ID, next.ID} {
			if raw, err := st.Get("lesson", id); err != nil || raw != nil {
				t.Fatalf("%s changed without the configuration: %v %v", id, raw, err)
			}
		}
		if err := st.ActivateConfiguration(model.Domain{ID: domainID}, next, model.Configuration{ID: "cfg-next-" + suffix, DomainID: domainID, CreatedAt: now}, old); err != nil {
			t.Fatal(err)
		}
		if raw, err := st.Get("lesson", old.ID); err != nil || raw == nil || raw["state"] != string(model.LessonPaused) {
			t.Fatalf("the replaced lesson is %v: %v", raw, err)
		}
		if _, err := st.Retain(store.RetentionPolicy{EventsTTL: time.Hour, ArchiveDir: t.TempDir()}, time.Now().UTC()); err != nil {
			t.Fatal(err)
		}
		if err := st.Tx(func(tx *sql.Tx) error {
			if _, err := st.GetTxForUpdate(tx, "proposal", propID); err != nil {
				return err
			}
			if _, err := st.FindTx(tx, "proposal", "case_id", caseID); err != nil {
				return err
			}
			if _, err := st.ExecTx(tx, `SELECT 1`); err != nil {
				return err
			}
			if _, err := st.ActivePinTx(tx, domainID, caseID, "price"); err != nil {
				return err
			}
			if _, err := st.GetProposalSetTx(tx, "set-"+suffix); err != nil {
				return err
			}
			if _, err := st.SetIDForProposalTx(tx, propID); err != nil {
				return err
			}
			if err := st.PutTx(tx, "proposal", propID+"-b", map[string]any{"id": propID + "-b", "case_id": caseID, "domain_id": domainID}); err != nil {
				return err
			}
			if err := st.ReplaceProposalSetMemberTx(tx, "set-"+suffix, propID, propID+"-b", caseID, 1); err != nil {
				return err
			}
			if err := st.MarkBulkPreviewUsedTx(tx, "bp-"+suffix); err != nil {
				return err
			}
			if err := st.PutCaseImageTx(tx, model.ImageEvidence{ID: "img2-" + suffix, CaseID: caseID, URL: "https://example.test/b.png"}, propID, now); err != nil {
				return err
			}
			if err := st.PutTx(tx, "authorization", "auth-"+suffix, model.Authorization{ID: "auth-" + suffix, ActionID: "act", PreviewID: "prev", ContentHash: "hash", ActorID: "owner", ExpiresAt: "2099-01-01T00:00:00.000000000Z", CreatedAt: now}); err != nil {
				return err
			}
			if _, err := st.UseAuthorization(tx, "auth-"+suffix, "hash", now); err != nil {
				return err
			}
			if err := st.PutTx(tx, "permission", "perm-"+suffix, model.StandingPermission{ID: "perm-" + suffix, DomainID: domainID, Active: true, MaxAmount: 10, CreatedAt: now}); err != nil {
				return err
			}
			_, err := st.ConsumeStanding(tx, "perm-"+suffix, 1, now)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.Tx(func(tx *sql.Tx) error {
			return st.EnqueueWork(tx, model.WorkItem{ID: "work2-" + suffix, CaseID: caseID, Kind: "propose", Status: "ready", CreatedAt: now})
		}); err != nil {
			t.Fatal(err)
		}
		claimed2, err := st.ClaimWork("worker", "fence2-"+suffix, now, "2099-01-01T00:00:00.000000000Z")
		if err != nil {
			t.Fatal(err)
		}
		if claimed2 != nil {
			if err := st.FailWork(claimed2.ID, "fence2-"+suffix, now); err != nil {
				t.Fatal(err)
			}
			claimed3, err := st.ClaimWork("worker", "fence3-"+suffix, now, "2099-01-01T00:00:00.000000000Z")
			if err != nil {
				t.Fatal(err)
			}
			if claimed3 != nil {
				if _, err := st.CompleteWork(claimed3.ID, "fence3-"+suffix, map[string]any{"ok": true}); err != nil {
					t.Fatal(err)
				}
			}
		}
		if err := st.CompletePartition(model.InvestigationPartition{ID: "part-" + suffix, InvestigationID: "inv-" + suffix, PartitionKey: "p1", Status: "done", UpdatedAt: now}, "fence"); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteMemory("mem-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteAddonPin(domainID, "pack-"+suffix); err != nil {
			t.Fatal(err)
		}
		if _, _, err := st.PutTriggerRun(model.TriggerRun{ID: "trun-" + suffix, TriggerID: "tr-" + suffix, DomainID: domainID, IdempotencyKey: "k", Status: "ok", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateTriggerRun(model.TriggerRun{ID: "trun-" + suffix, Status: "done"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListTriggerRuns(domainID, "tr-"+suffix, 10); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ClaimScheduleFire("tr-"+suffix, "win", now); err != nil {
			t.Fatal(err)
		}
		if err := st.PutPublicSubmission(model.PublicSubmission{ID: "ps-" + suffix, Benchmark: "b", Status: "local", CreatedAt: now, UpdatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetPublicSubmission("ps-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.PutChallengePack(model.ChallengePackRecord{ID: "cpk-" + suffix, Name: "pack", Path: "/p", Status: "ready"}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetChallengePack("cpk-" + suffix); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListChallengePacks(); err != nil {
			t.Fatal(err)
		}
		if err := st.PutTierChange(model.ToolTierChange{ID: "tc-" + suffix, DomainID: domainID, AgentID: "a", ToolName: "tool", FromTier: "review", ToTier: "auto", Reason: "ok", CreatedAt: now}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.ListTierChanges(domainID); err != nil {
			t.Fatal(err)
		}
		if err := st.PutDoneEvaluation(model.DoneEvaluation{ID: "de-" + suffix, DomainID: domainID, SubjectKind: "case", SubjectID: caseID}); err != nil {
			t.Fatal(err)
		}
		if _, err := st.GetDoneEvaluation("de-" + suffix); err != nil {
			t.Fatal(err)
		}
		if err := st.Backup(filepath.Join(t.TempDir(), "backup.db")); err != nil && filepath.Ext(dsn) == ".db" {
			t.Fatal(err)
		}
		if _, _, err := store.ParseStreamOffset("-1"); err != nil {
			t.Fatal(err)
		}
		if _, _, err := store.ParseStreamOffset("3"); err != nil {
			t.Fatal(err)
		}
		_ = st.Close()
	}
}
