package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
)

// LessonUsage is one indexed link from a lesson to a proposal or action.
type LessonUsage struct {
	LessonID    string
	SubjectKind string
	SubjectID   string
	CaseID      string
}

func schemaV25SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS lesson_usage (
			tenant_id TEXT NOT NULL DEFAULT '',
			lesson_id TEXT NOT NULL,
			subject_kind TEXT NOT NULL,
			subject_id TEXT NOT NULL,
			case_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, lesson_id, subject_kind, subject_id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_lesson_usage_subject
			ON lesson_usage (tenant_id, subject_kind, subject_id)`,
	}
}

func schemaV25DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_lesson_usage_subject`,
		`DROP TABLE IF EXISTS lesson_usage`,
	}
}

func (s *Store) applySchemaV25() error {
	if err := s.execAll(schemaV25SQL()); err != nil {
		return err
	}
	return s.backfillLessonUsage()
}

func (s *Store) MigrateDownV25() error {
	return s.execAll(schemaV25DownSQL())
}

func (s *Store) backfillLessonUsage() error {
	const batch = 200
	lastTenant, lastKind, lastID := "", "", ""
	for {
		rows, err := s.db.Query(s.q(`SELECT COALESCE(tenant_id, ''), kind, id, body FROM records
			WHERE kind IN ('proposal', 'action')
			AND (COALESCE(tenant_id, '') > ? OR (COALESCE(tenant_id, '') = ? AND kind > ?) OR (COALESCE(tenant_id, '') = ? AND kind = ? AND id > ?))
			ORDER BY 1, 2, 3 LIMIT ?`), lastTenant, lastTenant, lastKind, lastTenant, lastKind, lastID, batch)
		if err != nil {
			return err
		}
		type row struct {
			tenant, kind, id, body string
		}
		var items []row
		for rows.Next() {
			var item row
			if err := rows.Scan(&item.tenant, &item.kind, &item.id, &item.body); err != nil {
				_ = rows.Close()
				return err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return err
		}
		_ = rows.Close()
		if len(items) == 0 {
			return nil
		}
		for _, item := range items {
			if err := s.replaceLessonUsage(nil, item.tenant, item.kind, item.id, []byte(item.body)); err != nil {
				return fmt.Errorf("backfill lesson_usage %s %s: %w", item.kind, item.id, err)
			}
			lastTenant, lastKind, lastID = item.tenant, item.kind, item.id
		}
		if len(items) < batch {
			return nil
		}
	}
}

func lessonUsageKind(kind string) bool {
	return kind == "proposal" || kind == "action"
}

func parseLessonUsage(raw []byte) (caseID string, lessonIDs []string) {
	var body struct {
		CaseID    string   `json:"case_id"`
		LessonIDs []string `json:"lesson_ids"`
	}
	_ = json.Unmarshal(raw, &body)
	seen := map[string]bool{}
	for _, id := range body.LessonIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		lessonIDs = append(lessonIDs, id)
	}
	return body.CaseID, lessonIDs
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func (s *Store) execTarget(tx *sql.Tx) execer {
	if tx != nil {
		return tx
	}
	return s.db
}

func (s *Store) syncLessonUsageTx(tx *sql.Tx, kind, id string, raw []byte, tenant string) error {
	if !lessonUsageKind(kind) {
		return nil
	}
	// Do not probe s.db here: PutTx already holds the SQLite connection.
	return s.replaceLessonUsage(tx, tenant, kind, id, raw)
}

func (s *Store) replaceLessonUsage(tx *sql.Tx, tenant, kind, id string, raw []byte) error {
	db := s.execTarget(tx)
	if _, err := db.Exec(s.q(`DELETE FROM lesson_usage WHERE tenant_id = ? AND subject_kind = ? AND subject_id = ?`), tenant, kind, id); err != nil {
		return err
	}
	caseID, lessonIDs := parseLessonUsage(raw)
	for _, lessonID := range lessonIDs {
		if _, err := db.Exec(s.q(`INSERT INTO lesson_usage(tenant_id, lesson_id, subject_kind, subject_id, case_id) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, lesson_id, subject_kind, subject_id) DO UPDATE SET case_id = excluded.case_id`),
			tenant, lessonID, kind, id, caseID); err != nil {
			return err
		}
	}
	return nil
}

// ListLessonUsage returns proposals and actions that recorded the lesson.
func (s *Store) ListLessonUsage(lessonID string) ([]LessonUsage, error) {
	query, args := s.bindTenant(`SELECT lesson_id, subject_kind, subject_id, case_id FROM lesson_usage WHERE lesson_id = ?`, []any{lessonID}, "", true)
	query += ` ORDER BY subject_kind, subject_id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LessonUsage
	for rows.Next() {
		var item LessonUsage
		if err := rows.Scan(&item.LessonID, &item.SubjectKind, &item.SubjectID, &item.CaseID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
