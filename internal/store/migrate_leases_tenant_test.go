package store_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/store"
)

func TestPostgresMigrationLockUsesOneConnection(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	errCh := make(chan error, 2)
	for i := 0; i < 2; i++ {
		go func() {
			st, err := store.Open(dsn)
			if err != nil {
				errCh <- err
				return
			}
			defer st.Close()
			_, err = st.MigrationStatus()
			errCh <- err
		}()
	}
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatal(err)
		}
	}
}

func TestVersionedMigrateStatusRollback(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		status, err := st.MigrationStatus()
		if err != nil {
			t.Fatal(err)
		}
		if status.CurrentVersion != store.CurrentSchemaVersion || len(status.Pending) != 0 {
			t.Fatalf("%s status %#v", dsn, status)
		}
		if err := st.Rollback(13); err != nil {
			t.Fatalf("%s rollback: %v", dsn, err)
		}
		status, err = st.MigrationStatus()
		if err != nil {
			t.Fatal(err)
		}
		if status.CurrentVersion != "13" {
			t.Fatalf("%s after rollback %#v", dsn, status)
		}
		if err := st.Migrate(); err != nil {
			t.Fatalf("%s migrate: %v", dsn, err)
		}
		status, err = st.MigrationStatus()
		if err != nil {
			t.Fatal(err)
		}
		if status.CurrentVersion != store.CurrentSchemaVersion || len(status.Pending) != 0 {
			t.Fatalf("%s remigrate %#v", dsn, status)
		}
		_ = st.Close()
	}
}

func TestSchedulerLeaseAcquireHeartbeatAndTakeover(t *testing.T) {
	for _, dsn := range backends(t) {
		st, err := store.Open(dsn)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Date(2026, 12, 28, 12, 0, 0, 0, time.UTC)
		first, held, err := st.AcquireLease("scheduler", "node-a", "fence-a", 2*time.Second, now)
		if err != nil || !held || first.Holder != "node-a" {
			t.Fatalf("%s first %#v held=%v err=%v", dsn, first, held, err)
		}
		second, held, err := st.AcquireLease("scheduler", "node-b", "fence-b", 2*time.Second, now.Add(500*time.Millisecond))
		if err != nil || held || second.Holder != "node-a" {
			t.Fatalf("%s second should lose %#v held=%v err=%v", dsn, second, held, err)
		}
		ok, err := st.HeartbeatLease("scheduler", "node-a", "fence-a", 2*time.Second, now.Add(time.Second))
		if err != nil || !ok {
			t.Fatalf("%s heartbeat %v %v", dsn, ok, err)
		}
		taken, held, err := st.AcquireLease("scheduler", "node-b", "fence-b", 2*time.Second, now.Add(4*time.Second))
		if err != nil || !held || taken.Holder != "node-b" {
			t.Fatalf("%s takeover %#v held=%v err=%v", dsn, taken, held, err)
		}
		_ = st.Close()
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		return
	}
	a, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	now := time.Now().UTC()
	_, held, err := a.AcquireLease("scheduler-multi", "node-a", "fence-a", 2*time.Second, now)
	if err != nil || !held {
		t.Fatalf("node-a lease held=%v err=%v", held, err)
	}
	_, held, err = b.AcquireLease("scheduler-multi", "node-b", "fence-b", 2*time.Second, now)
	if err != nil || held {
		t.Fatalf("node-b should not acquire live lease held=%v err=%v", held, err)
	}
	_, held, err = b.AcquireLease("scheduler-multi", "node-b", "fence-b", 2*time.Second, now.Add(3*time.Second))
	if err != nil || !held {
		t.Fatalf("node-b takeover held=%v err=%v", held, err)
	}
}

func TestPostgresListenNotifyWakesPeer(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	a, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ch, cancel := b.SubscribeNotify("stream")
	defer cancel()
	time.Sleep(200 * time.Millisecond)
	a.Notify("stream", "cases/peer")
	deadline := time.After(3 * time.Second)
	for {
		select {
		case got := <-ch:
			// The postgres CI job runs store and engine tests against one
			// database, so another package may wake the shared stream channel.
			if got.Kind == "stream" && got.ID == "cases/peer" {
				return
			}
		case <-deadline:
			t.Fatal("peer LISTEN/NOTIFY wakeup timed out")
		}
	}
}

func TestStrictTenantIsolationAcrossTables(t *testing.T) {
	dsn := filepath.Join(t.TempDir(), "tenant-strict.db")
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctxA := store.WithTenant(context.Background(), "tenant-a")
	ctxB := store.WithTenant(context.Background(), "tenant-b")
	a := st.For(ctxA)
	b := st.For(ctxB)

	if err := a.Put("case", "shared-case", map[string]any{"id": "shared-case", "domain_id": "dom"}); err != nil {
		t.Fatal(err)
	}
	got, err := b.Get("case", "shared-case")
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("records leaked: %#v", got)
	}
	if err := a.AppendEvent("2026-12-28T00:00:00.000000000Z", "created", map[string]any{"id": "shared-case"}); err != nil {
		t.Fatal(err)
	}
	events, err := b.Events()
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 0 {
		t.Fatalf("events leaked: %#v", events)
	}
	msg, err := a.AppendBoardMessage(model.CaseBoardMessage{ID: "bm-1", CaseID: "shared-case", AuthorID: "owner", AuthorRole: "owner", Kind: "finding", Body: "secret", CreatedAt: "2026-12-28T00:00:00.000000000Z"})
	if err != nil {
		t.Fatal(err)
	}
	if msg.Seq == 0 {
		t.Fatal("expected board seq")
	}
	board, err := b.ListBoardMessages("shared-case")
	if err != nil {
		t.Fatal(err)
	}
	if len(board) != 0 {
		t.Fatalf("board leaked: %#v", board)
	}
	if err := a.PutAPIToken(store.APIToken{ID: "tok-a", ActorID: "owner", Name: "a", TokenHash: "hash-a", CreatedAt: "2026-12-28T00:00:00.000000000Z", TenantID: "tenant-a"}); err != nil {
		t.Fatal(err)
	}
	tok, err := b.GetAPIToken("tok-a")
	if err != nil {
		t.Fatal(err)
	}
	if tok != nil {
		t.Fatalf("token leaked: %#v", tok)
	}
	if _, _, err := a.EnsureStream("cases/shared-case", "application/json", ""); err != nil {
		t.Fatal(err)
	}
	stream, err := b.GetStream("cases/shared-case")
	if err != nil {
		t.Fatal(err)
	}
	if stream != nil {
		t.Fatalf("stream leaked: %#v", stream)
	}
	if err := a.PutDeferred(model.DeferredToolRequest{ID: "def-a", CaseID: "shared-case", RunID: "run", Turn: 1, ToolName: "lookup", Kind: "human_approval", Status: "pending", CreatedAt: "2026-12-28T00:00:00.000000000Z"}); err != nil {
		t.Fatal(err)
	}
	deferred, err := b.GetDeferred("def-a")
	if err != nil {
		t.Fatal(err)
	}
	if deferred != nil {
		t.Fatalf("deferred leaked: %#v", deferred)
	}

	for _, table := range []string{
		"records", "events", "case_board_messages", "api_tokens", "durable_streams", "deferred_tool_requests",
	} {
		var n int
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM `+table+` WHERE tenant_id = ?`, "tenant-a").Scan(&n); err != nil {
			t.Fatalf("%s count: %v", table, err)
		}
		if n == 0 {
			t.Fatalf("%s missing tenant-a rows", table)
		}
	}
	for _, table := range storeTenantTables() {
		rows, err := st.DB().Query(`PRAGMA table_info(` + table + `)`)
		if err != nil {
			t.Fatal(err)
		}
		found := false
		for rows.Next() {
			var cid, notnull, pk int
			var name, ctype string
			var dflt any
			if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			if name == "tenant_id" {
				found = true
			}
		}
		rows.Close()
		if !found {
			t.Fatalf("table %s missing tenant_id", table)
		}
	}
}

func storeTenantTables() []string {
	return []string{
		"records", "events", "open_members", "decisions_by_proposal", "budget", "reservations",
		"idempotency", "personal", "work_queue", "credentials", "sessions", "model_usage",
		"decision_pins", "proposal_sets", "proposal_set_members", "bulk_previews", "eval_runs",
		"inbound_triggers", "trigger_runs", "case_images", "lineage_edges", "addons", "addon_pins",
		"governance_state", "case_board_messages", "memories", "anti_precedents", "memory_embeddings",
		"memory_recalls", "api_tokens", "review_claims", "oidc_states", "force_overrides",
		"durable_streams", "stream_messages", "stream_producers", "deferred_tool_requests",
		"step_checkpoints", "archive_runs",
		"hypothesis_ledger", "investigation_findings", "investigation_rounds", "investigation_partitions",
		"proveit_runs", "sealed_holdout_access", "release_freezes",
		"business_value_runs", "public_submissions", "challenge_packs",
		"done_evaluations", "replication_gates", "evaluator_locks",
		"triage_runs", "intake_records",
		"tool_trust_records", "tool_tier_changes", "critic_reviews",
		"wiki_sources", "wiki_pages", "wiki_lint_results",
		"connector_secrets", "observation_archive", "model_facts",
		"discovery_memory", "discovery_traces",
	}
}

func TestTenantIsolationPostgresTables(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL is not set")
	}
	st, err := store.Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	for _, table := range storeTenantTables() {
		var n int
		if err := st.DB().QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = 'tenant_id'`, table).Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			t.Fatalf("table %s missing tenant_id", table)
		}
	}
}
