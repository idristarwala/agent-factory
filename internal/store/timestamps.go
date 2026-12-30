package store

import (
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/idristarwala/agent-factory/internal/clock"
)

var timestampColumns = []struct {
	table   string
	columns []string
}{
	{"events", []string{"at"}},
	{"work_queue", []string{"lease_until", "next_attempt_at", "created_at"}},
	{"schema_migrations", []string{"applied_at"}},
	{"credentials", []string{"created_at"}},
	{"sessions", []string{"expires_at", "created_at"}},
	{"model_usage", []string{"created_at"}},
	{"decision_pins", []string{"created_at", "released_at"}},
	{"proposal_sets", []string{"created_at", "decided_at"}},
	{"bulk_previews", []string{"created_at"}},
	{"eval_runs", []string{"created_at"}},
	{"inbound_triggers", []string{"last_run_at", "next_run_at", "created_at", "updated_at"}},
	{"trigger_runs", []string{"created_at"}},
	{"case_images", []string{"created_at"}},
	{"lineage_edges", []string{"created_at"}},
	{"addons", []string{"created_at"}},
	{"addon_pins", []string{"pinned_at"}},
	{"case_board_messages", []string{"created_at"}},
	{"memories", []string{"created_at", "updated_at"}},
	{"anti_precedents", []string{"created_at"}},
	{"memory_embeddings", []string{"created_at"}},
	{"memory_recalls", []string{"created_at"}},
	{"api_tokens", []string{"expires_at", "created_at", "last_used_at"}},
	{"review_claims", []string{"claimed_until", "claimed_at", "renewed_at"}},
	{"oidc_states", []string{"created_at", "expires_at"}},
	{"force_overrides", []string{"created_at", "settled_at"}},
	{"durable_streams", []string{"created_at", "closed_at"}},
	{"stream_messages", []string{"created_at"}},
	{"deferred_tool_requests", []string{"created_at", "resolved_at"}},
	{"step_checkpoints", []string{"created_at"}},
	{"encryption_keys", []string{"created_at", "retired_at"}},
	{"archive_runs", []string{"created_at"}},
}

func schemaV8SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS governance_state (
			key TEXT NOT NULL,
			value TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, key)
		)`,
	}
}

func schemaV8DownSQL() []string {
	return []string{
		`DROP TABLE IF EXISTS governance_state`,
	}
}

func (s *Store) normalizeStoredTimestamps() error {
	for _, spec := range timestampColumns {
		if err := s.normalizeTableColumns(spec.table, spec.columns); err != nil {
			if isMissingTable(err) {
				continue
			}
			return err
		}
	}
	return s.normalizeRecordBodies()
}

func isMissingTable(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such table") || strings.Contains(msg, "does not exist")
}

func (s *Store) normalizeTableColumns(table string, columns []string) error {
	pk := "id"
	switch table {
	case "events":
		pk = "seq"
	case "schema_migrations":
		pk = "version"
	case "credentials":
		pk = "actor_id"
	case "review_claims":
		pk = "case_id"
	case "durable_streams":
		pk = "id"
	case "stream_messages":
		pk = "seq"
	}
	query := `SELECT ` + pk
	for _, col := range columns {
		query += `, ` + col
	}
	query += ` FROM ` + table
	rows, err := s.reader().Query(query)
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		id     any
		values []sql.NullString
	}
	var pending []row
	for rows.Next() {
		item := row{values: make([]sql.NullString, len(columns))}
		dest := make([]any, 0, 1+len(columns))
		dest = append(dest, &item.id)
		for i := range item.values {
			dest = append(dest, &item.values[i])
		}
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range pending {
		sets := []string{}
		args := []any{}
		changed := false
		for i, col := range columns {
			if !item.values[i].Valid || item.values[i].String == "" {
				continue
			}
			norm := clock.Normalize(item.values[i].String)
			if norm == item.values[i].String {
				continue
			}
			sets = append(sets, col+" = ?")
			args = append(args, norm)
			changed = true
		}
		if !changed {
			continue
		}
		args = append(args, item.id)
		if _, err := s.db.Exec(s.q(`UPDATE `+table+` SET `+strings.Join(sets, ", ")+` WHERE `+pk+` = ?`), args...); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) normalizeRecordBodies() error {
	rows, err := s.reader().Query(`SELECT kind, id, body FROM records`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type rec struct {
		kind, id, body string
	}
	var pending []rec
	for rows.Next() {
		var item rec
		if err := rows.Scan(&item.kind, &item.id, &item.body); err != nil {
			return err
		}
		pending = append(pending, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range pending {
		var payload any
		if err := json.Unmarshal([]byte(item.body), &payload); err != nil {
			continue
		}
		normalized, changed := normalizeJSONTimestamps(payload)
		if !changed {
			continue
		}
		raw, err := json.Marshal(normalized)
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(s.q(`UPDATE records SET body = ? WHERE kind = ? AND id = ?`), string(raw), item.kind, item.id); err != nil {
			return err
		}
	}
	return nil
}

func normalizeJSONTimestamps(v any) (any, bool) {
	switch t := v.(type) {
	case map[string]any:
		changed := false
		for key, value := range t {
			if s, ok := value.(string); ok && looksLikeTimestampKey(key) {
				norm := clock.Normalize(s)
				if norm != s {
					t[key] = norm
					changed = true
				}
				continue
			}
			next, nested := normalizeJSONTimestamps(value)
			if nested {
				t[key] = next
				changed = true
			}
		}
		return t, changed
	case []any:
		changed := false
		for i, item := range t {
			next, nested := normalizeJSONTimestamps(item)
			if nested {
				t[i] = next
				changed = true
			}
		}
		return t, changed
	default:
		return v, false
	}
}

func looksLikeTimestampKey(key string) bool {
	switch key {
	case "created_at", "updated_at", "decided_at", "sent_at", "recorded_at", "observed_at",
		"expires_at", "ends_at", "undone_at", "verified_at", "started_at", "finished_at",
		"evaluated_at", "last_run_at", "next_run_at", "pinned_at", "released_at", "applied_at",
		"lease_until", "next_attempt_at":
		return true
	default:
		return strings.HasSuffix(key, "_at")
	}
}
