package store

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

// RetentionPolicy is the TTL window for archival.
type RetentionPolicy struct {
	EventsTTL      time.Duration
	WorkTTL        time.Duration
	SessionsTTL    time.Duration
	IdempotencyTTL time.Duration
	ArchiveDir     string
	S3Bucket       string
	S3Prefix       string
	S3Endpoint     string
	S3Region       string
}

// RetentionFromEnv loads TTL policy from the environment. Zero disables a class.
func RetentionFromEnv() RetentionPolicy {
	return RetentionPolicy{
		EventsTTL:      parseDurationEnv("AGENT_FACTORY_RETENTION_EVENTS"),
		WorkTTL:        parseDurationEnv("AGENT_FACTORY_RETENTION_WORK"),
		SessionsTTL:    parseDurationEnv("AGENT_FACTORY_RETENTION_SESSIONS"),
		IdempotencyTTL: parseDurationEnv("AGENT_FACTORY_RETENTION_IDEMPOTENCY"),
		ArchiveDir:     firstEnv("AGENT_FACTORY_ARCHIVE_DIR", filepath.Join(".agent-factory", "archive")),
		S3Bucket:       strings.TrimSpace(os.Getenv("AGENT_FACTORY_ARCHIVE_S3_BUCKET")),
		S3Prefix:       strings.TrimSpace(os.Getenv("AGENT_FACTORY_ARCHIVE_S3_PREFIX")),
		S3Endpoint:     strings.TrimSpace(os.Getenv("AGENT_FACTORY_ARCHIVE_S3_ENDPOINT")),
		S3Region:       firstEnv("AGENT_FACTORY_ARCHIVE_S3_REGION", firstEnv("AWS_REGION", "us-east-1")),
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
		got, err := s.archiveQuery("events", `SELECT seq, at, kind, body FROM events WHERE at < ? ORDER BY seq`, clock.Format(now.Add(-policy.EventsTTL)), policy, func(rows *sql.Rows) (map[string]any, error) {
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
	return out, nil
}

func (s *Store) archiveQuery(kind, query, cutoff string, policy RetentionPolicy, scan func(*sql.Rows) (map[string]any, error), del, delArg string) (ArchiveResult, error) {
	rows, err := s.db.Query(s.q(query), cutoff)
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
		return ArchiveResult{Kind: kind, Rows: 0}, nil
	}
	dest, err := writeArchive(policy, kind, buf.Bytes())
	if err != nil {
		return ArchiveResult{}, err
	}
	if _, err := s.db.Exec(s.q(del), delArg); err != nil {
		return ArchiveResult{}, err
	}
	_, _ = s.db.Exec(s.q(`INSERT INTO archive_runs(id, kind, destination, row_count, created_at) VALUES (?, ?, ?, ?, ?)`),
		ids.New("arch"), kind, dest, count, clock.Format(time.Now().UTC()))
	return ArchiveResult{Kind: kind, Rows: count, Destination: dest}, nil
}

func writeArchive(policy RetentionPolicy, kind string, payload []byte) (string, error) {
	name := kind + "-" + time.Now().UTC().Format("20060102T150405Z") + ".jsonl.gz"
	if policy.S3Bucket != "" {
		key := strings.Trim(policy.S3Prefix, "/")
		if key != "" {
			key += "/"
		}
		key += name
		if err := putS3(policy, key, payload); err != nil {
			return "", err
		}
		return "s3://" + policy.S3Bucket + "/" + key, nil
	}
	dir := policy.ArchiveDir
	if dir == "" {
		dir = filepath.Join(".agent-factory", "archive")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, payload, 0o644); err != nil {
		return "", err
	}
	return path, nil
}

// Backup writes an online copy. SQLite uses VACUUM INTO. Postgres uses pg_dump when available, otherwise a JSONL dump.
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
	if path, err := exec.LookPath("pg_dump"); err == nil {
		cmd := exec.Command(path, "--no-owner", "--format=custom", "--file", dest)
		cmd.Env = append(os.Environ(), "PGDATABASE="+postgresDatabaseName(s))
		if dsn := strings.TrimSpace(os.Getenv("DATABASE_URL")); dsn != "" {
			cmd = exec.Command(path, "--no-owner", "--format=custom", "--file", dest, dsn)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			return fmt.Errorf("pg_dump: %v %s", err, strings.TrimSpace(string(out)))
		}
		return nil
	}
	return s.dumpJSONL(dest)
}

func postgresDatabaseName(s *Store) string {
	var name string
	_ = s.db.QueryRow(`SELECT current_database()`).Scan(&name)
	return name
}

func (s *Store) dumpJSONL(dest string) error {
	f, err := os.Create(dest)
	if err != nil {
		return err
	}
	defer f.Close()
	tables := []string{"records", "events", "work_queue", "sessions", "idempotency", "meta"}
	for _, table := range tables {
		rows, err := s.db.Query(`SELECT * FROM ` + table)
		if err != nil {
			return err
		}
		cols, err := rows.Columns()
		if err != nil {
			_ = rows.Close()
			return err
		}
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				_ = rows.Close()
				return err
			}
			item := map[string]any{"table": table}
			for i, col := range cols {
				item[col] = vals[i]
			}
			raw, _ := json.Marshal(item)
			if _, err := f.Write(append(raw, '\n')); err != nil {
				_ = rows.Close()
				return err
			}
		}
		_ = rows.Close()
	}
	return nil
}

// RotateSecrets re-encrypts stored webhook and session secrets under the current KEK.
func (s *Store) RotateSecrets() (int, error) {
	n := 0
	rows, err := s.db.Query(`SELECT id, secret FROM inbound_triggers WHERE secret IS NOT NULL AND secret <> ''`)
	if err != nil {
		return 0, err
	}
	type pair struct{ id, secret string }
	var items []pair
	for rows.Next() {
		var item pair
		if err := rows.Scan(&item.id, &item.secret); err != nil {
			_ = rows.Close()
			return n, err
		}
		items = append(items, item)
	}
	_ = rows.Close()
	for _, item := range items {
		rotated, err := secrets.Rotate(item.secret)
		if err != nil {
			return n, err
		}
		if _, err := s.db.Exec(s.q(`UPDATE inbound_triggers SET secret = ? WHERE id = ?`), rotated, item.id); err != nil {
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
	return n, nil
}

func putS3(policy RetentionPolicy, key string, payload []byte) error {
	return putS3Object(policy, key, payload)
}
