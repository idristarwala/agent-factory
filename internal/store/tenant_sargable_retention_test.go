package store

import (
	"compress/gzip"
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/model"
)

func storeForTenant(st *Store, tenant string) *Store {
	return st.For(WithTenant(context.Background(), tenant))
}

func TestTenantQueriesUseIndexesSQLite(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "sargable.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	tsStr := clock.Format(now)
	for _, tenant := range []string{"", "alpha", "beta"} {
		ts := storeForTenant(st, tenant)
		if err := ts.Put("case", "c-"+tenant, map[string]any{"domain_id": "d1", "state": "open", "created_at": tsStr}); err != nil {
			t.Fatalf("put record (%q): %v", tenant, err)
		}
		if err := ts.AppendEvent(tsStr, "case_opened", map[string]any{"tenant": tenant}); err != nil {
			t.Fatalf("append event (%q): %v", tenant, err)
		}
		if err := ts.Tx(func(tx *sql.Tx) error {
			return ts.EnqueueWork(tx, model.WorkItem{
				ID:        "w-" + tenant,
				CaseID:    "c-" + tenant,
				Kind:      "propose",
				Status:    "ready",
				CreatedAt: tsStr,
			})
		}); err != nil {
			t.Fatalf("enqueue work (%q): %v", tenant, err)
		}
		if _, _, err := ts.InsertHypothesis(model.HypothesisRecord{
			ID:              "h-" + tenant,
			DomainID:        "d1",
			InvestigationID: "inv-1",
			Fingerprint:     "fp-" + tenant,
			SnapshotHash:    "snap-1",
			Status:          "tried",
			CreatedAt:       tsStr,
			UpdatedAt:       tsStr,
		}); err != nil {
			t.Fatalf("insert hypothesis (%q): %v", tenant, err)
		}
	}

	// Verify query results are unchanged across named and default tenants.
	for _, tenant := range []string{"", "alpha", "beta"} {
		ts := storeForTenant(st, tenant)
		rec, err := ts.Get("case", "c-"+tenant)
		if err != nil || rec == nil {
			t.Fatalf("expected record for tenant %q, got rec=%v err=%v", tenant, rec, err)
		}
		otherTenant := "beta"
		if tenant == "beta" {
			otherTenant = "alpha"
		}
		cross, err := ts.Get("case", "c-"+otherTenant)
		if err != nil || cross != nil {
			t.Fatalf("tenant %q unexpectedly read tenant %q record: %v %v", tenant, otherTenant, cross, err)
		}
		evts, err := ts.Events()
		if err != nil || len(evts) != 1 {
			t.Fatalf("tenant %q events: got %d err=%v", tenant, len(evts), err)
		}
		hyps, err := ts.ListHypotheses("d1", "inv-1")
		if err != nil || len(hyps) != 1 || hyps[0].ID != "h-"+tenant {
			t.Fatalf("tenant %q hypotheses: got %+v err=%v", tenant, hyps, err)
		}
	}

	// Verify SQLite EXPLAIN QUERY PLAN uses indexes on tenant-filtered queries.
	alpha := storeForTenant(st, "alpha")
	qRecords, aRecords := alpha.bindTenant(`SELECT body FROM records WHERE kind = ? AND id = ?`, []any{"case", "c-alpha"}, "", true)
	qEvents, aEvents := alpha.bindTenant(`SELECT seq, at, kind, body FROM events`, nil, "", false)
	qWork, aWork := alpha.bindTenant(`SELECT id FROM work_queue WHERE status = 'ready'`, nil, "", true)
	qHyp := `SELECT body FROM hypothesis_ledger WHERE tenant_id = ? AND domain_id = ?`
	aHyp := []any{"alpha", "d1"}

	checks := []struct {
		name  string
		query string
		args  []any
	}{
		{"records_pk", qRecords, aRecords},
		{"events_tenant_idx", qEvents, aEvents},
		{"work_queue_tenant_idx", qWork, aWork},
		{"hypothesis_ledger_tenant_idx", qHyp, aHyp},
	}
	for _, tc := range checks {
		if strings.Contains(strings.ToUpper(tc.query), "COALESCE(TENANT_ID") {
			t.Fatalf("%s still wraps tenant_id in COALESCE: %s", tc.name, tc.query)
		}
		rows, err := alpha.db.Query(`EXPLAIN QUERY PLAN `+tc.query, tc.args...)
		if err != nil {
			t.Fatalf("explain %s: %v", tc.name, err)
		}
		var details []string
		for rows.Next() {
			var id, parent, notused int
			var detail string
			if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
				t.Fatalf("scan explain %s: %v", tc.name, err)
			}
			details = append(details, detail)
		}
		_ = rows.Close()
		plan := strings.Join(details, " | ")
		if !strings.Contains(plan, "USING INDEX") && !strings.Contains(plan, "USING COVERING INDEX") && !strings.Contains(plan, "USING PRIMARY KEY") {
			t.Fatalf("%s did not use an index in SQLite plan: %s", tc.name, plan)
		}
	}
}

func TestTenantQueriesUseIndexesPostgres(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}
	st, err := Open(dsn)
	if err != nil {
		t.Fatalf("open postgres: %v", err)
	}
	defer st.Close()

	tenant := fmt.Sprintf("pg-sargable-%d", time.Now().UnixNano())
	ts := storeForTenant(st, tenant)
	now := time.Now().UTC()
	tsStr := clock.Format(now)
	if err := ts.Put("case", "c-pg", map[string]any{"domain_id": "d1", "state": "open", "created_at": tsStr}); err != nil {
		t.Fatalf("put record: %v", err)
	}
	if err := ts.AppendEvent(tsStr, "case_opened", map[string]any{"tenant": tenant}); err != nil {
		t.Fatalf("append event: %v", err)
	}
	if err := ts.Tx(func(tx *sql.Tx) error {
		return ts.EnqueueWork(tx, model.WorkItem{
			ID:        "w-pg",
			CaseID:    "c-pg",
			Kind:      "propose",
			Status:    "ready",
			CreatedAt: tsStr,
		})
	}); err != nil {
		t.Fatalf("enqueue work: %v", err)
	}

	tx, err := st.db.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatalf("disable seqscan: %v", err)
	}

	qRecords, aRecords := ts.bindTenant(`SELECT body FROM records WHERE kind = ? AND id = ?`, []any{"case", "c-pg"}, "", true)
	qEvents, aEvents := ts.bindTenant(`SELECT seq, at, kind, body FROM events`, nil, "", false)
	qWork, aWork := ts.bindTenant(`SELECT id FROM work_queue WHERE status = 'ready'`, nil, "", true)

	for name, tc := range map[string]struct {
		q string
		a []any
	}{
		"records":    {qRecords, aRecords},
		"events":     {qEvents, aEvents},
		"work_queue": {qWork, aWork},
	} {
		rows, err := tx.Query(`EXPLAIN `+st.q(tc.q), tc.a...)
		if err != nil {
			t.Fatalf("explain %s: %v", name, err)
		}
		var lines []string
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				t.Fatalf("scan explain %s: %v", name, err)
			}
			lines = append(lines, line)
		}
		_ = rows.Close()
		plan := strings.Join(lines, "\n")
		if !strings.Contains(plan, "Index Scan") && !strings.Contains(plan, "Index Only Scan") && !strings.Contains(plan, "Bitmap Index Scan") {
			t.Fatalf("postgres %s did not use an index:\n%s", name, plan)
		}
	}
}

func TestSwarmConcurrentWritesSQLite(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "swarm_concurrent.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Now().UTC()
	const workers = 8
	const perWorker = 5

	var wg sync.WaitGroup
	errCh := make(chan error, workers*perWorker*5)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				id := fmt.Sprintf("w%d-i%d", worker, i)
				ts := clock.Format(now)
				hyp := model.HypothesisRecord{
					ID:              "hyp-" + id,
					DomainID:        "dom-1",
					InvestigationID: "inv-1",
					Fingerprint:     "fp-" + id,
					SnapshotHash:    "snap-1",
					Status:          "tried",
					CreatedAt:       ts,
					UpdatedAt:       ts,
				}
				if _, _, err := st.InsertHypothesis(hyp); err != nil {
					errCh <- fmt.Errorf("InsertHypothesis(%s): %w", id, err)
					return
				}
				hyp.Status = "confirmed"
				if err := st.UpdateHypothesis(hyp); err != nil {
					errCh <- fmt.Errorf("UpdateHypothesis(%s): %w", id, err)
					return
				}
				if err := st.PutFinding(model.InvestigationFinding{
					ID:              "fnd-" + id,
					InvestigationID: "inv-1",
					DomainID:        "dom-1",
					Round:           i + 1,
					AuthorID:        fmt.Sprintf("agent-%d", worker),
					Kind:            "slice",
					ExecutionStatus: "ok",
					CreatedAt:       ts,
				}); err != nil {
					errCh <- fmt.Errorf("PutFinding(%s): %w", id, err)
					return
				}
				if err := st.PutRound(model.InvestigationRound{
					ID:              "rnd-" + id,
					InvestigationID: fmt.Sprintf("inv-%d", worker),
					Round:           i + 1,
					CreatedAt:       ts,
				}); err != nil {
					errCh <- fmt.Errorf("PutRound(%s): %w", id, err)
					return
				}
				partKey := "pk-" + id
				part := model.InvestigationPartition{
					ID:              "part-" + id,
					InvestigationID: "inv-1",
					PartitionKey:    partKey,
					Status:          "pending",
					CreatedAt:       ts,
					UpdatedAt:       ts,
				}
				if err := st.PutPartition(part); err != nil {
					errCh <- fmt.Errorf("PutPartition(%s): %w", id, err)
					return
				}
				claimed, held, err := st.ClaimPartition("inv-1", partKey, fmt.Sprintf("holder-%d", worker), "fence-"+id, time.Minute, now)
				if err != nil || !held {
					errCh <- fmt.Errorf("ClaimPartition(%s): held=%v err=%v", id, held, err)
					return
				}
				claimed.Status = "completed"
				if err := st.CompletePartition(claimed, "fence-"+id); err != nil {
					errCh <- fmt.Errorf("CompletePartition(%s): %w", id, err)
					return
				}
			}
		}(w)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}

	hyps, err := st.ListHypotheses("dom-1", "inv-1")
	if err != nil {
		t.Fatalf("list hypotheses: %v", err)
	}
	if len(hyps) != workers*perWorker {
		t.Fatalf("expected %d hypotheses, got %d", workers*perWorker, len(hyps))
	}
	findings, err := st.ListFindings("inv-1")
	if err != nil {
		t.Fatalf("list findings: %v", err)
	}
	if len(findings) != workers*perWorker {
		t.Fatalf("expected %d findings, got %d", workers*perWorker, len(findings))
	}
}

func seedDiscoveryTenantData(t *testing.T, ts *Store, prefix string, created time.Time, status string) {
	t.Helper()
	tsStr := clock.Format(created)
	secretVal := "sk-live-secret1234567890"
	marker := "MARKED_SECRET_DISCOVERY_ARCHIVE"
	runID := prefix + "-inv"
	snapID := prefix + "-snap"

	if err := ts.Put("dataset_snapshot", snapID, map[string]any{
		"id":         snapID,
		"run_id":     runID,
		"domain_id":  "d1",
		"record_id":  int64(1234567890123456781),
		"api_key":    secretVal,
		"note":       "contains " + marker,
		"created_at": tsStr,
	}); err != nil {
		t.Fatalf("put dataset_snapshot: %v", err)
	}
	if err := ts.Put("investigation_run", runID, map[string]any{
		"id":          runID,
		"domain_id":   "d1",
		"status":      status,
		"snapshot_id": snapID,
		"token":       secretVal,
		"created_at":  tsStr,
	}); err != nil {
		t.Fatalf("put investigation_run: %v", err)
	}
	if _, _, err := ts.InsertHypothesis(model.HypothesisRecord{
		ID:              prefix + "-hyp",
		DomainID:        "d1",
		InvestigationID: runID,
		Fingerprint:     prefix + "-fp",
		SnapshotHash:    prefix + "-sh",
		Status:          "tried",
		Statement:       "Authorization: Bearer " + secretVal + " " + marker,
		CreatedAt:       tsStr,
		UpdatedAt:       tsStr,
	}); err != nil {
		t.Fatalf("insert hypothesis: %v", err)
	}
	if err := ts.PutFinding(model.InvestigationFinding{
		ID:              prefix + "-fnd",
		InvestigationID: runID,
		DomainID:        "d1",
		Round:           1,
		AuthorID:        "a1",
		Kind:            "slice",
		ExecutionStatus: "ok",
		Body:            "api_key=" + secretVal,
		CreatedAt:       tsStr,
	}); err != nil {
		t.Fatalf("put finding: %v", err)
	}
	if err := ts.PutRound(model.InvestigationRound{
		ID:              prefix + "-rnd",
		InvestigationID: runID,
		Round:           1,
		CriticReason:    marker,
		CreatedAt:       tsStr,
	}); err != nil {
		t.Fatalf("put round: %v", err)
	}
	partStatus := "completed"
	if status == model.InvestigationRunning {
		partStatus = "running"
	}
	if err := ts.PutPartition(model.InvestigationPartition{
		ID:              prefix + "-part",
		InvestigationID: runID,
		PartitionKey:    prefix + "-pk",
		Status:          partStatus,
		Error:           "password=" + secretVal,
		CreatedAt:       tsStr,
		UpdatedAt:       tsStr,
	}); err != nil {
		t.Fatalf("put partition: %v", err)
	}
	if _, err := ts.db.Exec(ts.q(`INSERT INTO observation_archive(id, case_id, domain_id, content_hash, body, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?)`),
		prefix+"-obs", "c1", "d1", prefix+"-ch", fmt.Sprintf(`{"secret":%q,"text":"%s"}`, secretVal, marker), tsStr, ts.currentTenantID()); err != nil {
		t.Fatalf("insert observation_archive: %v", err)
	}
}

func readGzipFile(t *testing.T, path string) string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open archive %s: %v", path, err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader %s: %v", path, err)
	}
	defer gz.Close()
	raw, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read gzip %s: %v", path, err)
	}
	return string(raw)
}

func TestRetainDiscoveryTablesTenantIsolatedAndRedacted(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "retain_discovery.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-72 * time.Hour)
	freshTime := now.Add(-2 * time.Hour)

	alpha := storeForTenant(st, "alpha")
	beta := storeForTenant(st, "beta")
	seedDiscoveryTenantData(t, alpha, "a-done", oldTime, model.InvestigationCompleted)
	seedDiscoveryTenantData(t, alpha, "a-running", oldTime, model.InvestigationRunning)
	seedDiscoveryTenantData(t, alpha, "a-fresh", freshTime, model.InvestigationCompleted)
	seedDiscoveryTenantData(t, beta, "b-done", oldTime, model.InvestigationCompleted)

	archiveDir := t.TempDir()
	policy := RetentionPolicy{
		DiscoveryTTL: 24 * time.Hour,
		ArchiveDir:   archiveDir,
	}
	results, err := alpha.Retain(policy, now)
	if err != nil {
		t.Fatalf("retain alpha: %v", err)
	}

	byKind := map[string]ArchiveResult{}
	for _, r := range results {
		byKind[r.Kind] = r
	}
	expectedKinds := []string{
		"dataset_snapshot",
		"investigation_run",
		"hypothesis_ledger",
		"investigation_findings",
		"investigation_rounds",
		"investigation_partitions",
	}
	expectedDir := filepath.Join(archiveDir, sanitizeArchiveTenant("alpha"))
	for _, kind := range expectedKinds {
		res, ok := byKind[kind]
		if !ok || res.Rows != 1 {
			t.Fatalf("expected 1 archived row for %s (finished expired run only), got %+v", kind, res)
		}
		if res.TenantID != "alpha" {
			t.Fatalf("expected tenant alpha on %s result, got %q", kind, res.TenantID)
		}
		if filepath.Dir(res.Destination) != expectedDir {
			t.Fatalf("expected archive under %s, got %s", expectedDir, res.Destination)
		}
		content := readGzipFile(t, res.Destination)
		if strings.Contains(content, "sk-live-secret1234567890") || strings.Contains(content, "MARKED_SECRET_DISCOVERY_ARCHIVE") {
			t.Fatalf("archive %s leaked unredacted secret: %s", kind, content)
		}
		if !strings.Contains(content, "[redacted]") {
			t.Fatalf("archive %s missing [redacted] marker: %s", kind, content)
		}
		if kind == "dataset_snapshot" && !strings.Contains(content, "1234567890123456781") {
			t.Fatalf("archive dataset_snapshot corrupted 64-bit integer: %s", content)
		}
	}
	// observation_archive is not tied to investigation status, so both 72h-old alpha rows archive.
	if obsRes := byKind["observation_archive"]; obsRes.Rows != 2 {
		t.Fatalf("expected 2 archived observation_archive rows for alpha, got %+v", obsRes)
	}

	// Verify alpha's finished expired run is pruned, while running 72h-old run and fresh run remain intact.
	if got, _ := alpha.Get("dataset_snapshot", "a-done-snap"); got != nil {
		t.Fatalf("expected alpha finished expired dataset_snapshot pruned")
	}
	if got, _ := alpha.Get("investigation_run", "a-done-inv"); got != nil {
		t.Fatalf("expected alpha finished expired investigation_run pruned")
	}
	if got, _ := alpha.Get("dataset_snapshot", "a-running-snap"); got == nil {
		t.Fatalf("expected alpha running investigation snapshot preserved")
	}
	if got, _ := alpha.Get("investigation_run", "a-running-inv"); got == nil {
		t.Fatalf("expected alpha running investigation_run preserved")
	}
	if parts, _ := alpha.ListPartitions("a-running-inv"); len(parts) != 1 {
		t.Fatalf("expected alpha running investigation partition preserved, got %+v", parts)
	}
	if got, _ := alpha.Get("dataset_snapshot", "a-fresh-snap"); got == nil {
		t.Fatalf("expected alpha fresh dataset_snapshot preserved")
	}
	if hyps, _ := alpha.ListHypotheses("d1", ""); len(hyps) != 2 {
		t.Fatalf("expected alpha running + fresh hypotheses preserved, got %+v", hyps)
	}

	// Verify beta's finished expired rows are completely untouched.
	if got, _ := beta.Get("dataset_snapshot", "b-done-snap"); got == nil {
		t.Fatalf("beta dataset_snapshot should not be touched by alpha retention")
	}
	if hyps, _ := beta.ListHypotheses("d1", ""); len(hyps) != 1 || hyps[0].ID != "b-done-hyp" {
		t.Fatalf("beta hypothesis_ledger should not be touched by alpha retention: %+v", hyps)
	}
	if fnds, _ := beta.ListFindings("b-done-inv"); len(fnds) != 1 {
		t.Fatalf("beta investigation_findings should not be touched: %+v", fnds)
	}

	// Verify sanitizeArchiveTenant gives distinct, case-safe folders for _a, a_, a, and A.
	seenDirs := map[string]string{}
	for _, tid := range []string{"_a", "a_", "a", "A"} {
		dir := strings.ToLower(sanitizeArchiveTenant(tid))
		if prev, dup := seenDirs[dir]; dup {
			t.Fatalf("tenant %q and %q collided on archive folder %q", prev, tid, dir)
		}
		seenDirs[dir] = tid
	}
}

func TestPutS3ObjectEgressAndTimeout(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "test-access")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test-secret")
	t.Setenv(egress.AllowlistEnv, "")

	// 1. Default egress policy refuses loopback endpoints.
	blockedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer blockedSrv.Close()

	err := putS3Object(RetentionPolicy{
		S3Bucket:   "archive-bucket",
		S3Endpoint: blockedSrv.URL,
		S3Region:   "us-east-1",
		S3Timeout:  time.Second,
	}, "alpha/events.jsonl.gz", []byte("payload"))
	if err == nil || !strings.Contains(err.Error(), "egress") {
		t.Fatalf("expected egress refusal for loopback S3 endpoint, got %v", err)
	}

	// 2. Allowlisted server receives tenant-separated key and redacted payload.
	var gotPath string
	var gotBody []byte
	okSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer okSrv.Close()

	loopback := egress.LoopbackForTest()
	st, err := Open(filepath.Join(t.TempDir(), "s3_retain.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	tenantStore := storeForTenant(st, "acme")
	if err := tenantStore.Put("dataset_snapshot", "snap-1", map[string]any{
		"api_key":    "sk-secret-value-999999",
		"created_at": clock.Format(now.Add(-48 * time.Hour)),
	}); err != nil {
		t.Fatalf("put: %v", err)
	}
	results, err := tenantStore.Retain(RetentionPolicy{
		DiscoveryTTL:   24 * time.Hour,
		S3Bucket:       "archive-bucket",
		S3Prefix:       "prod",
		S3Endpoint:     okSrv.URL,
		S3Region:       "us-east-1",
		S3Timeout:      2 * time.Second,
		S3EgressPolicy: &loopback,
	}, now)
	if err != nil {
		t.Fatalf("retain s3: %v", err)
	}
	expectedPrefix := "/archive-bucket/prod/" + sanitizeArchiveTenant("acme") + "/dataset_snapshot-"
	if !strings.Contains(gotPath, expectedPrefix) {
		t.Fatalf("expected tenant-partitioned S3 key containing %q, got path %q (results=%+v)", expectedPrefix, gotPath, results)
	}
	gz, err := gzip.NewReader(strings.NewReader(string(gotBody)))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	plain, _ := io.ReadAll(gz)
	_ = gz.Close()
	if strings.Contains(string(plain), "sk-secret-value-999999") {
		t.Fatalf("S3 payload leaked secret: %s", string(plain))
	}

	// 3. Stalled S3 server fails within S3Timeout instead of hanging.
	unblock := make(chan struct{})
	stalledSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-unblock:
		case <-r.Context().Done():
		}
	}))
	defer func() {
		close(unblock)
		stalledSrv.Close()
	}()

	start := time.Now()
	err = putS3Object(RetentionPolicy{
		S3Bucket:       "archive-bucket",
		S3Endpoint:     stalledSrv.URL,
		S3Region:       "us-east-1",
		S3Timeout:      150 * time.Millisecond,
		S3EgressPolicy: &loopback,
	}, "acme/stalled.jsonl.gz", []byte("payload"))
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("expected timeout error from stalled S3 server")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stalled S3 upload took %v, expected <= 2s", elapsed)
	}
}

func TestRetainDiscoveryFinalStatusesAndFinishedAt(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "retain_final_statuses.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-72 * time.Hour)
	freshTime := now.Add(-2 * time.Hour)

	finalStatuses := []string{
		model.InvestigationCompleted,
		model.InvestigationIncomplete,
		model.InvestigationCancelled,
		model.InvestigationFailed,
		model.InvestigationBudget,
	}
	for _, status := range finalStatuses {
		seedDiscoveryTenantData(t, st, "fin-"+status, oldTime, status)
	}
	// Unknown status with finished_at set counts as finished; without finished_at stays active.
	seedDiscoveryTenantData(t, st, "unk-finished", oldTime, "future_terminal_status")
	if err := st.Put("investigation_run", "unk-finished-inv", map[string]any{
		"id":          "unk-finished-inv",
		"domain_id":   "d1",
		"status":      "future_terminal_status",
		"snapshot_id": "unk-finished-snap",
		"created_at":  clock.Format(oldTime),
		"finished_at": clock.Format(oldTime),
	}); err != nil {
		t.Fatalf("put unk-finished: %v", err)
	}
	seedDiscoveryTenantData(t, st, "unk-active", oldTime, "future_active_status")
	seedDiscoveryTenantData(t, st, "queued-old", oldTime, model.InvestigationQueued)

	// Long-running investigation created 72h ago but finished 2h ago must not expire yet.
	seedDiscoveryTenantData(t, st, "recent-finish", oldTime, model.InvestigationCompleted)
	if err := st.Put("investigation_run", "recent-finish-inv", map[string]any{
		"id":          "recent-finish-inv",
		"domain_id":   "d1",
		"status":      model.InvestigationCompleted,
		"snapshot_id": "recent-finish-snap",
		"created_at":  clock.Format(oldTime),
		"finished_at": clock.Format(freshTime),
	}); err != nil {
		t.Fatalf("put recent-finish: %v", err)
	}

	policy := RetentionPolicy{DiscoveryTTL: 24 * time.Hour, ArchiveDir: t.TempDir()}
	if _, err := st.Retain(policy, now); err != nil {
		t.Fatalf("retain: %v", err)
	}

	for _, status := range finalStatuses {
		prefix := "fin-" + status
		if got, _ := st.Get("investigation_run", prefix+"-inv"); got != nil {
			t.Fatalf("expected final status %q run to be pruned", status)
		}
		if fnds, _ := st.ListFindings(prefix + "-inv"); len(fnds) != 0 {
			t.Fatalf("expected final status %q findings to be pruned, got %d", status, len(fnds))
		}
		if parts, _ := st.ListPartitions(prefix + "-inv"); len(parts) != 0 {
			t.Fatalf("expected final status %q partitions to be pruned, got %d", status, len(parts))
		}
	}
	if got, _ := st.Get("investigation_run", "unk-finished-inv"); got != nil {
		t.Fatalf("expected unknown status with finished_at to be pruned")
	}
	if got, _ := st.Get("investigation_run", "unk-active-inv"); got == nil {
		t.Fatalf("expected unknown status without finished_at to be kept")
	}
	if got, _ := st.Get("investigation_run", "queued-old-inv"); got == nil {
		t.Fatalf("expected queued run to be kept")
	}
	if got, _ := st.Get("investigation_run", "recent-finish-inv"); got == nil {
		t.Fatalf("expected recently finished run to be kept based on finished_at")
	}
}

func TestRetainDiscoveryPartialFailureRetriesAndClearsOrphans(t *testing.T) {
	st, err := Open(filepath.Join(t.TempDir(), "retain_retry.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer st.Close()

	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	oldTime := now.Add(-72 * time.Hour)
	seedDiscoveryTenantData(t, st, "retry-run", oldTime, model.InvestigationCompleted)

	// Seed an expired orphan finding whose parent run no longer exists.
	if err := st.PutFinding(model.InvestigationFinding{
		ID:              "orphan-fnd",
		InvestigationID: "deleted-run-id",
		DomainID:        "d1",
		Round:           1,
		AuthorID:        "a1",
		Kind:            "slice",
		ExecutionStatus: "ok",
		CreatedAt:       clock.Format(oldTime),
	}); err != nil {
		t.Fatalf("put orphan finding: %v", err)
	}

	// Fail deletion halfway through retainDiscovery (at investigation_findings).
	if _, err := st.db.Exec(`CREATE TRIGGER fail_findings_delete BEFORE DELETE ON investigation_findings BEGIN SELECT RAISE(ABORT, 'injected delete failure'); END;`); err != nil {
		t.Fatalf("create trigger: %v", err)
	}
	policy := RetentionPolicy{DiscoveryTTL: 24 * time.Hour, ArchiveDir: t.TempDir()}
	if _, err := st.Retain(policy, now); err == nil {
		t.Fatalf("expected Retain to fail on injected findings delete error")
	}
	// Because investigation_run is deleted last, the run row must still be present.
	if got, _ := st.Get("investigation_run", "retry-run-inv"); got == nil {
		t.Fatalf("expected investigation_run row to remain after mid-pass failure")
	}

	// Remove fault and run Retain again; every remaining child, snapshot, run, and orphan must clear.
	if _, err := st.db.Exec(`DROP TRIGGER fail_findings_delete`); err != nil {
		t.Fatalf("drop trigger: %v", err)
	}
	if _, err := st.Retain(policy, now); err != nil {
		t.Fatalf("second Retain pass failed: %v", err)
	}
	if got, _ := st.Get("investigation_run", "retry-run-inv"); got != nil {
		t.Fatalf("expected investigation_run pruned on retry")
	}
	if got, _ := st.Get("dataset_snapshot", "retry-run-snap"); got != nil {
		t.Fatalf("expected dataset_snapshot pruned on retry")
	}
	if hyps, _ := st.ListHypotheses("d1", "retry-run-inv"); len(hyps) != 0 {
		t.Fatalf("expected hypotheses pruned on retry, got %d", len(hyps))
	}
	if fnds, _ := st.ListFindings("retry-run-inv"); len(fnds) != 0 {
		t.Fatalf("expected findings pruned on retry, got %d", len(fnds))
	}
	if parts, _ := st.ListPartitions("retry-run-inv"); len(parts) != 0 {
		t.Fatalf("expected partitions pruned on retry, got %d", len(parts))
	}
	if orphans, _ := st.ListFindings("deleted-run-id"); len(orphans) != 0 {
		t.Fatalf("expected expired orphan finding pruned, got %d", len(orphans))
	}
}
