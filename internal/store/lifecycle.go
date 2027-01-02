package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/egress"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

// RetentionPolicy is the TTL window for archival.
type RetentionPolicy struct {
	EventsTTL      time.Duration
	WorkTTL        time.Duration
	SessionsTTL    time.Duration
	IdempotencyTTL time.Duration
	DiscoveryTTL   time.Duration
	ArchiveDir     string
	S3Bucket       string
	S3Prefix       string
	S3Endpoint     string
	S3Region       string
	S3Timeout      time.Duration
	S3EgressPolicy *egress.Policy
}

// RetentionFromEnv loads TTL policy from the environment. Zero disables a class.
func RetentionFromEnv() RetentionPolicy {
	return RetentionPolicy{
		EventsTTL:      parseDurationEnv("AGENT_FACTORY_RETENTION_EVENTS"),
		WorkTTL:        parseDurationEnv("AGENT_FACTORY_RETENTION_WORK"),
		SessionsTTL:    parseDurationEnv("AGENT_FACTORY_RETENTION_SESSIONS"),
		IdempotencyTTL: parseDurationEnv("AGENT_FACTORY_RETENTION_IDEMPOTENCY"),
		DiscoveryTTL:   parseDurationEnv("AGENT_FACTORY_RETENTION_DISCOVERY"),
		ArchiveDir:     firstEnv("AGENT_FACTORY_ARCHIVE_DIR", filepath.Join(".agent-factory", "archive")),
		S3Bucket:       strings.TrimSpace(os.Getenv("AGENT_FACTORY_ARCHIVE_S3_BUCKET")),
		S3Prefix:       strings.TrimSpace(os.Getenv("AGENT_FACTORY_ARCHIVE_S3_PREFIX")),
		S3Endpoint:     strings.TrimSpace(os.Getenv("AGENT_FACTORY_ARCHIVE_S3_ENDPOINT")),
		S3Region:       firstEnv("AGENT_FACTORY_ARCHIVE_S3_REGION", firstEnv("AWS_REGION", "us-east-1")),
		S3Timeout:      parseDurationEnv("AGENT_FACTORY_ARCHIVE_S3_TIMEOUT"),
	}
}

func parseDurationEnv(name string) time.Duration {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d
	}
	return 0
}

func firstEnv(name, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(name)); v != "" {
		return v
	}
	return fallback
}

// ArchiveResult reports one retention pass.
type ArchiveResult struct {
	Kind        string `json:"kind"`
	TenantID    string `json:"tenant_id,omitempty"`
	Rows        int    `json:"rows"`
	Destination string `json:"destination"`
}

// Retain archives expired rows to compressed JSONL, then deletes them from the live store.
func (s *Store) Retain(policy RetentionPolicy, now time.Time) ([]ArchiveResult, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out []ArchiveResult
	if policy.EventsTTL > 0 {
		got, err := s.archiveQuery("events", `SELECT seq, at, kind, body FROM events WHERE at < ?`, clock.Format(now.Add(-policy.EventsTTL)), policy, func(rows *sql.Rows) (map[string]any, error) {
			var seq int64
			var at, kind, body string
			if err := rows.Scan(&seq, &at, &kind, &body); err != nil {
				return nil, err
			}
			return map[string]any{"seq": seq, "at": at, "kind": kind, "body": json.RawMessage(body)}, nil
		}, `DELETE FROM events WHERE at < ?`, clock.Format(now.Add(-policy.EventsTTL)))
		if err != nil {
			return out, err
		}
		out = append(out, got)
		streamCutoff := clock.Format(now.Add(-policy.EventsTTL))
		streams, err := s.archiveQuery("stream_messages", `SELECT stream_id, seq, offset_token, body, created_at FROM stream_messages WHERE created_at < ?`, streamCutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var streamID, offset, body, created string
			var seq int64
			if err := rows.Scan(&streamID, &seq, &offset, &body, &created); err != nil {
				return nil, err
			}
			return map[string]any{"stream_id": streamID, "seq": seq, "offset_token": offset, "body": body, "created_at": created}, nil
		}, `DELETE FROM stream_messages WHERE created_at < ?`, streamCutoff)
		if err != nil {
			return out, err
		}
		out = append(out, streams)
	}
	if policy.WorkTTL > 0 {
		cutoff := clock.Format(now.Add(-policy.WorkTTL))
		got, err := s.archiveQuery("work_queue", `SELECT id, case_id, kind, status, attempts, created_at FROM work_queue WHERE status = 'done' AND created_at < ?`, cutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var id, caseID, kind, status, created string
			var attempts int
			if err := rows.Scan(&id, &caseID, &kind, &status, &attempts, &created); err != nil {
				return nil, err
			}
			return map[string]any{"id": id, "case_id": caseID, "kind": kind, "status": status, "attempts": attempts, "created_at": created}, nil
		}, `DELETE FROM work_queue WHERE status = 'done' AND created_at < ?`, cutoff)
		if err != nil {
			return out, err
		}
		out = append(out, got)
		workRecs, err := s.archiveQuery("work_records", `SELECT kind, id, body FROM records WHERE kind IN ('work', 'work_result') AND created_at IS NOT NULL AND created_at < ?`, cutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var kind, id, body string
			if err := rows.Scan(&kind, &id, &body); err != nil {
				return nil, err
			}
			return map[string]any{"kind": kind, "id": id, "body": json.RawMessage(body)}, nil
		}, `DELETE FROM records WHERE kind IN ('work', 'work_result') AND created_at IS NOT NULL AND created_at < ?`, cutoff)
		if err != nil {
			return out, err
		}
		out = append(out, workRecs)
		checkpoints, err := s.archiveQuery("step_checkpoints", `SELECT id, case_id, run_id, turn_index, step, kind, status, payload, created_at FROM step_checkpoints WHERE created_at < ?`, cutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var id, caseID, runID, kind, status, payload, created string
			var turn, step int
			if err := rows.Scan(&id, &caseID, &runID, &turn, &step, &kind, &status, &payload, &created); err != nil {
				return nil, err
			}
			return map[string]any{"id": id, "case_id": caseID, "run_id": runID, "turn_index": turn, "step": step, "kind": kind, "status": status, "payload": json.RawMessage(payload), "created_at": created}, nil
		}, `DELETE FROM step_checkpoints WHERE created_at < ?`, cutoff)
		if err != nil {
			return out, err
		}
		out = append(out, checkpoints)
	}
	if policy.SessionsTTL > 0 {
		cutoff := clock.Format(now.Add(-policy.SessionsTTL))
		got, err := s.archiveQuery("sessions", `SELECT id, actor_id, expires_at, created_at FROM sessions WHERE expires_at < ?`, cutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var id, actor, expires, created string
			if err := rows.Scan(&id, &actor, &expires, &created); err != nil {
				return nil, err
			}
			return map[string]any{"id": id, "actor_id": actor, "expires_at": expires, "created_at": created}, nil
		}, `DELETE FROM sessions WHERE expires_at < ?`, cutoff)
		if err != nil {
			return out, err
		}
		out = append(out, got)
	} else {
		cutoff := clock.Format(now)
		got, err := s.archiveQuery("sessions", `SELECT id, actor_id, expires_at, created_at FROM sessions WHERE expires_at < ?`, cutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var id, actor, expires, created string
			if err := rows.Scan(&id, &actor, &expires, &created); err != nil {
				return nil, err
			}
			return map[string]any{"id": id, "actor_id": actor, "expires_at": expires, "created_at": created}, nil
		}, `DELETE FROM sessions WHERE expires_at < ?`, cutoff)
		if err != nil {
			return out, err
		}
		if got.Rows > 0 {
			out = append(out, got)
		}
	}
	if policy.IdempotencyTTL > 0 {
		cutoff := clock.Format(now.Add(-policy.IdempotencyTTL))
		got, err := s.archiveQuery("idempotency", `SELECT key, result, created_at FROM idempotency WHERE created_at IS NOT NULL AND created_at < ?`, cutoff, policy, func(rows *sql.Rows) (map[string]any, error) {
			var key, result string
			var created sql.NullString
			if err := rows.Scan(&key, &result, &created); err != nil {
				return nil, err
			}
			return map[string]any{"key": key, "result": json.RawMessage(result), "created_at": created.String}, nil
		}, `DELETE FROM idempotency WHERE created_at IS NOT NULL AND created_at < ?`, cutoff)
		if err != nil {
			return out, err
		}
		out = append(out, got)
	}
	if policy.DiscoveryTTL > 0 {
		cutoff := clock.Format(now.Add(-policy.DiscoveryTTL))
		discResults, err := s.retainDiscovery(cutoff, policy)
		if err != nil {
			return out, err
		}
		out = append(out, discResults...)
	}
	return out, nil
}

// DistinctTenants returns every tenant_id present across retention-managed tables
// (always including the default empty tenant), sorted deterministically.
func (s *Store) DistinctTenants() ([]string, error) {
	seen := map[string]bool{"": true}
	tables := []string{
		"records",
		"events",
		"stream_messages",
		"work_queue",
		"step_checkpoints",
		"sessions",
		"idempotency",
		"hypothesis_ledger",
		"investigation_findings",
		"investigation_rounds",
		"investigation_partitions",
		"observation_archive",
	}
	for _, tbl := range tables {
		rows, err := s.reader().Query(`SELECT DISTINCT tenant_id FROM ` + tbl)
		if err != nil {
			return nil, fmt.Errorf("distinct tenants on %s: %w", tbl, err)
		}
		for rows.Next() {
			var tid sql.NullString
			if err := rows.Scan(&tid); err != nil {
				_ = rows.Close()
				return nil, err
			}
			seen[tid.String] = true
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
	}
	out := make([]string, 0, len(seen))
	for tid := range seen {
		out = append(out, tid)
	}
	sort.Strings(out)
	return out, nil
}

func isFinishedInvestigation(run model.InvestigationRun) bool {
	status := strings.ToLower(strings.TrimSpace(run.Status))
	if status == "" {
		status = strings.ToLower(strings.TrimSpace(run.State))
	}
	switch status {
	case model.InvestigationCompleted, model.InvestigationIncomplete, model.InvestigationCancelled, model.InvestigationFailed, model.InvestigationBudget:
		return true
	case model.InvestigationQueued, model.InvestigationRunning:
		return false
	default:
		// Any future status counts as finished only when FinishedAt is recorded.
		return strings.TrimSpace(run.FinishedAt) != ""
	}
}

func (s *Store) retainDiscovery(cutoff string, policy RetentionPolicy) ([]ArchiveResult, error) {
	// Classify all investigation_run rows for this tenant so unfinished runs
	// (queued/running) are never pruned and finished runs expire as a whole.
	runQuery, runArgs := s.bindTenant(`SELECT id, body, created_at FROM records WHERE kind = 'investigation_run'`, nil, "", true)
	rows, err := s.db.Query(s.q(runQuery), runArgs...)
	if err != nil {
		return nil, err
	}
	knownRunIDs := map[string]bool{}
	finishedExpiredRuns := map[string]bool{}
	finishedExpiredSnaps := map[string]bool{}
	activeRunIDs := map[string]bool{}
	activeRunSnaps := map[string]bool{}
	for rows.Next() {
		var id, body string
		var created sql.NullString
		if err := rows.Scan(&id, &body, &created); err != nil {
			_ = rows.Close()
			return nil, err
		}
		knownRunIDs[id] = true
		var run model.InvestigationRun
		_ = json.Unmarshal([]byte(body), &run)
		ageAt := strings.TrimSpace(run.FinishedAt)
		if ageAt == "" {
			ageAt = created.String
		}
		if ageAt == "" {
			ageAt = run.CreatedAt
		}
		if isFinishedInvestigation(run) {
			if ageAt != "" && ageAt < cutoff {
				finishedExpiredRuns[id] = true
				if run.SnapshotID != "" {
					finishedExpiredSnaps[run.SnapshotID] = true
				}
			}
		} else {
			activeRunIDs[id] = true
			if run.SnapshotID != "" {
				activeRunSnaps[run.SnapshotID] = true
			}
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	childEligible := func(invID, created string) bool {
		if activeRunIDs[invID] {
			return false
		}
		if finishedExpiredRuns[invID] {
			return true
		}
		// Treat expired rows whose run no longer exists as orphans so a
		// previous partial failure or pre-existing orphan is still cleaned up.
		return !knownRunIDs[invID] && created != "" && created < cutoff
	}

	var out []ArchiveResult

	// Archive and delete children and snapshots BEFORE the investigation_run
	// row so that if any step fails midway, the run row remains and the next
	// retention pass finishes cleaning up every remaining child.

	// 1. hypothesis_ledger
	hypRes, err := s.archiveFilteredRows(
		"hypothesis_ledger",
		`SELECT id, domain_id, investigation_id, fingerprint, snapshot_hash, status, body, created_at, updated_at FROM hypothesis_ledger`,
		nil,
		policy,
		func(rows *sql.Rows) (string, map[string]any, bool, error) {
			var id, domainID, invID, fp, snapHash, status, body, created, updated string
			if err := rows.Scan(&id, &domainID, &invID, &fp, &snapHash, &status, &body, &created, &updated); err != nil {
				return "", nil, false, err
			}
			if !childEligible(invID, created) {
				return "", nil, false, nil
			}
			return id, map[string]any{
				"id": id, "domain_id": domainID, "investigation_id": invID,
				"fingerprint": fp, "snapshot_hash": snapHash, "status": status,
				"body": jsonOrString(body), "created_at": created, "updated_at": updated,
			}, true, nil
		},
		`DELETE FROM hypothesis_ledger WHERE id = ?`,
	)
	if err != nil {
		return out, err
	}
	out = append(out, hypRes)

	// 2. investigation_findings
	fndRes, err := s.archiveFilteredRows(
		"investigation_findings",
		`SELECT id, investigation_id, domain_id, round, author_id, kind, execution_status, body, created_at FROM investigation_findings`,
		nil,
		policy,
		func(rows *sql.Rows) (string, map[string]any, bool, error) {
			var id, invID, domainID, authorID, kind, execStatus, body, created string
			var round int
			if err := rows.Scan(&id, &invID, &domainID, &round, &authorID, &kind, &execStatus, &body, &created); err != nil {
				return "", nil, false, err
			}
			if !childEligible(invID, created) {
				return "", nil, false, nil
			}
			return id, map[string]any{
				"id": id, "investigation_id": invID, "domain_id": domainID,
				"round": round, "author_id": authorID, "kind": kind,
				"execution_status": execStatus, "body": jsonOrString(body), "created_at": created,
			}, true, nil
		},
		`DELETE FROM investigation_findings WHERE id = ?`,
	)
	if err != nil {
		return out, err
	}
	out = append(out, fndRes)

	// 3. investigation_rounds
	rndRes, err := s.archiveFilteredRows(
		"investigation_rounds",
		`SELECT id, investigation_id, round, body, created_at FROM investigation_rounds`,
		nil,
		policy,
		func(rows *sql.Rows) (string, map[string]any, bool, error) {
			var id, invID, body, created string
			var round int
			if err := rows.Scan(&id, &invID, &round, &body, &created); err != nil {
				return "", nil, false, err
			}
			if !childEligible(invID, created) {
				return "", nil, false, nil
			}
			return id, map[string]any{
				"id": id, "investigation_id": invID, "round": round,
				"body": jsonOrString(body), "created_at": created,
			}, true, nil
		},
		`DELETE FROM investigation_rounds WHERE id = ?`,
	)
	if err != nil {
		return out, err
	}
	out = append(out, rndRes)

	// 4. investigation_partitions
	partRes, err := s.archiveFilteredRows(
		"investigation_partitions",
		`SELECT id, investigation_id, partition_key, status, holder, fencing_token, lease_until, body, created_at, updated_at FROM investigation_partitions`,
		nil,
		policy,
		func(rows *sql.Rows) (string, map[string]any, bool, error) {
			var id, invID, partKey, status, body, created, updated string
			var holder, fence, leaseUntil sql.NullString
			if err := rows.Scan(&id, &invID, &partKey, &status, &holder, &fence, &leaseUntil, &body, &created, &updated); err != nil {
				return "", nil, false, err
			}
			if status == "running" || !childEligible(invID, created) {
				return "", nil, false, nil
			}
			return id, map[string]any{
				"id": id, "investigation_id": invID, "partition_key": partKey,
				"status": status, "holder": holder.String, "fencing_token": fence.String,
				"lease_until": leaseUntil.String, "body": jsonOrString(body),
				"created_at": created, "updated_at": updated,
			}, true, nil
		},
		`DELETE FROM investigation_partitions WHERE id = ?`,
	)
	if err != nil {
		return out, err
	}
	out = append(out, partRes)

	// 5. dataset_snapshot: archive snapshots belonging to finished expired runs,
	// or orphan/standalone expired snapshots not referenced by any active run.
	snapRes, err := s.archiveFilteredRows(
		"dataset_snapshot",
		`SELECT kind, id, body, created_at FROM records WHERE kind = 'dataset_snapshot'`,
		nil,
		policy,
		func(rows *sql.Rows) (string, map[string]any, bool, error) {
			var kind, id, body string
			var created sql.NullString
			if err := rows.Scan(&kind, &id, &body, &created); err != nil {
				return "", nil, false, err
			}
			var snap model.DatasetSnapshot
			_ = json.Unmarshal([]byte(body), &snap)
			if activeRunSnaps[id] || (snap.RunID != "" && activeRunIDs[snap.RunID]) {
				return "", nil, false, nil
			}
			eligible := finishedExpiredSnaps[id] || (snap.RunID != "" && finishedExpiredRuns[snap.RunID]) || (!knownRunIDs[snap.RunID] && created.String != "" && created.String < cutoff)
			if !eligible {
				return "", nil, false, nil
			}
			return id, map[string]any{"kind": kind, "id": id, "body": jsonOrString(body), "created_at": created.String}, true, nil
		},
		`DELETE FROM records WHERE kind = 'dataset_snapshot' AND id = ?`,
	)
	if err != nil {
		return out, err
	}
	out = append(out, snapRes)

	// 6. investigation_run: archive only finished expired runs LAST so any
	// earlier failure can safely retry on the next pass.
	runRes, err := s.archiveFilteredRows(
		"investigation_run",
		`SELECT kind, id, body, created_at FROM records WHERE kind = 'investigation_run'`,
		nil,
		policy,
		func(rows *sql.Rows) (string, map[string]any, bool, error) {
			var kind, id, body string
			var created sql.NullString
			if err := rows.Scan(&kind, &id, &body, &created); err != nil {
				return "", nil, false, err
			}
			if !finishedExpiredRuns[id] {
				return "", nil, false, nil
			}
			return id, map[string]any{"kind": kind, "id": id, "body": jsonOrString(body), "created_at": created.String}, true, nil
		},
		`DELETE FROM records WHERE kind = 'investigation_run' AND id = ?`,
	)
	if err != nil {
		return out, err
	}
	out = append(out, runRes)

	// 7. observation_archive
	obsRes, err := s.archiveQuery(
		"observation_archive",
		`SELECT id, case_id, domain_id, content_hash, body, created_at FROM observation_archive WHERE created_at < ?`,
		cutoff,
		policy,
		func(rows *sql.Rows) (map[string]any, error) {
			var id, caseID, domainID, contentHash, body, created string
			if err := rows.Scan(&id, &caseID, &domainID, &contentHash, &body, &created); err != nil {
				return nil, err
			}
			return map[string]any{
				"id": id, "case_id": caseID, "domain_id": domainID,
				"content_hash": contentHash, "body": jsonOrString(body), "created_at": created,
			}, nil
		},
		`DELETE FROM observation_archive WHERE created_at < ?`,
		cutoff,
	)
	if err != nil {
		return out, err
	}
	out = append(out, obsRes)

	return out, nil
}

func (s *Store) archiveFilteredRows(
	kind, baseQuery string,
	baseArgs []any,
	policy RetentionPolicy,
	scan func(*sql.Rows) (string, map[string]any, bool, error),
	delByID string,
) (ArchiveResult, error) {
	tenantID := s.currentTenantID()
	hasWhere := strings.Contains(strings.ToUpper(baseQuery), " WHERE ")
	query, args := s.bindTenant(baseQuery, baseArgs, "", hasWhere)
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return ArchiveResult{}, err
	}
	defer rows.Close()

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	var deleteIDs []string
	for rows.Next() {
		id, item, keep, err := scan(rows)
		if err != nil {
			_ = gz.Close()
			return ArchiveResult{}, err
		}
		if !keep {
			continue
		}
		item = redactArchiveItem(item)
		raw, err := json.Marshal(item)
		if err != nil {
			_ = gz.Close()
			return ArchiveResult{}, err
		}
		if _, err := gz.Write(append(raw, '\n')); err != nil {
			_ = gz.Close()
			return ArchiveResult{}, err
		}
		deleteIDs = append(deleteIDs, id)
	}
	if err := rows.Err(); err != nil {
		_ = gz.Close()
		return ArchiveResult{}, err
	}
	if err := gz.Close(); err != nil {
		return ArchiveResult{}, err
	}
	if len(deleteIDs) == 0 {
		return ArchiveResult{Kind: kind, TenantID: tenantID, Rows: 0}, nil
	}
	dest, err := writeArchive(policy, tenantID, kind, buf.Bytes())
	if err != nil {
		return ArchiveResult{}, err
	}
	for _, id := range deleteIDs {
		delQuery, delArgs := s.bindTenant(delByID, []any{id}, "", true)
		if err := s.retryBusy(func() error {
			_, execErr := s.db.Exec(s.q(delQuery), delArgs...)
			return execErr
		}); err != nil {
			return ArchiveResult{}, err
		}
	}
	_ = s.retryBusy(func() error {
		_, execErr := s.db.Exec(s.q(`INSERT INTO archive_runs(id, kind, destination, row_count, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?)`),
			ids.New("arch"), kind, dest, len(deleteIDs), clock.Format(time.Now().UTC()), tenantID)
		return execErr
	})
	return ArchiveResult{Kind: kind, TenantID: tenantID, Rows: len(deleteIDs), Destination: dest}, nil
}

func jsonOrString(raw string) any {
	if json.Valid([]byte(raw)) {
		return json.RawMessage(raw)
	}
	return raw
}

func sanitizeArchiveTenant(tenantID string) string {
	if tenantID == "" {
		return "default"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(tenantID) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	safe := strings.Trim(b.String(), "_")
	hash := sha256HexStore([]byte(tenantID))[:12]
	if safe == "" {
		return "tenant-" + hash
	}
	return safe + "-" + hash
}

func (s *Store) archiveQuery(kind, query, cutoff string, policy RetentionPolicy, scan func(*sql.Rows) (map[string]any, error), del, delArg string) (ArchiveResult, error) {
	tenantID := s.currentTenantID()
	query, args := s.bindTenant(query, []any{cutoff}, "", true)
	if kind == "events" {
		query += ` ORDER BY seq`
	}
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return ArchiveResult{}, err
	}
	defer rows.Close()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	count := 0
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			_ = gz.Close()
			return ArchiveResult{}, err
		}
		item = redactArchiveItem(item)
		raw, err := json.Marshal(item)
		if err != nil {
			_ = gz.Close()
			return ArchiveResult{}, err
		}
		if _, err := gz.Write(append(raw, '\n')); err != nil {
			_ = gz.Close()
			return ArchiveResult{}, err
		}
		count++
	}
	if err := rows.Err(); err != nil {
		_ = gz.Close()
		return ArchiveResult{}, err
	}
	if err := gz.Close(); err != nil {
		return ArchiveResult{}, err
	}
	if count == 0 {
		return ArchiveResult{Kind: kind, TenantID: tenantID, Rows: 0}, nil
	}
	dest, err := writeArchive(policy, tenantID, kind, buf.Bytes())
	if err != nil {
		return ArchiveResult{}, err
	}
	delQuery, delArgs := s.bindTenant(del, []any{delArg}, "", true)
	if err := s.retryBusy(func() error {
		_, execErr := s.db.Exec(s.q(delQuery), delArgs...)
		return execErr
	}); err != nil {
		return ArchiveResult{}, err
	}
	_ = s.retryBusy(func() error {
		_, execErr := s.db.Exec(s.q(`INSERT INTO archive_runs(id, kind, destination, row_count, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?)`),
			ids.New("arch"), kind, dest, count, clock.Format(time.Now().UTC()), tenantID)
		return execErr
	})
	return ArchiveResult{Kind: kind, TenantID: tenantID, Rows: count, Destination: dest}, nil
}

func writeArchive(policy RetentionPolicy, tenantID, kind string, payload []byte) (string, error) {
	tenantDir := sanitizeArchiveTenant(tenantID)
	name := kind + "-" + time.Now().UTC().Format("20060102T150405Z") + "-" + ids.New("arc") + ".jsonl.gz"
	if policy.S3Bucket != "" {
		key := strings.Trim(policy.S3Prefix, "/")
		if key != "" {
			key += "/"
		}
		key += tenantDir + "/" + name
		if err := putS3(policy, key, payload); err != nil {
			return "", err
		}
		return "s3://" + policy.S3Bucket + "/" + key, nil
	}
	dir := policy.ArchiveDir
	if dir == "" {
		dir = filepath.Join(".agent-factory", "archive")
	}
	dir = filepath.Join(dir, tenantDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// Backup writes an online copy. SQLite uses VACUUM INTO. Postgres requires pg_dump.
func (s *Store) Backup(dest string) error {
	if strings.TrimSpace(dest) == "" {
		return fmt.Errorf("backup destination is required")
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil && filepath.Dir(dest) != "." {
		return err
	}
	if s.dialect == SQLite {
		_ = os.Remove(dest)
		quoted := "'" + strings.ReplaceAll(dest, "'", "''") + "'"
		_, err := s.db.Exec(`VACUUM INTO ` + quoted)
		return err
	}
	path, err := exec.LookPath("pg_dump")
	if err != nil {
		return fmt.Errorf("pg_dump is required for postgres backup")
	}
	args := []string{"--no-owner", "--format=custom", "--file", dest}
	env := append(os.Environ(), "PGDATABASE="+postgresDatabaseName(s))
	if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
		sanitized, password := stripDSNPassword(dsn)
		args = append(args, sanitized)
		if password != "" {
			env = append(env, "PGPASSWORD="+password)
		}
	}
	cmd := exec.Command(path, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("pg_dump: %v %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func stripDSNPassword(dsn string) (string, string) {
	parsed, err := url.Parse(dsn)
	if err != nil || parsed.User == nil {
		return dsn, ""
	}
	password, _ := parsed.User.Password()
	parsed.User = url.User(parsed.User.Username())
	return parsed.String(), password
}

func postgresDatabaseName(s *Store) string {
	var name string
	_ = s.db.QueryRow(`SELECT current_database()`).Scan(&name)
	return name
}

// RotateSecrets wraps the stored data key under the current KEK, then re-encrypts
// stored webhook, session, and connector secrets with it.
func (s *Store) RotateSecrets() (int, error) {
	if err := secrets.RotateProcessDEK(s); err != nil {
		return 0, err
	}
	n := 0
	rows, err := s.db.Query(`SELECT tenant_id, id, secret FROM inbound_triggers WHERE secret IS NOT NULL AND secret <> ''`)
	if err != nil {
		return 0, err
	}
	type pair struct{ tenant, id, secret string }
	var items []pair
	for rows.Next() {
		var item pair
		if err := rows.Scan(&item.tenant, &item.id, &item.secret); err != nil {
			_ = rows.Close()
			return n, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return n, err
	}
	_ = rows.Close()
	for _, item := range items {
		rotated, err := secrets.RotateAAD(item.secret, "inbound_triggers:"+item.id+":secret")
		if err != nil {
			return n, err
		}
		if _, err := s.db.Exec(s.q(`UPDATE inbound_triggers SET secret = ? WHERE tenant_id = ? AND id = ?`), rotated, item.tenant, item.id); err != nil {
			return n, err
		}
		n++
	}
	meta, err := s.GetMeta("auth_session_secret")
	if err != nil {
		return n, err
	}
	if meta != "" {
		if err := s.SetMeta("auth_session_secret", meta); err != nil {
			return n, err
		}
		n++
	}
	rotated, err := s.rotateConnectorSecrets()
	if err != nil {
		return n, err
	}
	return n + rotated, nil
}

// SaveEncryptionKey stores a wrapped process DEK.
func (s *Store) SaveEncryptionKey(id, wrappedDEK, kekID, createdAt string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO encryption_keys(id, wrapped_dek, kek_id, created_at) VALUES (?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET wrapped_dek = excluded.wrapped_dek, kek_id = excluded.kek_id, created_at = excluded.created_at, retired_at = NULL`),
			id, wrappedDEK, kekID, createdAt)
		return err
	})
}

// ActiveEncryptionKey returns the current wrapped process DEK.
func (s *Store) ActiveEncryptionKey() (id, wrappedDEK, kekID string, err error) {
	err = s.retryBusy(func() error {
		id, wrappedDEK, kekID = "", "", ""
		scanErr := s.reader().QueryRow(`SELECT id, wrapped_dek, kek_id FROM encryption_keys WHERE retired_at IS NULL ORDER BY created_at DESC LIMIT 1`).Scan(&id, &wrappedDEK, &kekID)
		if scanErr == sql.ErrNoRows {
			return nil
		}
		return scanErr
	})
	return id, wrappedDEK, kekID, err
}

func putS3(policy RetentionPolicy, key string, payload []byte) error {
	return putS3Object(policy, key, payload)
}

func redactArchiveItem(item map[string]any) map[string]any {
	if item == nil {
		return item
	}
	for _, key := range []string{"body", "payload", "result"} {
		switch raw := item[key].(type) {
		case json.RawMessage:
			if decoded, err := redact.DecodeJSON(raw); err == nil {
				item[key] = decoded
			}
		case string:
			if decoded, err := redact.DecodeJSON([]byte(raw)); err == nil {
				item[key] = decoded
			}
		}
	}
	safe, _ := redact.PersonalValue(redact.Value(item)).(map[string]any)
	if safe == nil {
		return item
	}
	return safe
}
