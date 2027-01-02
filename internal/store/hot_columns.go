package store

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/clock"
)

func (s *Store) migrationApplied(version int) (bool, error) {
	var n int
	err := s.db.QueryRow(s.q(`SELECT COUNT(*) FROM schema_migrations WHERE version = ?`), version).Scan(&n)
	if err != nil {
		if isMissingTable(err) {
			return false, nil
		}
		return false, err
	}
	return n > 0, nil
}

func (s *Store) migrateV13(backfill bool) error {
	createdDecl := "TEXT"
	if s.dialect == Postgres {
		createdDecl = "TIMESTAMPTZ"
	}
	adds := []struct{ table, column, decl string }{
		{"records", "domain_id", "TEXT"},
		{"records", "state", "TEXT"},
		{"records", "case_id", "TEXT"},
		{"records", "created_at", createdDecl},
		{"records", "tenant_id", "TEXT"},
		{"events", "tenant_id", "TEXT"},
		{"events", "domain_id", "TEXT"},
		{"work_queue", "tenant_id", "TEXT"},
		{"sessions", "tenant_id", "TEXT"},
		{"idempotency", "created_at", createdDecl},
		{"idempotency", "tenant_id", "TEXT"},
		{"model_usage", "tenant_id", "TEXT"},
		{"budget", "tenant_id", "TEXT"},
		{"reservations", "tenant_id", "TEXT"},
		{"decision_pins", "tenant_id", "TEXT"},
		{"proposal_sets", "tenant_id", "TEXT"},
		{"bulk_previews", "tenant_id", "TEXT"},
		{"eval_runs", "tenant_id", "TEXT"},
		{"inbound_triggers", "tenant_id", "TEXT"},
		{"trigger_runs", "tenant_id", "TEXT"},
		{"memories", "tenant_id", "TEXT"},
		{"anti_precedents", "tenant_id", "TEXT"},
		{"memory_embeddings", "tenant_id", "TEXT"},
		{"memory_recalls", "tenant_id", "TEXT"},
		{"durable_streams", "tenant_id", "TEXT"},
		{"stream_messages", "tenant_id", "TEXT"},
	}
	var stmts []string
	for _, item := range adds {
		has, err := s.hasColumn(item.table, item.column)
		if err != nil {
			return err
		}
		if !has {
			stmts = append(stmts, `ALTER TABLE `+item.table+` ADD COLUMN `+item.column+` `+item.decl)
		}
	}
	if err := s.execAll(stmts); err != nil {
		return err
	}
	if s.dialect == Postgres {
		if err := s.ensureJSONBBody(); err != nil {
			return err
		}
	}
	if backfill {
		if err := s.backfillRecordHotColumns(); err != nil {
			return err
		}
	}
	indexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_records_hot_domain ON records (kind, domain_id)`,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_state ON records (kind, state)`,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_case ON records (kind, case_id)`,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_created ON records (kind, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_records_tenant ON records (tenant_id, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_events_tenant ON events (tenant_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_work_queue_tenant ON work_queue (tenant_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_idempotency_created ON idempotency (created_at)`,
	}
	return s.execAll(indexes)
}

func (s *Store) addColumn(table, column, decl string) error {
	has, err := s.hasColumn(table, column)
	if err != nil {
		return err
	}
	if has {
		return nil
	}
	stmt := `ALTER TABLE ` + table + ` ADD COLUMN ` + column + ` ` + decl
	return s.retryBusy(func() error {
		_, err := s.db.Exec(stmt)
		return err
	})
}

func (s *Store) tableExists(table string) (bool, error) {
	if s.dialect == Postgres {
		var n int
		err := s.db.QueryRow(`SELECT COUNT(*) FROM information_schema.tables WHERE table_schema = current_schema() AND table_name = $1`, table).Scan(&n)
		return n > 0, err
	}
	var name string
	err := s.db.QueryRow(`SELECT name FROM sqlite_master WHERE type = 'table' AND name = ?`, table).Scan(&name)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) hasColumn(table, column string) (bool, error) {
	if s.dialect == Postgres {
		var n int
		err := s.db.QueryRow(`SELECT COUNT(*) FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2`, table, column).Scan(&n)
		return n > 0, err
	}
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	for rows.Next() {
		var cid int
		var name, ctype string
		var notnull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return false, err
		}
		if strings.EqualFold(name, column) {
			return true, nil
		}
	}
	return false, rows.Err()
}

func (s *Store) ensureJSONBBody() error {
	var dataType string
	err := s.db.QueryRow(`SELECT data_type FROM information_schema.columns WHERE table_schema = current_schema() AND table_name = 'records' AND column_name = 'body'`).Scan(&dataType)
	if err != nil {
		return err
	}
	if strings.EqualFold(dataType, "jsonb") {
		return nil
	}
	_, err = s.db.Exec(`ALTER TABLE records ALTER COLUMN body TYPE JSONB USING body::jsonb`)
	if err != nil {
		return err
	}
	s.resetSQLCache()
	return nil
}

func (s *Store) resetSQLCache() {
	s.db.SetMaxIdleConns(0)
	s.db.SetMaxIdleConns(16)
	if s.rdb != nil {
		s.rdb.SetMaxIdleConns(0)
		s.rdb.SetMaxIdleConns(8)
	}
}

func (s *Store) backfillRecordHotColumns() error {
	rows, err := s.db.Query(`SELECT kind, id, body FROM records WHERE created_at IS NULL`)
	if err != nil {
		return err
	}
	defer rows.Close()
	type row struct {
		kind, id, body string
	}
	var items []row
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.kind, &item.id, &item.body); err != nil {
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, item := range items {
		hot := extractLegacyHotColumns(item.kind, item.id, []byte(item.body), s.currentTenantID())
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(s.q(`UPDATE records SET domain_id = ?, state = ?, case_id = ?, created_at = ?, tenant_id = COALESCE(NULLIF(tenant_id, ''), ?) WHERE kind = ? AND id = ?`),
				emptyToNil(hot.DomainID), emptyToNil(hot.State), emptyToNil(hot.CaseID), emptyToNil(hot.CreatedAt), hot.TenantID, item.kind, item.id)
			return err
		}); err != nil {
			return err
		}
	}
	return nil
}

type hotColumns struct {
	DomainID  string
	State     string
	CaseID    string
	CreatedAt string
	TenantID  string
}

func extractHotColumns(kind, id string, raw []byte, tenant string) hotColumns {
	hot := hotColumns{TenantID: tenant}
	decoded := map[string]any{}
	_ = json.Unmarshal(raw, &decoded)
	hot.DomainID = stringField(decoded, "domain_id")
	hot.State = firstNonEmpty(stringField(decoded, "state"), stringField(decoded, "status"), stringField(decoded, "condition"))
	hot.CaseID = stringField(decoded, "case_id")
	if hot.CaseID == "" && kind == "case" {
		hot.CaseID = id
	}
	hot.CreatedAt = stringField(decoded, "created_at")
	if hot.CreatedAt != "" {
		if parsed, err := clock.Parse(hot.CreatedAt); err == nil {
			hot.CreatedAt = clock.Format(parsed)
		}
	}
	return hot
}

// extractLegacyHotColumns is only for schema backfill of rows written before
// tenant_id was a column. Live writes must not call it.
func extractLegacyHotColumns(kind, id string, raw []byte, tenant string) hotColumns {
	hot := extractHotColumns(kind, id, raw, tenant)
	decoded := map[string]any{}
	_ = json.Unmarshal(raw, &decoded)
	if bodyTenant := stringField(decoded, "tenant_id"); bodyTenant != "" {
		hot.TenantID = bodyTenant
	}
	return hot
}

func (s *Store) liveHotColumns(kind, id string, raw []byte) (hotColumns, error) {
	tenant := s.currentTenantID()
	hot := extractHotColumns(kind, id, raw, tenant)
	if err := refuseDisagreeingBodyTenant(raw, tenant); err != nil {
		return hotColumns{}, err
	}
	hot.TenantID = tenant
	return hot, nil
}

func refuseDisagreeingBodyTenant(raw []byte, tenant string) error {
	decoded := map[string]any{}
	_ = json.Unmarshal(raw, &decoded)
	bodyTenant := stringField(decoded, "tenant_id")
	if bodyTenant != "" && bodyTenant != tenant {
		return fmt.Errorf("tenant_id %q does not match store tenant %q", bodyTenant, tenant)
	}
	return nil
}

func stringField(body map[string]any, key string) string {
	if body == nil {
		return ""
	}
	switch v := body[key].(type) {
	case string:
		return strings.TrimSpace(v)
	default:
		return ""
	}
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func hotColumnFilter(field string) bool {
	switch field {
	case "domain_id", "state", "case_id", "created_at", "tenant_id", "status", "condition":
		return true
	default:
		return false
	}
}

func hotColumnName(field string) string {
	switch field {
	case "status", "condition":
		return "state"
	default:
		return field
	}
}

func (s *Store) tenantClause(alias string) (string, []any) {
	pred, args := s.tenantPredicate(alias)
	return ` AND ` + pred, args
}
