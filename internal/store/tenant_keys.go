package store

import (
	"database/sql"
	"fmt"
	"strings"
)

// globalTables stay non-tenant: process metadata, migrations, leases, and encryption keys.
func globalTables() map[string]bool {
	return map[string]bool{
		"meta": true, "schema_migrations": true, "scheduler_leases": true, "encryption_keys": true,
	}
}

type tablePK struct {
	table string
	cols  []string
}

func compositePKTables() []tablePK {
	return []tablePK{
		{"records", []string{"kind", "id"}},
		{"events", []string{"seq"}},
		{"open_members", []string{"domain_id", "case_kind", "member_id"}},
		{"decisions_by_proposal", []string{"proposal_id"}},
		{"budget", []string{"domain_id"}},
		{"reservations", []string{"id"}},
		{"idempotency", []string{"key"}},
		{"personal", []string{"id"}},
		{"work_queue", []string{"id"}},
		{"credentials", []string{"actor_id"}},
		{"sessions", []string{"id"}},
		{"model_usage", []string{"id"}},
		{"decision_pins", []string{"id"}},
		{"proposal_sets", []string{"id"}},
		{"proposal_set_members", []string{"set_id", "proposal_id"}},
		{"bulk_previews", []string{"id"}},
		{"eval_runs", []string{"id"}},
		{"inbound_triggers", []string{"id"}},
		{"trigger_runs", []string{"id"}},
		{"case_images", []string{"id"}},
		{"lineage_edges", []string{"id"}},
		{"addons", []string{"id"}},
		{"addon_pins", []string{"id"}},
		{"governance_state", []string{"key"}},
		{"case_board_messages", []string{"id"}},
		{"memories", []string{"id"}},
		{"anti_precedents", []string{"id"}},
		{"memory_embeddings", []string{"id"}},
		{"memory_recalls", []string{"id"}},
		{"api_tokens", []string{"id"}},
		{"review_claims", []string{"case_id"}},
		{"oidc_states", []string{"id"}},
		{"force_overrides", []string{"id"}},
		{"durable_streams", []string{"id"}},
		{"stream_messages", []string{"stream_id", "seq"}},
		{"stream_producers", []string{"stream_id", "producer_id"}},
		{"deferred_tool_requests", []string{"id"}},
		{"step_checkpoints", []string{"id"}},
		{"archive_runs", []string{"id"}},
		{"hypothesis_ledger", []string{"id"}},
		{"investigation_findings", []string{"id"}},
		{"investigation_rounds", []string{"id"}},
		{"investigation_partitions", []string{"id"}},
		{"proveit_runs", []string{"id"}},
		{"sealed_holdout_access", []string{"id"}},
		{"release_freezes", []string{"id"}},
		{"business_value_runs", []string{"id"}},
		{"public_submissions", []string{"id"}},
		{"challenge_packs", []string{"id"}},
		{"done_evaluations", []string{"id"}},
		{"replication_gates", []string{"id"}},
		{"evaluator_locks", []string{"id"}},
		{"triage_runs", []string{"id"}},
		{"intake_records", []string{"id"}},
		{"tool_trust_records", []string{"id"}},
		{"tool_tier_changes", []string{"id"}},
		{"critic_reviews", []string{"id"}},
		{"wiki_sources", []string{"id"}},
		{"wiki_pages", []string{"id"}},
		{"wiki_lint_results", []string{"id"}},
		{"observation_archive", []string{"case_id", "content_hash"}},
		{"model_facts", []string{"provider", "model", "capability"}},
		{"connector_secrets", []string{"kind", "name", "field"}},
		{"lesson_usage", []string{"lesson_id", "subject_kind", "subject_id"}},
		{"outcome_audit", []string{"seq"}},
		{"discovery_memory", []string{"id"}},
		{"discovery_traces", []string{"id"}},
	}
}

type uniqueIndex struct {
	name    string
	table   string
	cols    []string
	where   string
	oldCols []string
}

func tenantUniqueIndexes() []uniqueIndex {
	return []uniqueIndex{
		{"idx_decision_pins_active", "decision_pins", []string{"tenant_id", "domain_id", "subject_id", "field"}, "active = 1", []string{"domain_id", "subject_id", "field"}},
		{"idx_proposal_set_member_proposal", "proposal_set_members", []string{"tenant_id", "proposal_id"}, "", []string{"proposal_id"}},
		{"idx_trigger_runs_idem", "trigger_runs", []string{"tenant_id", "trigger_id", "idempotency_key"}, "", []string{"trigger_id", "idempotency_key"}},
		{"idx_lineage_parent_link", "lineage_edges", []string{"tenant_id", "parent_case_id", "link_id"}, "", []string{"parent_case_id", "link_id"}},
		{"idx_addons_name_version", "addons", []string{"tenant_id", "name", "version"}, "", []string{"name", "version"}},
		{"idx_addon_pins_domain_name", "addon_pins", []string{"tenant_id", "domain_id", "addon_name"}, "", []string{"domain_id", "addon_name"}},
		{"idx_case_board_case_seq", "case_board_messages", []string{"tenant_id", "case_id", "seq"}, "", []string{"case_id", "seq"}},
		{"idx_memories_domain_path", "memories", []string{"tenant_id", "domain_id", "path"}, "", []string{"domain_id", "path"}},
		{"idx_stream_messages_offset", "stream_messages", []string{"tenant_id", "stream_id", "offset_token"}, "", []string{"stream_id", "offset_token"}},
		{"idx_step_checkpoints_unique", "step_checkpoints", []string{"tenant_id", "case_id", "run_id", "turn_index", "step", "kind"}, "", []string{"case_id", "run_id", "turn_index", "step", "kind"}},
		{"idx_hypothesis_ledger_fp", "hypothesis_ledger", []string{"tenant_id", "domain_id", "snapshot_hash", "fingerprint"}, "", []string{"tenant_id", "domain_id", "snapshot_hash", "fingerprint"}},
		{"idx_investigation_rounds_inv", "investigation_rounds", []string{"tenant_id", "investigation_id", "round"}, "", []string{"investigation_id", "round", "tenant_id"}},
		{"idx_investigation_partitions_key", "investigation_partitions", []string{"tenant_id", "investigation_id", "partition_key"}, "", []string{"investigation_id", "partition_key", "tenant_id"}},
		{"idx_release_freezes_release", "release_freezes", []string{"tenant_id", "release_id"}, "", []string{"tenant_id", "release_id"}},
		{"idx_wiki_sources_hash", "wiki_sources", []string{"tenant_id", "domain_id", "content_hash"}, "", []string{"tenant_id", "domain_id", "content_hash"}},
		{"idx_wiki_pages_path", "wiki_pages", []string{"tenant_id", "domain_id", "path"}, "", []string{"tenant_id", "domain_id", "path"}},
		{"idx_discovery_memory_fp", "discovery_memory", []string{"tenant_id", "domain_id", "scope", "kind", "fingerprint"}, "", []string{"domain_id", "scope", "kind", "fingerprint"}},
		{"idx_credentials_token_hash", "credentials", []string{"tenant_id", "token_hash"}, "", nil},
		{"idx_api_tokens_token_hash", "api_tokens", []string{"tenant_id", "token_hash"}, "", nil},
	}
}

func (s *Store) applySchemaV24() error {
	// v23 on main created observation tables. Recreate them if an earlier
	// unreleased v23 stamp skipped that migration.
	if err := s.execAll(schemaV23SQL()); err != nil {
		return err
	}
	if err := s.execAll([]string{
		`CREATE TABLE IF NOT EXISTS connector_secrets (
			tenant_id TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL,
			name TEXT NOT NULL,
			field TEXT NOT NULL,
			ciphertext TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			PRIMARY KEY (tenant_id, kind, name, field)
		)`,
	}); err != nil {
		return err
	}
	for _, item := range compositePKTables() {
		exists, err := s.tableExists(item.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := s.normalizeTenantColumn(item.table); err != nil {
			return fmt.Errorf("%s tenant_id: %w", item.table, err)
		}
		if err := s.enforceCompositePK(item.table, item.cols); err != nil {
			return fmt.Errorf("%s composite pk: %w", item.table, err)
		}
	}
	if err := s.unprefixScopedIDs(); err != nil {
		return err
	}
	if err := s.rewriteTenantUniqueIndexes(true); err != nil {
		return err
	}
	return s.recreateSecondaryIndexes()
}

func (s *Store) recreateSecondaryIndexes() error {
	var stmts []string
	for _, stmt := range append(append(indexSQL(s.dialect), schemaV5SQL()...), schemaV6SQL()...) {
		if strings.Contains(strings.ToUpper(stmt), "CREATE INDEX") || strings.Contains(strings.ToUpper(stmt), "CREATE UNIQUE INDEX") {
			stmts = append(stmts, stmt)
		}
	}
	for _, group := range [][]string{schemaV7SQL(), schemaV9SQL(), schemaV10SQL(), schemaV11SQL(), schemaV12SQL(), schemaV13SQL(), schemaV15SQL(), schemaV16SQL(), schemaV17SQL(), schemaV18SQL(), schemaV19SQL(), schemaV20SQL(), schemaV21SQL(), schemaV22SQL(), schemaV23SQL()} {
		for _, stmt := range group {
			upper := strings.ToUpper(stmt)
			if strings.Contains(upper, "CREATE INDEX") || strings.Contains(upper, "CREATE UNIQUE INDEX") {
				stmts = append(stmts, stmt)
			}
		}
	}
	stmts = append(stmts,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_domain ON records (kind, domain_id)`,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_state ON records (kind, state)`,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_case ON records (kind, case_id)`,
		`CREATE INDEX IF NOT EXISTS idx_records_hot_created ON records (kind, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_records_tenant ON records (tenant_id, kind)`,
		`CREATE INDEX IF NOT EXISTS idx_events_tenant ON events (tenant_id, seq)`,
		`CREATE INDEX IF NOT EXISTS idx_work_queue_tenant ON work_queue (tenant_id, status)`,
		`CREATE INDEX IF NOT EXISTS idx_idempotency_created ON idempotency (created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_scheduler_leases_expires ON scheduler_leases (expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_open_members_tenant ON open_members (tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_case_board_tenant ON case_board_messages (tenant_id, case_id)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_tenant ON api_tokens (tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credentials_tenant ON credentials (tenant_id)`,
	)
	return s.execAll(stmts)
}

func (s *Store) MigrateDownV24() error {
	if err := s.rescopeLegacyKeys(); err != nil {
		return err
	}
	if err := s.rewriteTenantUniqueIndexes(false); err != nil {
		return err
	}
	for i := len(compositePKTables()) - 1; i >= 0; i-- {
		item := compositePKTables()[i]
		if item.table == "connector_secrets" || item.table == "observation_archive" || item.table == "model_facts" || item.table == "lesson_usage" || item.table == "outcome_audit" || item.table == "discovery_memory" || item.table == "discovery_traces" {
			continue
		}
		exists, err := s.tableExists(item.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := s.restoreLegacyPK(item.table, item.cols); err != nil {
			return fmt.Errorf("rollback %s: %w", item.table, err)
		}
	}
	return s.execAll([]string{`DROP TABLE IF EXISTS connector_secrets`})
}

func (s *Store) normalizeTenantColumn(table string) error {
	has, err := s.hasColumn(table, "tenant_id")
	if err != nil {
		return err
	}
	if !has {
		if err := s.execAll([]string{`ALTER TABLE ` + table + ` ADD COLUMN tenant_id TEXT NOT NULL DEFAULT ''`}); err != nil {
			return err
		}
	}
	if _, err := s.db.Exec(`UPDATE ` + table + ` SET tenant_id = '' WHERE tenant_id IS NULL`); err != nil {
		return err
	}
	if s.dialect == Postgres {
		if _, err := s.db.Exec(`ALTER TABLE ` + table + ` ALTER COLUMN tenant_id SET DEFAULT ''`); err != nil {
			return err
		}
		if _, err := s.db.Exec(`ALTER TABLE ` + table + ` ALTER COLUMN tenant_id SET NOT NULL`); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) enforceCompositePK(table string, oldCols []string) error {
	want := append([]string{"tenant_id"}, oldCols...)
	have, err := s.primaryKeyColumns(table)
	if err != nil {
		return err
	}
	if sameCols(have, want) {
		return nil
	}
	if s.dialect == Postgres {
		return s.postgresReplacePK(table, want)
	}
	return s.sqliteRebuildPK(table, want)
}

func (s *Store) restoreLegacyPK(table string, oldCols []string) error {
	have, err := s.primaryKeyColumns(table)
	if err != nil {
		return err
	}
	if sameCols(have, oldCols) {
		return nil
	}
	if s.dialect == Postgres {
		return s.postgresReplacePK(table, oldCols)
	}
	return s.sqliteRebuildPK(table, oldCols)
}

func (s *Store) postgresReplacePK(table string, cols []string) error {
	name, err := s.postgresPKName(table)
	if err != nil {
		return err
	}
	if name != "" {
		if _, err := s.db.Exec(`ALTER TABLE ` + table + ` DROP CONSTRAINT ` + quoteIdent(name)); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`ALTER TABLE ` + table + ` ADD PRIMARY KEY (` + joinIdents(cols) + `)`)
	return err
}

func (s *Store) sqliteRebuildPK(table string, pk []string) error {
	cols, err := s.sqliteTableColumns(table)
	if err != nil {
		return err
	}
	if len(cols) == 0 {
		return fmt.Errorf("table %s has no columns", table)
	}
	tmp := table + "__v24"
	var defs []string
	var names []string
	pkSet := map[string]bool{}
	for _, col := range pk {
		pkSet[col] = true
	}
	for _, col := range cols {
		decl := quoteIdent(col.name) + " " + col.decl
		if col.name == "tenant_id" {
			decl = `tenant_id TEXT NOT NULL DEFAULT ''`
		} else if col.notnull && !pkSet[col.name] {
			decl += " NOT NULL"
		}
		if col.dflt.Valid && col.name != "tenant_id" {
			decl += " DEFAULT " + col.dflt.String
		}
		defs = append(defs, decl)
		names = append(names, quoteIdent(col.name))
	}
	defs = append(defs, "PRIMARY KEY ("+joinIdents(pk)+")")
	stmts := []string{
		`DROP TABLE IF EXISTS ` + tmp,
		`CREATE TABLE ` + tmp + ` (` + strings.Join(defs, ", ") + `)`,
		`INSERT INTO ` + tmp + ` (` + strings.Join(names, ", ") + `) SELECT ` + strings.Join(names, ", ") + ` FROM ` + table,
		`DROP TABLE ` + table,
		`ALTER TABLE ` + tmp + ` RENAME TO ` + table,
	}
	return s.execAll(stmts)
}

type sqliteCol struct {
	name    string
	decl    string
	notnull bool
	dflt    sql.NullString
	pk      int
}

func (s *Store) sqliteTableColumns(table string) ([]sqliteCol, error) {
	rows, err := s.db.Query(`PRAGMA table_info(` + table + `)`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sqliteCol
	for rows.Next() {
		var cid, notnull, pk int
		var name, ctype string
		var dflt sql.NullString
		if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
			return nil, err
		}
		if ctype == "" {
			ctype = "TEXT"
		}
		out = append(out, sqliteCol{name: name, decl: ctype, notnull: notnull != 0, dflt: dflt, pk: pk})
	}
	return out, rows.Err()
}

func (s *Store) primaryKeyColumns(table string) ([]string, error) {
	if s.dialect == Postgres {
		rows, err := s.db.Query(`
			SELECT a.attname
			FROM pg_index i
			JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY(i.indkey)
			WHERE i.indrelid = $1::regclass AND i.indisprimary
			ORDER BY array_position(i.indkey, a.attnum)`, table)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var cols []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return nil, err
			}
			cols = append(cols, name)
		}
		return cols, rows.Err()
	}
	cols, err := s.sqliteTableColumns(table)
	if err != nil {
		return nil, err
	}
	type pkcol struct {
		name string
		pk   int
	}
	var keyed []pkcol
	for _, col := range cols {
		if col.pk > 0 {
			keyed = append(keyed, pkcol{col.name, col.pk})
		}
	}
	for i := 0; i < len(keyed); i++ {
		for j := i + 1; j < len(keyed); j++ {
			if keyed[j].pk < keyed[i].pk {
				keyed[i], keyed[j] = keyed[j], keyed[i]
			}
		}
	}
	var names []string
	for _, item := range keyed {
		names = append(names, item.name)
	}
	return names, nil
}

func (s *Store) postgresPKName(table string) (string, error) {
	var name string
	err := s.db.QueryRow(`
		SELECT tc.constraint_name
		FROM information_schema.table_constraints tc
		WHERE tc.table_schema = current_schema() AND tc.table_name = $1 AND tc.constraint_type = 'PRIMARY KEY'`, table).Scan(&name)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return name, err
}

func (s *Store) rewriteTenantUniqueIndexes(up bool) error {
	for _, idx := range tenantUniqueIndexes() {
		exists, err := s.tableExists(idx.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := s.execAll([]string{`DROP INDEX IF EXISTS ` + idx.name}); err != nil {
			return err
		}
		cols := idx.cols
		if !up {
			if len(idx.oldCols) == 0 {
				continue
			}
			cols = idx.oldCols
		}
		stmt := `CREATE UNIQUE INDEX IF NOT EXISTS ` + idx.name + ` ON ` + idx.table + ` (` + strings.Join(cols, ", ") + `)`
		if idx.where != "" {
			stmt += ` WHERE ` + idx.where
		}
		if err := s.execAll([]string{stmt}); err != nil {
			return err
		}
	}
	if up {
		// Column-level UNIQUE on token_hash blocks identical hashes across tenants.
		if s.dialect == Postgres {
			_ = s.dropPostgresUniqueOnColumn("credentials", "token_hash")
			_ = s.dropPostgresUniqueOnColumn("api_tokens", "token_hash")
		}
	}
	return nil
}

func (s *Store) dropPostgresUniqueOnColumn(table, column string) error {
	rows, err := s.db.Query(`
		SELECT tc.constraint_name
		FROM information_schema.table_constraints tc
		JOIN information_schema.constraint_column_usage ccu ON ccu.constraint_name = tc.constraint_name
		WHERE tc.table_schema = current_schema() AND tc.table_name = $1 AND tc.constraint_type = 'UNIQUE' AND ccu.column_name = $2`, table, column)
	if err != nil {
		return err
	}
	defer rows.Close()
	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return err
		}
		names = append(names, name)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, name := range names {
		if _, err := s.db.Exec(`ALTER TABLE ` + table + ` DROP CONSTRAINT ` + quoteIdent(name)); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) unprefixScopedIDs() error {
	seen := map[string]bool{}
	for _, item := range compositePKTables() {
		exists, err := s.tableExists(item.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := s.normalizeTenantColumn(item.table); err != nil {
			return err
		}
		for _, col := range item.cols {
			if integerKeyColumn(col) {
				continue
			}
			key := item.table + "." + col
			if seen[key] {
				continue
			}
			seen[key] = true
			if err := s.unprefixColumn(item.table, col); err != nil {
				return err
			}
		}
	}
	return nil
}

func integerKeyColumn(col string) bool {
	switch col {
	case "seq", "turn_index", "step", "round", "position":
		return true
	default:
		return false
	}
}

func (s *Store) rescopeLegacyKeys() error {
	for _, item := range compositePKTables() {
		if item.table == "connector_secrets" || item.table == "observation_archive" || item.table == "model_facts" || item.table == "lesson_usage" || item.table == "outcome_audit" || item.table == "discovery_memory" || item.table == "discovery_traces" {
			continue
		}
		exists, err := s.tableExists(item.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := s.rescopeTableKeys(item.table, item.cols); err != nil {
			return fmt.Errorf("rescope %s: %w", item.table, err)
		}
	}
	for _, idx := range tenantUniqueIndexes() {
		if len(idx.oldCols) == 0 {
			continue
		}
		exists, err := s.tableExists(idx.table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		if err := s.rescopeTableKeys(idx.table, idx.oldCols); err != nil {
			return fmt.Errorf("rescope %s: %w", idx.name, err)
		}
	}
	return nil
}

func (s *Store) rescopeTableKeys(table string, cols []string) error {
	filtered := make([]string, 0, len(cols))
	for _, col := range cols {
		if col == "tenant_id" {
			continue
		}
		filtered = append(filtered, col)
	}
	if len(filtered) == 0 {
		return nil
	}
	dup, err := s.hasDuplicateKeys(table, filtered)
	if err != nil || !dup {
		return err
	}
	prefixed := false
	for i := len(filtered) - 1; i >= 0; i-- {
		if integerKeyColumn(filtered[i]) {
			continue
		}
		if err := s.prefixTenantColumn(table, filtered[i]); err != nil {
			return err
		}
		prefixed = true
		break
	}
	dup, err = s.hasDuplicateKeys(table, filtered)
	if err != nil || !dup {
		return err
	}
	if !prefixed {
		for _, col := range filtered {
			if integerKeyColumn(col) {
				return s.renumberIntegerColumn(table, col)
			}
		}
	}
	return fmt.Errorf("%s still has duplicate keys %v after tenant rescope", table, filtered)
}

func (s *Store) hasDuplicateKeys(table string, cols []string) (bool, error) {
	query := `SELECT 1 FROM ` + table + ` GROUP BY ` + strings.Join(cols, ", ") + ` HAVING COUNT(*) > 1 LIMIT 1`
	var n int
	err := s.db.QueryRow(query).Scan(&n)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

func (s *Store) prefixTenantColumn(table, col string) error {
	if s.dialect == Postgres {
		_, err := s.db.Exec(`UPDATE `+table+` SET `+col+` = tenant_id || $1 || `+col+` WHERE COALESCE(tenant_id, '') != '' AND POSITION($2 IN `+col+`) = 0`, "\x1f", "\x1f")
		return err
	}
	_, err := s.db.Exec(`UPDATE `+table+` SET `+col+` = tenant_id || ? || `+col+` WHERE COALESCE(tenant_id, '') != '' AND INSTR(`+col+`, ?) = 0`, "\x1f", "\x1f")
	return err
}

func (s *Store) renumberIntegerColumn(table, col string) error {
	rows, err := s.db.Query(`SELECT COALESCE(tenant_id, ''), ` + col + ` FROM ` + table + ` ORDER BY tenant_id, ` + col)
	if err != nil {
		return err
	}
	type pair struct {
		tenant string
		seq    int64
	}
	var items []pair
	for rows.Next() {
		var item pair
		if err := rows.Scan(&item.tenant, &item.seq); err != nil {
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
	for i, item := range items {
		if _, err := s.db.Exec(s.q(`UPDATE `+table+` SET `+col+` = ? WHERE COALESCE(tenant_id, '') = ? AND `+col+` = ?`), -(i + 1), item.tenant, item.seq); err != nil {
			return err
		}
	}
	_, err = s.db.Exec(`UPDATE ` + table + ` SET ` + col + ` = -` + col + ` WHERE ` + col + ` < 0`)
	return err
}

func (s *Store) unprefixColumn(table, col string) error {
	query := `SELECT ` + col + `, COALESCE(tenant_id, '') FROM ` + table
	rows, err := s.db.Query(query)
	if err != nil {
		return err
	}
	type pair struct{ id, tenant string }
	var items []pair
	for rows.Next() {
		var item pair
		if err := rows.Scan(&item.id, &item.tenant); err != nil {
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
	for _, item := range items {
		tenant, raw, ok := splitScopedID(item.id)
		if !ok {
			continue
		}
		storedTenant := item.tenant
		if item.tenant == "" {
			item.tenant = tenant
		}
		if _, err := s.db.Exec(s.q(`UPDATE `+table+` SET `+col+` = ?, tenant_id = ? WHERE `+col+` = ? AND COALESCE(tenant_id, '') = ?`), raw, item.tenant, item.id, storedTenant); err != nil {
			return err
		}
	}
	return nil
}

func splitScopedID(id string) (tenant, raw string, ok bool) {
	tenant, raw, ok = strings.Cut(id, "\x1f")
	if !ok || tenant == "" || raw == "" {
		return "", id, false
	}
	return tenant, raw, true
}

func sameCols(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !strings.EqualFold(a[i], b[i]) {
			return false
		}
	}
	return true
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func joinIdents(cols []string) string {
	out := make([]string, len(cols))
	for i, col := range cols {
		out[i] = quoteIdent(col)
	}
	return strings.Join(out, ", ")
}
