package store

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
)

const migrationLockKey = 84722114

// MigrationStatus is the applied and pending schema state.
type MigrationStatus struct {
	Dialect        string `json:"dialect"`
	CurrentVersion string `json:"current_version"`
	TargetVersion  string `json:"target_version"`
	Applied        []int  `json:"applied"`
	Pending        []int  `json:"pending"`
}

type migration struct {
	version int
	up      func(*Store) error
	down    func(*Store) error
}

func allMigrations() []migration {
	return []migration{
		{version: 4, up: (*Store).applySchemaV4, down: nil},
		{version: 5, up: func(s *Store) error { return s.execAll(schemaV5SQL()) }, down: (*Store).MigrateDownV5},
		{version: 6, up: func(s *Store) error { return s.execAll(schemaV6SQL()) }, down: (*Store).MigrateDownV6},
		{version: 7, up: func(s *Store) error { return s.execAll(schemaV7SQL()) }, down: (*Store).MigrateDownV7},
		{version: 8, up: func(s *Store) error { return s.execAll(schemaV8SQL()) }, down: (*Store).MigrateDownV8},
		{version: 9, up: func(s *Store) error { return s.execAll(schemaV9SQL()) }, down: (*Store).MigrateDownV9},
		{version: 10, up: func(s *Store) error { return s.execAll(schemaV10SQL()) }, down: (*Store).MigrateDownV10},
		{version: 11, up: func(s *Store) error { return s.execAll(schemaV11SQL()) }, down: (*Store).MigrateDownV11},
		{version: 12, up: func(s *Store) error { return s.execAll(schemaV12SQL()) }, down: (*Store).MigrateDownV12},
		{version: 13, up: (*Store).applySchemaV13, down: (*Store).MigrateDownV13},
		{version: 14, up: (*Store).applySchemaV14, down: (*Store).MigrateDownV14},
		{version: 15, up: (*Store).applySchemaV15, down: (*Store).MigrateDownV15},
		{version: 16, up: (*Store).applySchemaV16, down: (*Store).MigrateDownV16},
		{version: 17, up: (*Store).applySchemaV17, down: (*Store).MigrateDownV17},
		{version: 18, up: (*Store).applySchemaV18, down: (*Store).MigrateDownV18},
		{version: 19, up: (*Store).applySchemaV19, down: (*Store).MigrateDownV19},
		{version: 20, up: (*Store).applySchemaV20, down: (*Store).MigrateDownV20},
		{version: 21, up: (*Store).applySchemaV21, down: (*Store).MigrateDownV21},
		{version: 22, up: (*Store).applySchemaV22, down: (*Store).MigrateDownV22},
		{version: 23, up: (*Store).applySchemaV23, down: (*Store).MigrateDownV23},
		{version: 24, up: (*Store).applySchemaV24, down: (*Store).MigrateDownV24},
		{version: 25, up: (*Store).applySchemaV25, down: (*Store).MigrateDownV25},
		{version: 26, up: (*Store).applySchemaV26, down: (*Store).MigrateDownV26},
		{version: 27, up: (*Store).applySchemaV27, down: (*Store).MigrateDownV27},
		{version: 28, up: (*Store).applySchemaV28, down: (*Store).MigrateDownV28},
		{version: 29, up: (*Store).applySchemaV29, down: nil},
		{version: 30, up: (*Store).applySchemaV30, down: (*Store).MigrateDownV30},
	}
}

func (s *Store) execAll(stmts []string) error {
	if len(stmts) == 0 {
		return nil
	}
	if s.dialect == SQLite {
		return s.retryBusy(func() error {
			tx, err := s.db.Begin()
			if err != nil {
				return err
			}
			for _, stmt := range stmts {
				if _, err := tx.Exec(stmt); err != nil {
					_ = tx.Rollback()
					return fmt.Errorf("migrate: %w\n%s", err, stmt)
				}
			}
			if err := tx.Commit(); err != nil {
				return err
			}
			return nil
		})
	}
	for _, stmt := range stmts {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate: %w\n%s", err, stmt)
		}
	}
	return nil
}

func (s *Store) applySchemaV4() error {
	stmts := append(schemaSQL(s.dialect), indexSQL(s.dialect)...)
	return s.execAll(stmts)
}

func (s *Store) applySchemaV13() error {
	if err := s.execAll(schemaV13SQL()); err != nil {
		return err
	}
	already, err := s.migrationApplied(13)
	if err != nil {
		return err
	}
	if !already {
		if err := s.normalizeStoredTimestamps(); err != nil {
			return fmt.Errorf("migrate timestamps: %w", err)
		}
	}
	return s.migrateV13(!already)
}

func (s *Store) applySchemaV14() error {
	stmts := append([]string{}, schemaV14SQL()...)
	for _, table := range tenantTables() {
		exists, err := s.tableExists(table)
		if err != nil {
			return err
		}
		if !exists {
			continue
		}
		has, err := s.hasColumn(table, "tenant_id")
		if err != nil {
			return err
		}
		if !has {
			stmts = append(stmts, `ALTER TABLE `+table+` ADD COLUMN tenant_id TEXT`)
		}
	}
	stmts = append(stmts,
		`CREATE INDEX IF NOT EXISTS idx_scheduler_leases_expires ON scheduler_leases (expires_at)`,
		`CREATE INDEX IF NOT EXISTS idx_open_members_tenant ON open_members (tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_case_board_tenant ON case_board_messages (tenant_id, case_id)`,
		`CREATE INDEX IF NOT EXISTS idx_api_tokens_tenant ON api_tokens (tenant_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credentials_tenant ON credentials (tenant_id)`,
	)
	return s.execAll(stmts)
}

// Migrate applies every pending version under an advisory lock.
func (s *Store) Migrate() error {
	return s.withMigrationLock(func() error {
		if err := s.ensureMigrationCatalog(); err != nil {
			return err
		}
		for _, item := range allMigrations() {
			applied, err := s.migrationApplied(item.version)
			if err != nil {
				return err
			}
			if applied {
				continue
			}
			if err := item.up(s); err != nil {
				return fmt.Errorf("migrate v%d: %w", item.version, err)
			}
			if err := s.recordMigration(item.version); err != nil {
				return err
			}
		}
		if s.dialect == Postgres {
			if err := s.ensureJSONBBody(); err != nil {
				return err
			}
		}
		return s.stampSchemaVersion(CurrentSchemaVersion)
	})
}

// MigrationStatus reports applied and pending versions without applying them.
func (s *Store) MigrationStatus() (MigrationStatus, error) {
	status := MigrationStatus{Dialect: string(s.dialect), TargetVersion: CurrentSchemaVersion, Applied: []int{}, Pending: []int{}}
	if err := s.ensureMigrationCatalog(); err != nil {
		if !isMissingTable(err) {
			return status, err
		}
	}
	version, err := s.SchemaVersion()
	if err != nil {
		version = ""
	}
	status.CurrentVersion = version
	for _, item := range allMigrations() {
		applied, applyErr := s.migrationApplied(item.version)
		if applyErr != nil {
			return status, applyErr
		}
		if applied {
			status.Applied = append(status.Applied, item.version)
		} else {
			status.Pending = append(status.Pending, item.version)
		}
	}
	return status, nil
}

// Rollback migrates down by one version, or to the requested version.
func (s *Store) Rollback(toVersion int) error {
	return s.withMigrationLock(func() error {
		if err := s.ensureMigrationCatalog(); err != nil {
			return err
		}
		current := 0
		if raw, err := s.SchemaVersion(); err == nil {
			current, _ = strconv.Atoi(strings.TrimSpace(raw))
		}
		if toVersion < 0 {
			toVersion = current - 1
		}
		if toVersion < 3 {
			toVersion = 3
		}
		if current <= toVersion {
			return nil
		}
		items := allMigrations()
		for i := len(items) - 1; i >= 0; i-- {
			item := items[i]
			if item.version <= toVersion {
				break
			}
			applied, err := s.migrationApplied(item.version)
			if err != nil {
				return err
			}
			if !applied {
				continue
			}
			if item.down != nil {
				if err := item.down(s); err != nil {
					return fmt.Errorf("rollback v%d: %w", item.version, err)
				}
			}
			if err := s.retryBusy(func() error {
				_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), item.version)
				return err
			}); err != nil {
				return err
			}
		}
		stamp := strconv.Itoa(toVersion)
		if toVersion < 4 {
			stamp = "3"
		}
		return s.stampSchemaVersion(stamp)
	})
}

func (s *Store) MigrateDownV14() error {
	return s.execAll(schemaV14DownSQL())
}

func (s *Store) applySchemaV15() error {
	if err := s.execAll(schemaV15SQL()); err != nil {
		return err
	}
	var stmts []string
	for _, table := range []string{"hypothesis_ledger", "investigation_findings", "investigation_rounds", "investigation_partitions"} {
		has, err := s.hasColumn(table, "tenant_id")
		if err != nil {
			return err
		}
		if !has {
			stmts = append(stmts, `ALTER TABLE `+table+` ADD COLUMN tenant_id TEXT`)
		}
	}
	return s.execAll(stmts)
}

func (s *Store) MigrateDownV15() error {
	return s.execAll(schemaV15DownSQL())
}

func (s *Store) applySchemaV16() error {
	if err := s.execAll(schemaV16SQL()); err != nil {
		return err
	}
	var stmts []string
	for _, table := range []string{"proveit_runs", "sealed_holdout_access", "release_freezes"} {
		has, err := s.hasColumn(table, "tenant_id")
		if err != nil {
			return err
		}
		if !has {
			stmts = append(stmts, `ALTER TABLE `+table+` ADD COLUMN tenant_id TEXT`)
		}
	}
	return s.execAll(stmts)
}

func (s *Store) MigrateDownV16() error {
	return s.execAll(schemaV16DownSQL())
}

func (s *Store) applySchemaV17() error {
	return s.execAll(schemaV17SQL())
}

func (s *Store) MigrateDownV17() error {
	return s.execAll(schemaV17DownSQL())
}

func (s *Store) applySchemaV18() error {
	return s.execAll(schemaV18SQL())
}

func (s *Store) MigrateDownV18() error {
	return s.execAll(schemaV18DownSQL())
}

func (s *Store) applySchemaV19() error {
	return s.execAll(schemaV19SQL())
}

func (s *Store) MigrateDownV19() error {
	return s.execAll(schemaV19DownSQL())
}

func (s *Store) applySchemaV20() error {
	return s.execAll(schemaV20SQL())
}

func (s *Store) MigrateDownV20() error {
	return s.execAll(schemaV20DownSQL())
}

func (s *Store) applySchemaV21() error {
	return s.execAll(schemaV21SQL())
}

func (s *Store) MigrateDownV21() error {
	return s.execAll(schemaV21DownSQL())
}

func (s *Store) applySchemaV22() error {
	return s.execAll(schemaV22SQL())
}

func (s *Store) MigrateDownV22() error {
	return s.execAll(schemaV22DownSQL())
}

func (s *Store) applySchemaV23() error {
	return s.execAll(schemaV23SQL())
}

func (s *Store) MigrateDownV23() error {
	return s.execAll(schemaV23DownSQL())
}

func (s *Store) ensureMigrationCatalog() error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta (
			key TEXT PRIMARY KEY,
			value TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS schema_migrations (
			version INTEGER PRIMARY KEY,
			applied_at TEXT NOT NULL
		)`,
	}
	return s.execAll(stmts)
}

func (s *Store) recordMigration(version int) error {
	now := clock.Format(time.Now().UTC())
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO schema_migrations(version, applied_at) VALUES (?, ?) ON CONFLICT(version) DO NOTHING`), version, now)
		return err
	})
}

func (s *Store) stampSchemaVersion(version string) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", version)
		return err
	})
}

func (s *Store) withMigrationLock(fn func() error) error {
	if s.dialect == Postgres {
		ctx := context.Background()
		conn, err := s.db.Conn(ctx)
		if err != nil {
			return err
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, `SELECT pg_advisory_lock($1)`, migrationLockKey); err != nil {
			return err
		}
		defer func() { _, _ = conn.ExecContext(ctx, `SELECT pg_advisory_unlock($1)`, migrationLockKey) }()
		return fn()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ensureMigrationCatalog(); err != nil {
		return err
	}
	holder := fmt.Sprintf("migrate-%d", time.Now().UnixNano())
	deadline := time.Now().Add(15 * time.Second)
	for {
		var res sql.Result
		if err := s.retryBusy(func() (err error) {
			res, err = s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`), "migration_lock", holder)
			return err
		}); err != nil {
			return err
		}
		n, _ := res.RowsAffected()
		if n == 1 {
			break
		}
		var current string
		_ = s.db.QueryRow(`SELECT value FROM meta WHERE key = 'migration_lock'`).Scan(&current)
		if current == holder {
			break
		}
		if time.Now().After(deadline) {
			_, _ = s.db.Exec(`DELETE FROM meta WHERE key = 'migration_lock'`)
			continue
		}
		time.Sleep(25 * time.Millisecond)
	}
	defer func() {
		_ = s.retryBusy(func() error {
			_, err := s.db.Exec(s.q(`DELETE FROM meta WHERE key = ? AND value = ?`), "migration_lock", holder)
			return err
		})
	}()
	return fn()
}

func (s *Store) migrate() error {
	return s.Migrate()
}

// OpenRaw opens the database without applying pending migrations.
func OpenRaw(dsn string) (*Store, error) {
	return openStore(dsn, false)
}

func schemaV14SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS scheduler_leases (
			name TEXT PRIMARY KEY,
			holder TEXT NOT NULL,
			heartbeat_at TEXT NOT NULL,
			expires_at TEXT NOT NULL,
			fencing_token TEXT NOT NULL
		)`,
	}
}

func schemaV14DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_credentials_tenant`,
		`DROP INDEX IF EXISTS idx_api_tokens_tenant`,
		`DROP INDEX IF EXISTS idx_case_board_tenant`,
		`DROP INDEX IF EXISTS idx_open_members_tenant`,
		`DROP INDEX IF EXISTS idx_scheduler_leases_expires`,
		`DROP TABLE IF EXISTS scheduler_leases`,
	}
}

func schemaV15SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS hypothesis_ledger (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			investigation_id TEXT NOT NULL,
			fingerprint TEXT NOT NULL,
			snapshot_hash TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_hypothesis_ledger_fp
			ON hypothesis_ledger (tenant_id, domain_id, snapshot_hash, fingerprint)`,
		`CREATE INDEX IF NOT EXISTS idx_hypothesis_ledger_inv
			ON hypothesis_ledger (investigation_id, status)`,
		`CREATE TABLE IF NOT EXISTS investigation_findings (
			id TEXT NOT NULL,
			investigation_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			round INTEGER NOT NULL,
			author_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			execution_status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_investigation_findings_inv
			ON investigation_findings (investigation_id, round)`,
		`CREATE TABLE IF NOT EXISTS investigation_rounds (
			id TEXT NOT NULL,
			investigation_id TEXT NOT NULL,
			round INTEGER NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_investigation_rounds_inv
			ON investigation_rounds (investigation_id, round, tenant_id)`,
		`CREATE TABLE IF NOT EXISTS investigation_partitions (
			id TEXT NOT NULL,
			investigation_id TEXT NOT NULL,
			partition_key TEXT NOT NULL,
			status TEXT NOT NULL,
			holder TEXT,
			fencing_token TEXT,
			lease_until TEXT,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_investigation_partitions_key
			ON investigation_partitions (investigation_id, partition_key, tenant_id)`,
	}
}

func schemaV15DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_investigation_partitions_key`,
		`DROP TABLE IF EXISTS investigation_partitions`,
		`DROP INDEX IF EXISTS idx_investigation_rounds_inv`,
		`DROP TABLE IF EXISTS investigation_rounds`,
		`DROP INDEX IF EXISTS idx_investigation_findings_inv`,
		`DROP TABLE IF EXISTS investigation_findings`,
		`DROP INDEX IF EXISTS idx_hypothesis_ledger_inv`,
		`DROP INDEX IF EXISTS idx_hypothesis_ledger_fp`,
		`DROP TABLE IF EXISTS hypothesis_ledger`,
	}
}

func schemaV16SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS proveit_runs (
			id TEXT NOT NULL,
			kind TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_proveit_runs_kind
			ON proveit_runs (tenant_id, kind, created_at)`,
		`CREATE TABLE IF NOT EXISTS sealed_holdout_access (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			split_id TEXT NOT NULL,
			actor_id TEXT NOT NULL,
			purpose TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_sealed_holdout_access_domain
			ON sealed_holdout_access (tenant_id, domain_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS release_freezes (
			id TEXT NOT NULL,
			release_id TEXT NOT NULL,
			config_hash TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_release_freezes_release
			ON release_freezes (tenant_id, release_id)`,
	}
}

func schemaV16DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_release_freezes_release`,
		`DROP TABLE IF EXISTS release_freezes`,
		`DROP INDEX IF EXISTS idx_sealed_holdout_access_domain`,
		`DROP TABLE IF EXISTS sealed_holdout_access`,
		`DROP INDEX IF EXISTS idx_proveit_runs_kind`,
		`DROP TABLE IF EXISTS proveit_runs`,
	}
}

func schemaV17SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS business_value_runs (
			id TEXT NOT NULL,
			dataset_id TEXT NOT NULL,
			method TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_business_value_runs_dataset
			ON business_value_runs (tenant_id, dataset_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS public_submissions (
			id TEXT NOT NULL,
			benchmark TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_public_submissions_bench
			ON public_submissions (tenant_id, benchmark, status)`,
		`CREATE TABLE IF NOT EXISTS challenge_packs (
			id TEXT NOT NULL,
			name TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_challenge_packs_status
			ON challenge_packs (tenant_id, status)`,
	}
}

func schemaV17DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_challenge_packs_status`,
		`DROP TABLE IF EXISTS challenge_packs`,
		`DROP INDEX IF EXISTS idx_public_submissions_bench`,
		`DROP TABLE IF EXISTS public_submissions`,
		`DROP INDEX IF EXISTS idx_business_value_runs_dataset`,
		`DROP TABLE IF EXISTS business_value_runs`,
	}
}

func schemaV18SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS done_evaluations (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			subject_kind TEXT NOT NULL,
			subject_id TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_done_evaluations_subject
			ON done_evaluations (tenant_id, subject_kind, subject_id, created_at)`,
	}
}

func schemaV18DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_done_evaluations_subject`,
		`DROP TABLE IF EXISTS done_evaluations`,
	}
}

func schemaV19SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS replication_gates (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			subject_kind TEXT NOT NULL,
			subject_id TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_replication_gates_subject
			ON replication_gates (tenant_id, subject_kind, subject_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS evaluator_locks (
			id TEXT NOT NULL,
			run_kind TEXT NOT NULL,
			run_id TEXT NOT NULL,
			hash TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_evaluator_locks_run
			ON evaluator_locks (tenant_id, run_kind, run_id, created_at)`,
	}
}

func schemaV19DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_evaluator_locks_run`,
		`DROP TABLE IF EXISTS evaluator_locks`,
		`DROP INDEX IF EXISTS idx_replication_gates_subject`,
		`DROP TABLE IF EXISTS replication_gates`,
	}
}

func schemaV20SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS triage_runs (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_triage_runs_domain
			ON triage_runs (tenant_id, domain_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS intake_records (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			subject_kind TEXT NOT NULL,
			subject_id TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_intake_records_subject
			ON intake_records (tenant_id, subject_kind, subject_id, created_at)`,
	}
}

func schemaV20DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_intake_records_subject`,
		`DROP TABLE IF EXISTS intake_records`,
		`DROP INDEX IF EXISTS idx_triage_runs_domain`,
		`DROP TABLE IF EXISTS triage_runs`,
	}
}

func schemaV21SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS tool_trust_records (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			tool_name TEXT NOT NULL,
			tier TEXT NOT NULL,
			body TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tool_trust_domain
			ON tool_trust_records (tenant_id, domain_id, tool_name)`,
		`CREATE TABLE IF NOT EXISTS tool_tier_changes (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			agent_id TEXT NOT NULL,
			tool_name TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_tool_tier_changes_domain
			ON tool_tier_changes (tenant_id, domain_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS critic_reviews (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			action_id TEXT NOT NULL,
			decision TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_critic_reviews_case
			ON critic_reviews (tenant_id, case_id, created_at)`,
	}
}

func schemaV21DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_critic_reviews_case`,
		`DROP TABLE IF EXISTS critic_reviews`,
		`DROP INDEX IF EXISTS idx_tool_tier_changes_domain`,
		`DROP TABLE IF EXISTS tool_tier_changes`,
		`DROP INDEX IF EXISTS idx_tool_trust_domain`,
		`DROP TABLE IF EXISTS tool_trust_records`,
	}
}

func schemaV22SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS wiki_sources (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			kind TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_wiki_sources_hash
			ON wiki_sources (tenant_id, domain_id, content_hash)`,
		`CREATE INDEX IF NOT EXISTS idx_wiki_sources_domain
			ON wiki_sources (tenant_id, domain_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS wiki_pages (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			path TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			updated_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_wiki_pages_path
			ON wiki_pages (tenant_id, domain_id, path)`,
		`CREATE TABLE IF NOT EXISTS wiki_lint_results (
			id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			page_id TEXT NOT NULL,
			status TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, id)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_wiki_lint_page
			ON wiki_lint_results (tenant_id, page_id, created_at)`,
	}
}

func schemaV22DownSQL() []string {
	return []string{
		`DROP INDEX IF EXISTS idx_wiki_lint_page`,
		`DROP TABLE IF EXISTS wiki_lint_results`,
		`DROP INDEX IF EXISTS idx_wiki_pages_path`,
		`DROP TABLE IF EXISTS wiki_pages`,
		`DROP INDEX IF EXISTS idx_wiki_sources_domain`,
		`DROP INDEX IF EXISTS idx_wiki_sources_hash`,
		`DROP TABLE IF EXISTS wiki_sources`,
	}
}

func schemaV23SQL() []string {
	return []string{
		`CREATE TABLE IF NOT EXISTS observation_archive (
			id TEXT NOT NULL,
			case_id TEXT NOT NULL,
			domain_id TEXT NOT NULL,
			content_hash TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, case_id, content_hash)
		)`,
		`CREATE INDEX IF NOT EXISTS idx_observation_archive_case
			ON observation_archive (tenant_id, case_id, created_at)`,
		`CREATE TABLE IF NOT EXISTS model_facts (
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			capability TEXT NOT NULL,
			body TEXT NOT NULL,
			created_at TEXT NOT NULL,
			tenant_id TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (tenant_id, provider, model, capability)
		)`,
	}
}

func schemaV23DownSQL() []string {
	return []string{
		`DROP TABLE IF EXISTS model_facts`,
		`DROP INDEX IF EXISTS idx_observation_archive_case`,
		`DROP TABLE IF EXISTS observation_archive`,
	}
}
