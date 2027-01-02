package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/model"
	"github.com/idristarwala/agent-factory/internal/redact"
	"github.com/idristarwala/agent-factory/internal/secrets"
	"github.com/jackc/pgx/v5/pgconn"
)

type Dialect string

const (
	SQLite   Dialect = "sqlite"
	Postgres Dialect = "postgres"
)

type Store struct {
	db           *sql.DB
	rdb          *sql.DB
	dialect      Dialect
	dsn          string
	mu           *sync.Mutex
	hub          *notifyHub
	listenCancel context.CancelFunc
	listenWG     *sync.WaitGroup
	tenant       string
	tenantBound  bool
	signing      *signingKey
}

// FieldFilter is one JSON field equality used by list queries.
type FieldFilter struct {
	Field string
	Value string
}

func Open(dsn string) (*Store, error) {
	st, err := openStore(dsn, true)
	if err != nil {
		return nil, err
	}
	secrets.BindKeyPersister(st)
	if err := secrets.EnsureProcessDEK(); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err := st.vaultStoredDomainSecrets(); err != nil {
		_ = st.Close()
		return nil, err
	}
	return st, nil
}

// OpenThrowaway opens a SQLite file that is deleted after use. It never waits
// for the disk, and the process keeps saving its encryption key where it did.
// A new file starts as a copy of an empty database, because creating every
// table takes longer than most of the work done in one.
func OpenThrowaway(path string) (*Store, error) {
	dsn := path + "?_pragma=synchronous(0)"
	empty, err := emptyDatabase()
	if err != nil {
		return openStore(dsn, true)
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return openStore(dsn, true)
	}
	_, err = file.Write(empty)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	return openStore(dsn, false)
}

// emptyDatabase returns the bytes of a SQLite file that has every table and no
// records. It is made once in a process.
var emptyDatabase = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "agent-factory-empty-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "empty.db")
	st, err := openStore(path+"?_pragma=synchronous(0)", true)
	if err != nil {
		return nil, err
	}
	// Closing the last connection moves everything into the one file.
	if err := st.Close(); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func openStore(dsn string, migrate bool) (*Store, error) {
	dialect, driver, source, err := parseDSN(dsn)
	if err != nil {
		return nil, err
	}
	listenDSN := strings.TrimSpace(dsn)
	if dialect == SQLite {
		source = sqliteSource(source)
	}
	db, err := sql.Open(driver, source)
	if err != nil {
		return nil, err
	}
	s := &Store{db: db, dialect: dialect, dsn: listenDSN, hub: newNotifyHub(), mu: &sync.Mutex{}, listenWG: &sync.WaitGroup{}, signing: &signingKey{}}
	if dialect == SQLite {
		db.SetMaxOpenConns(1)
		if err := s.retryBusy(func() error {
			_, err := db.Exec(`PRAGMA journal_mode=WAL`)
			return err
		}); err != nil {
			_ = db.Close()
			return nil, err
		}
		if err := s.retryBusy(func() error {
			_, err := db.Exec(`PRAGMA foreign_keys=ON`)
			return err
		}); err != nil {
			_ = db.Close()
			return nil, err
		}
		if err := s.retryBusy(func() error {
			_, err := db.Exec(`PRAGMA busy_timeout=5000`)
			return err
		}); err != nil {
			_ = db.Close()
			return nil, err
		}
		if sqliteSupportsConcurrentReads(source) {
			rdb, err := sql.Open(driver, sqliteReadSource(source))
			if err != nil {
				_ = db.Close()
				return nil, err
			}
			rdb.SetMaxOpenConns(8)
			rdb.SetMaxIdleConns(8)
			s.rdb = rdb
		}
	} else {
		db.SetMaxOpenConns(16)
		db.SetConnMaxLifetime(time.Hour)
	}
	if migrate {
		if err := s.migrate(); err != nil {
			_ = db.Close()
			return nil, err
		}
	}
	s.startListener()
	return s, nil
}

func sqliteSource(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)"
}

func sqliteReadSource(path string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=query_only(1)"
}

func sqliteSupportsConcurrentReads(source string) bool {
	trimmed := strings.TrimSpace(source)
	return trimmed != "" && trimmed != ":memory:" && !strings.Contains(trimmed, "mode=memory")
}

// MigrateDownV13 drops v1.0.0 Wave B hot-column indexes and lifecycle tables.
// Hot columns stay in place so a down/up cycle remains readable; schema_version returns to 12.
func (s *Store) MigrateDownV13() error {
	for _, stmt := range schemaV13DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 13)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "12")
		return err
	})
}

// MigrateDownV12 drops the v0.13.0 Wave B stream, deferred-tool, and checkpoint tables.
func (s *Store) MigrateDownV12() error {
	for _, stmt := range schemaV12DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 12)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "11")
		return err
	})
}

// MigrateDownV11 drops the v0.13.0 Wave A identity and review-ops tables.
func (s *Store) MigrateDownV11() error {
	for _, stmt := range schemaV11DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 11)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "10")
		return err
	})
}

// MigrateDownV10 drops the v0.12.0 Wave C memory tables.
func (s *Store) MigrateDownV10() error {
	for _, stmt := range schemaV10DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 10)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "9")
		return err
	})
}

// MigrateDownV9 drops the v0.11.0 case board table.
func (s *Store) MigrateDownV9() error {
	for _, stmt := range schemaV9DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 9)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "8")
		return err
	})
}

// MigrateDownV8 drops Wave 3 governance state. Timestamp normalization is not reversed.
func (s *Store) MigrateDownV8() error {
	for _, stmt := range schemaV8DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 8)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "7")
		return err
	})
}

// MigrateDownV7 drops v0.9.0 image, lineage, and add-on tables.
func (s *Store) MigrateDownV7() error {
	for _, stmt := range schemaV7DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 7)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "6")
		return err
	})
}

// MigrateDownV6 drops Wave 2 eval and trigger tables.
func (s *Store) MigrateDownV6() error {
	for _, stmt := range schemaV6DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 6)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "5")
		return err
	})
}

// MigrateDownV5 drops Wave 1 governance tables. Tests use it to prove up/down parity.
func (s *Store) MigrateDownV5() error {
	for _, stmt := range schemaV5DownSQL() {
		if err := s.retryBusy(func() error {
			_, err := s.db.Exec(stmt)
			return err
		}); err != nil {
			return fmt.Errorf("migrate down: %w\n%s", err, stmt)
		}
	}
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`DELETE FROM schema_migrations WHERE version = ?`), 5)
		return err
	}); err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), "schema_version", "4")
		return err
	})
}

func parseDSN(dsn string) (Dialect, string, string, error) {
	trimmed := strings.TrimSpace(dsn)
	if trimmed == "" {
		return "", "", "", fmt.Errorf("empty database dsn")
	}
	if strings.HasPrefix(trimmed, "postgres://") || strings.HasPrefix(trimmed, "postgresql://") {
		return Postgres, "pgx", trimmed, nil
	}
	if strings.HasPrefix(trimmed, "sqlite:") {
		path := strings.TrimPrefix(trimmed, "sqlite:")
		return SQLite, "sqlite", path, nil
	}
	return SQLite, "sqlite", trimmed, nil
}

func (s *Store) Close() error {
	if s.listenCancel != nil {
		s.listenCancel()
		s.listenWG.Wait()
	}
	var first error
	if s.rdb != nil && s.rdb != s.db {
		first = s.rdb.Close()
	}
	if err := s.db.Close(); err != nil && first == nil {
		first = err
	}
	return first
}
func (s *Store) Dialect() Dialect { return s.dialect }
func (s *Store) DB() *sql.DB      { return s.db }

func (s *Store) reader() *sql.DB {
	if s.rdb != nil {
		return s.rdb
	}
	return s.db
}

func (s *Store) q(query string) string {
	if s.dialect != Postgres {
		return query
	}
	var b strings.Builder
	n := 1
	for i := 0; i < len(query); i++ {
		if query[i] == '?' {
			fmt.Fprintf(&b, "$%d", n)
			n++
			continue
		}
		b.WriteByte(query[i])
	}
	return b.String()
}

func (s *Store) Put(kind, id string, body any) error {
	raw, err := canonical.JSON(body)
	if err != nil {
		return err
	}
	if lessonUsageKind(kind) {
		return s.Tx(func(tx *sql.Tx) error {
			return s.putRawTx(tx, kind, id, raw)
		})
	}
	hot, err := s.liveHotColumns(kind, id, raw)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		storedID := s.recordKey(id)
		if err := s.refuseForeignRecord(kind, storedID); err != nil {
			return err
		}
		_, err := s.db.Exec(s.q(`INSERT INTO records(kind, id, body, domain_id, state, case_id, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, kind, id) DO UPDATE SET body = excluded.body, domain_id = excluded.domain_id, state = excluded.state, case_id = excluded.case_id, created_at = excluded.created_at`),
			kind, storedID, string(raw), emptyToNil(hot.DomainID), emptyToNil(hot.State), emptyToNil(hot.CaseID), emptyToNil(hot.CreatedAt), hot.TenantID)
		return err
	})
}

func (s *Store) ExecTx(tx *sql.Tx, query string, args ...any) (sql.Result, error) {
	return tx.Exec(s.q(query), args...)
}

func (s *Store) PutTx(tx *sql.Tx, kind, id string, body any) error {
	raw, err := canonical.JSON(body)
	if err != nil {
		return err
	}
	return s.putRawTx(tx, kind, id, raw)
}

func (s *Store) putRawTx(tx *sql.Tx, kind, id string, raw []byte) error {
	hot, err := s.liveHotColumns(kind, id, raw)
	if err != nil {
		return err
	}
	storedID := s.recordKey(id)
	if err := s.refuseForeignRecordTx(tx, kind, storedID); err != nil {
		return err
	}
	_, err = tx.Exec(s.q(`INSERT INTO records(kind, id, body, domain_id, state, case_id, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, kind, id) DO UPDATE SET body = excluded.body, domain_id = excluded.domain_id, state = excluded.state, case_id = excluded.case_id, created_at = excluded.created_at`),
		kind, storedID, string(raw), emptyToNil(hot.DomainID), emptyToNil(hot.State), emptyToNil(hot.CaseID), emptyToNil(hot.CreatedAt), hot.TenantID)
	if err != nil {
		return err
	}
	return s.syncLessonUsageTx(tx, kind, storedID, raw, hot.TenantID)
}

func (s *Store) Get(kind, id string) (map[string]any, error) {
	var out map[string]any
	err := s.retryBusy(func() error {
		var body string
		query := `SELECT body FROM records WHERE kind = ? AND id = ?`
		args := []any{kind, s.recordKey(id)}
		if clause, extra := s.tenantClause(""); clause != "" {
			query += clause
			args = append(args, extra...)
		}
		err := s.reader().QueryRow(s.q(query), args...).Scan(&body)
		if err == sql.ErrNoRows && s.recordKey(id) != id {
			legacy := []any{kind, id}
			legacyQuery := `SELECT body FROM records WHERE kind = ? AND id = ?`
			if clause, extra := s.tenantClause(""); clause != "" {
				legacyQuery += clause
				legacy = append(legacy, extra...)
			}
			err = s.reader().QueryRow(s.q(legacyQuery), legacy...).Scan(&body)
		}
		if err == sql.ErrNoRows {
			out = nil
			return nil
		}
		if err != nil {
			return err
		}
		decoded := map[string]any{}
		if err := json.Unmarshal([]byte(body), &decoded); err != nil {
			return err
		}
		out = decoded
		return nil
	})
	return out, err
}

// GetTyped loads one record and decodes the stored JSON in a single pass.
func GetTyped[T any](s *Store, kind, id string) (T, error) {
	var out T
	err := s.retryBusy(func() error {
		var body string
		query := `SELECT body FROM records WHERE kind = ? AND id = ?`
		args := []any{kind, s.recordKey(id)}
		if clause, extra := s.tenantClause(""); clause != "" {
			query += clause
			args = append(args, extra...)
		}
		err := s.reader().QueryRow(s.q(query), args...).Scan(&body)
		if err == sql.ErrNoRows {
			var zero T
			out = zero
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), &out)
	})
	return out, err
}

func (s *Store) GetTx(tx *sql.Tx, kind, id string) (map[string]any, error) {
	return s.getTx(tx, kind, id, false)
}

// GetTxForUpdate loads a record and, on Postgres, locks the row with FOR UPDATE.
// SQLite write transactions already serialize writers, so this falls back to GetTx.
func (s *Store) GetTxForUpdate(tx *sql.Tx, kind, id string) (map[string]any, error) {
	return s.getTx(tx, kind, id, s.dialect == Postgres)
}

func (s *Store) getTx(tx *sql.Tx, kind, id string, forUpdate bool) (map[string]any, error) {
	var body string
	query := `SELECT body FROM records WHERE kind = ? AND id = ?`
	args := []any{kind, s.recordKey(id)}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	if forUpdate {
		query += ` FOR UPDATE`
	}
	err := tx.QueryRow(s.q(query), args...).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		return nil, err
	}
	return out, nil
}

func Decode[T any](raw map[string]any) (T, error) {
	var out T
	b, err := json.Marshal(raw)
	if err != nil {
		return out, err
	}
	err = json.Unmarshal(b, &out)
	return out, err
}

func (s *Store) All(kind string) ([]map[string]any, error) {
	return s.ListWhere(kind, nil, 0, 0)
}

func (s *Store) Count(kind string) (int, error) {
	return s.CountWhere(kind, nil)
}

func (s *Store) List(kind string, limit, offset int) ([]map[string]any, error) {
	return s.ListWhere(kind, nil, limit, offset)
}

func (s *Store) ListAfter(kind, cursor string, limit int) ([]map[string]any, error) {
	return s.ListAfterWhere(kind, cursor, limit, nil)
}

func (s *Store) CountWhere(kind string, filters []FieldFilter) (int, error) {
	query, args, err := s.recordQuery(`SELECT COUNT(*) FROM records`, kind, filters, "", 0, 0, false)
	if err != nil {
		return 0, err
	}
	var n int
	err = s.retryBusy(func() error {
		return s.reader().QueryRow(s.q(query), args...).Scan(&n)
	})
	return n, err
}

func (s *Store) ListWhere(kind string, filters []FieldFilter, limit, offset int) ([]map[string]any, error) {
	if offset < 0 {
		offset = 0
	}
	query, args, err := s.recordQuery(`SELECT body FROM records`, kind, filters, "", limit, offset, false)
	if err != nil {
		return nil, err
	}
	return s.queryBodies(query, args)
}

func (s *Store) ListAfterWhere(kind, cursor string, limit int, filters []FieldFilter) ([]map[string]any, error) {
	if limit <= 0 {
		limit = 50
	}
	query, args, err := s.recordQuery(`SELECT body FROM records`, kind, filters, cursor, limit, 0, true)
	if err != nil {
		return nil, err
	}
	return s.queryBodies(query, args)
}

func (s *Store) Find(kind, field, value string) ([]map[string]any, error) {
	return s.ListWhere(kind, []FieldFilter{{Field: field, Value: value}}, 0, 0)
}

// FindTyped loads matching records and decodes each body in a single pass.
func FindTyped[T any](s *Store, kind, field, value string) ([]T, error) {
	if !safeJSONField(field) {
		return nil, fmt.Errorf("invalid field %q", field)
	}
	query := `SELECT body FROM records WHERE kind = ? AND json_extract(body, '$.` + field + `') = ?`
	args := []any{kind, value}
	if hotColumnFilter(field) {
		query = `SELECT body FROM records WHERE kind = ? AND ` + hotColumnName(field) + ` = ?`
		args = []any{kind, value}
	} else if s.dialect == Postgres {
		query = `SELECT body FROM records WHERE kind = ? AND ((body::jsonb)->>?) = ?`
		args = []any{kind, field, value}
	}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	query += ` ORDER BY id`
	var out []T
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var scanned []T
		for rows.Next() {
			var body string
			if err := rows.Scan(&body); err != nil {
				return err
			}
			var item T
			if err := json.Unmarshal([]byte(body), &item); err != nil {
				return err
			}
			scanned = append(scanned, item)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		out = scanned
		return nil
	})
	return out, err
}

func (s *Store) queryBodies(query string, args []any) ([]map[string]any, error) {
	var out []map[string]any
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		scanned, err := scanBodies(rows)
		if err != nil {
			return err
		}
		out = scanned
		return nil
	})
	return out, err
}

func (s *Store) recordQuery(prefix, kind string, filters []FieldFilter, cursor string, limit, offset int, after bool) (string, []any, error) {
	query := prefix + ` WHERE kind = ?`
	args := []any{kind}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	if after {
		query += ` AND id > ?`
		args = append(args, cursor)
	}
	for _, filter := range filters {
		if !safeJSONField(filter.Field) {
			return "", nil, fmt.Errorf("invalid field %q", filter.Field)
		}
		if hotColumnFilter(filter.Field) {
			query += ` AND ` + hotColumnName(filter.Field) + ` = ?`
			args = append(args, filter.Value)
			continue
		}
		if s.dialect == Postgres {
			query += ` AND ((body::jsonb)->>?) = ?`
			args = append(args, filter.Field, filter.Value)
			continue
		}
		query += ` AND json_extract(body, '$.` + filter.Field + `') = ?`
		args = append(args, filter.Value)
	}
	if strings.HasPrefix(prefix, "SELECT body") {
		query += ` ORDER BY id`
	}
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if !after {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	return query, args, nil
}

// GroupCount returns SQL GROUP BY counts for one JSON field.
func (s *Store) GroupCount(kind, field, domainID string) (map[string]int, error) {
	if !safeJSONField(field) {
		return nil, fmt.Errorf("invalid field %q", field)
	}
	query := `SELECT json_extract(body, '$.` + field + `'), COUNT(*) FROM records WHERE kind = ?`
	args := []any{kind}
	if s.dialect == Postgres {
		query = `SELECT ((body::jsonb)->>?), COUNT(*) FROM records WHERE kind = ?`
		args = []any{field, kind}
	}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	query += ` GROUP BY 1`
	out := map[string]int{}
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key sql.NullString
			var n int
			if err := rows.Scan(&key, &n); err != nil {
				return err
			}
			out[key.String] = n
		}
		return rows.Err()
	})
	return out, err
}

// PendingProposals returns proposals that still need a decision. A proposal is
// left out once its case has ended or has moved on to a newer proposal, so a
// corrected answer does not come back to the reviewer.
func (s *Store) PendingProposals(limit, offset int, cursor string) ([]map[string]any, int, error) {
	notDecided := `NOT EXISTS (SELECT 1 FROM records d WHERE d.kind = 'decision' AND d.tenant_id = p.tenant_id AND ` + s.jsonFieldEquals("d.body", "proposal_id", "p.id") + `)`
	caseProposal := s.jsonField("c.body", "proposal_id")
	notDecided += ` AND NOT EXISTS (SELECT 1 FROM records c WHERE c.kind = 'case' AND c.tenant_id = p.tenant_id AND ` +
		s.jsonFieldEquals("p.body", "case_id", "c.id") + ` AND (` + s.jsonField("c.body", "condition") + ` IN ('completed', 'failed', 'cancelled', 'incomplete')` +
		` OR (COALESCE(` + caseProposal + `, '') <> '' AND ` + caseProposal + ` <> p.id)))`
	countQuery := `SELECT COUNT(*) FROM records p WHERE p.kind = 'proposal' AND ` + notDecided
	countArgs := []any{}
	if clause, extra := s.tenantClause("p"); clause != "" {
		countQuery += clause
		countArgs = append(countArgs, extra...)
	}
	var total int
	if err := s.retryBusy(func() error {
		return s.reader().QueryRow(s.q(countQuery), countArgs...).Scan(&total)
	}); err != nil {
		return nil, 0, err
	}
	query := `SELECT p.body FROM records p WHERE p.kind = 'proposal' AND ` + notDecided
	args := []any{}
	if clause, extra := s.tenantClause("p"); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	if cursor != "" {
		query += ` AND p.id > ?`
		args = append(args, cursor)
	}
	query += ` ORDER BY p.id`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
		if cursor == "" {
			query += ` OFFSET ?`
			args = append(args, offset)
		}
	}
	rows, err := s.queryBodies(query, args)
	return rows, total, err
}

func (s *Store) jsonField(bodyExpr, field string) string {
	if s.dialect == Postgres {
		return `((` + bodyExpr + `)::jsonb->>'` + field + `')`
	}
	return `json_extract(` + bodyExpr + `, '$.` + field + `')`
}

func (s *Store) jsonFieldEquals(bodyExpr, field, idExpr string) string {
	return s.jsonField(bodyExpr, field) + ` = ` + idExpr
}

func (s *Store) FindTx(tx *sql.Tx, kind, field, value string) ([]map[string]any, error) {
	if !safeJSONField(field) {
		return nil, fmt.Errorf("invalid field %q", field)
	}
	query := `SELECT body FROM records WHERE kind = ? AND json_extract(body, '$.` + field + `') = ?`
	args := []any{kind, value}
	if hotColumnFilter(field) {
		query = `SELECT body FROM records WHERE kind = ? AND ` + hotColumnName(field) + ` = ?`
		args = []any{kind, value}
	} else if s.dialect == Postgres {
		query = `SELECT body FROM records WHERE kind = ? AND ((body::jsonb)->>?) = ?`
		args = []any{kind, field, value}
	}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	query += ` ORDER BY id`
	rows, err := tx.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanBodies(rows)
}

func scanBodies(rows *sql.Rows) ([]map[string]any, error) {
	var out []map[string]any
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(body), &rec); err != nil {
			return nil, err
		}
		out = append(out, rec)
	}
	return out, rows.Err()
}

func safeJSONField(field string) bool {
	if field == "" {
		return false
	}
	for i := 0; i < len(field); i++ {
		c := field[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' {
			return false
		}
	}
	return true
}

func (s *Store) AppendEvent(at, kind string, body map[string]any) error {
	safe := redact.Value(body)
	raw, err := canonical.JSON(safe)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		hot, err := s.liveHotColumns("event", "", raw)
		if err != nil {
			return err
		}
		var last error
		for attempt := 0; attempt < 8; attempt++ {
			var seq int64
			if err := s.db.QueryRow(s.q(`SELECT COALESCE(MAX(seq), 0) + 1 FROM events WHERE tenant_id = ?`), hot.TenantID).Scan(&seq); err != nil {
				return err
			}
			_, last = s.db.Exec(s.q(`INSERT INTO events(seq, at, kind, body, tenant_id, domain_id) VALUES (?, ?, ?, ?, ?, ?)`), seq, at, kind, string(raw), hot.TenantID, emptyToNil(hot.DomainID))
			if last == nil {
				s.Notify("event", hot.DomainID)
				return nil
			}
			if !isUniqueConflict(last) {
				return last
			}
		}
		return last
	})
}

func (s *Store) Events() ([]model.Event, error) {
	query := `SELECT seq, at, kind, body FROM events WHERE tenant_id = ?`
	args := []any{s.currentTenantID()}
	query += ` ORDER BY seq`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []model.Event
	for rows.Next() {
		var ev model.Event
		var body string
		if err := rows.Scan(&ev.Seq, &ev.At, &ev.Kind, &body); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(body), &ev.Body); err != nil {
			return nil, err
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

func (s *Store) Tx(fn func(*sql.Tx) error) error {
	return s.TxContext(context.Background(), fn)
}

func (s *Store) TxContext(ctx context.Context, fn func(*sql.Tx) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	attempts := 1
	if s.dialect == Postgres {
		attempts = 8
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		attempts = 12
	}
	var last error
	for i := 0; i < attempts; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		opts := &sql.TxOptions{}
		if s.dialect == Postgres {
			opts.Isolation = sql.LevelReadCommitted
		}
		tx, err := s.db.BeginTx(ctx, opts)
		if err != nil {
			if s.dialect == SQLite && IsBusy(err) {
				last = err
				time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}
		if s.dialect == SQLite {
			if _, err := tx.Exec(`SELECT 1`); err != nil {
				_ = tx.Rollback()
				if IsBusy(err) {
					last = err
					time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
					continue
				}
				return err
			}
		}
		if err := fn(tx); err != nil {
			_ = tx.Rollback()
			if s.dialect == Postgres && isSerialization(err) {
				last = err
				time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
				continue
			}
			if s.dialect == SQLite && IsBusy(err) {
				last = err
				time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}
		if err := tx.Commit(); err != nil {
			if s.dialect == Postgres && isSerialization(err) {
				last = err
				time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
				continue
			}
			if s.dialect == SQLite && IsBusy(err) {
				last = err
				time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
				continue
			}
			return err
		}
		return nil
	}
	return last
}

func isSerialization(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && (pgErr.Code == "40001" || pgErr.Code == "40P01") {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "40001") || strings.Contains(msg, "could not serialize")
}

// IsBusy reports a SQLite lock that should be retried. busy_timeout does not
// cover every WAL snapshot conflict, so callers retry these errors.
func IsBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "database is locked") || strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "busy_snapshot")
}

func isUniqueConflict(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "unique constraint") || strings.Contains(msg, "duplicate key") || strings.Contains(msg, "sqlstate 23505")
}

func (s *Store) retryBusy(fn func() error) error {
	if s.dialect != SQLite {
		return fn()
	}
	var last error
	for i := 0; i < 12; i++ {
		last = fn()
		if last == nil || !IsBusy(last) {
			return last
		}
		time.Sleep(time.Duration(i+1) * 5 * time.Millisecond)
	}
	return last
}

func (s *Store) refuseForeignRecord(kind, id string) error {
	return s.refuseForeignRecordTx(nil, kind, id)
}

func (s *Store) refuseForeignRecordTx(tx *sql.Tx, kind, id string) error {
	var tenant sql.NullString
	query := s.q(`SELECT tenant_id FROM records WHERE kind = ? AND id = ? AND tenant_id = ?`)
	var err error
	if tx != nil {
		err = tx.QueryRow(query, kind, id, s.currentTenantID()).Scan(&tenant)
	} else {
		err = s.reader().QueryRow(query, kind, id, s.currentTenantID()).Scan(&tenant)
	}
	if err == sql.ErrNoRows {
		return nil
	}
	return err
}

func (s *Store) Lookup(key string) (map[string]any, error) {
	var existing map[string]any
	err := s.retryBusy(func() error {
		var body string
		query, args := s.bindTenant(`SELECT result FROM idempotency WHERE key = ?`, []any{key}, "", true)
		err := s.reader().QueryRow(s.q(query), args...).Scan(&body)
		if err == sql.ErrNoRows {
			existing = nil
			return nil
		}
		if err != nil {
			return err
		}
		return json.Unmarshal([]byte(body), &existing)
	})
	return existing, err
}

// Remember stores result for key and returns nil, or returns the result that is
// already stored.
func (s *Store) Remember(key string, result map[string]any) (map[string]any, error) {
	var existing map[string]any
	err := s.Tx(func(tx *sql.Tx) error {
		var err error
		existing, err = s.RememberTx(tx, key, result)
		return err
	})
	return existing, err
}

// RememberTx is Remember inside a transaction. It returns the stored result when
// the key was used before, and nil when this call stored it.
func (s *Store) RememberTx(tx *sql.Tx, key string, result map[string]any) (map[string]any, error) {
	raw, err := canonical.JSON(result)
	if err != nil {
		return nil, err
	}
	res, err := tx.Exec(s.q(`INSERT INTO idempotency(key, result, created_at, tenant_id) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`),
		key, string(raw), clock.Format(time.Now().UTC()), s.currentTenantID())
	if err != nil {
		return nil, err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return nil, err
	}
	var body string
	query, args := s.bindTenant(`SELECT result FROM idempotency WHERE key = ?`, []any{key}, "", true)
	if err := tx.QueryRow(s.q(query), args...).Scan(&body); err != nil {
		return nil, err
	}
	var existing map[string]any
	err = json.Unmarshal([]byte(body), &existing)
	return existing, err
}

func (s *Store) StorePersonal(id, payload string) error {
	_, err := s.db.Exec(s.q(`INSERT INTO personal(id, payload, removed, tenant_id) VALUES (?, ?, 0, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET payload = excluded.payload, removed = 0`), id, payload, s.currentTenantID())
	return err
}

// HasPersonal reports whether this tenant holds a personal record with the id,
// including one whose payload was already removed.
func (s *Store) HasPersonal(id string) (bool, error) {
	var n int
	err := s.reader().QueryRow(s.q(`SELECT COUNT(*) FROM personal WHERE id = ? AND COALESCE(tenant_id, '') = ?`), id, s.currentTenantID()).Scan(&n)
	return n > 0, err
}

func (s *Store) DeletePersonal(id string) error {
	_, err := s.db.Exec(s.q(`UPDATE personal SET payload = NULL, removed = 1 WHERE id = ? AND tenant_id = ?`), id, s.currentTenantID())
	return err
}

func (s *Store) PersonalRemoved(id string) (bool, error) {
	var removed int
	err := s.reader().QueryRow(s.q(`SELECT removed FROM personal WHERE id = ? AND tenant_id = ?`), id, s.currentTenantID()).Scan(&removed)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return removed == 1, err
}

func (s *Store) GetMeta(key string) (string, error) {
	var value string
	found := false
	err := s.retryBusy(func() error {
		value = ""
		found = false
		scanErr := s.reader().QueryRow(s.q(`SELECT value FROM meta WHERE key = ?`), key).Scan(&value)
		if scanErr == sql.ErrNoRows {
			return nil
		}
		if scanErr != nil {
			return scanErr
		}
		found = true
		return nil
	})
	if err != nil {
		return "", err
	}
	if !found {
		return "", nil
	}
	if slices.Contains(sealedMeta, key) {
		opened, openErr := secrets.OpenAAD(value, metaAAD(key))
		if openErr != nil {
			return "", openErr
		}
		if opened != "" && secrets.MasterKey() != nil && value != "" && !secrets.IsSealed(value) {
			_ = s.SetMeta(key, opened)
		}
		return opened, nil
	}
	return value, nil
}

const streamSigningKey = "stream_signing_key"

// sealedMeta are the meta values that are encrypted when there is a master key.
var sealedMeta = []string{"auth_session_secret", streamSigningKey}

func metaAAD(key string) string { return "meta:" + key + ":value" }

// signingKey is shared by every tenant's view of one database.
type signingKey struct {
	mu  sync.Mutex
	key []byte
}

// StreamSigningKey returns the key that signs messages between agents, and makes
// one on first use.
func (s *Store) StreamSigningKey() ([]byte, error) {
	s.signing.mu.Lock()
	defer s.signing.mu.Unlock()
	if s.signing.key != nil {
		return s.signing.key, nil
	}
	stored, err := s.GetMeta(streamSigningKey)
	if err != nil {
		return nil, err
	}
	if stored == "" {
		fresh := make([]byte, 32)
		if _, err := rand.Read(fresh); err != nil {
			return nil, err
		}
		sealed, err := secrets.SealAAD(hex.EncodeToString(fresh), metaAAD(streamSigningKey))
		if err != nil {
			return nil, err
		}
		// Another process may have made one first. Then everybody uses that one.
		err = s.retryBusy(func() error {
			_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING`), streamSigningKey, sealed)
			return err
		})
		if err != nil {
			return nil, err
		}
		if stored, err = s.GetMeta(streamSigningKey); err != nil {
			return nil, err
		}
	}
	key, err := hex.DecodeString(stored)
	if err != nil || len(key) != 32 {
		return nil, fmt.Errorf("the stream signing key is damaged")
	}
	s.signing.key = key
	return key, nil
}

func (s *Store) SetMeta(key, value string) error {
	if slices.Contains(sealedMeta, key) {
		sealed, err := secrets.SealAAD(value, metaAAD(key))
		if err != nil {
			return err
		}
		value = sealed
	}
	_, err := s.db.Exec(s.q(`INSERT INTO meta(key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value`), key, value)
	return err
}

func (s *Store) PutCredential(actorID, tokenHash, createdAt string) error {
	_, err := s.db.Exec(s.q(`INSERT INTO credentials(actor_id, token_hash, created_at, tenant_id) VALUES (?, ?, ?, ?)
		ON CONFLICT(tenant_id, actor_id) DO UPDATE SET token_hash = excluded.token_hash, created_at = excluded.created_at`), actorID, tokenHash, createdAt, s.currentTenantID())
	return err
}

func (s *Store) ActorByTokenHash(tokenHash string) (string, error) {
	var actorID string
	query, args := s.bindTenant(`SELECT actor_id FROM credentials WHERE token_hash = ?`, []any{tokenHash}, "", true)
	err := s.reader().QueryRow(s.q(query), args...).Scan(&actorID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return actorID, err
}

func (s *Store) CredentialCount() (int, error) {
	var n int
	query, args := s.bindTenant(`SELECT COUNT(*) FROM credentials`, nil, "", false)
	err := s.reader().QueryRow(s.q(query), args...).Scan(&n)
	return n, err
}

func (s *Store) HasCredential(actorID string) (bool, error) {
	var n int
	query, args := s.bindTenant(`SELECT COUNT(*) FROM credentials WHERE actor_id = ?`, []any{actorID}, "", true)
	err := s.reader().QueryRow(s.q(query), args...).Scan(&n)
	return n > 0, err
}

func (s *Store) PutSession(id, actorID, tokenHash, expiresAt, createdAt string) error {
	return s.PutSessionAuth(SessionAuth{
		ID: id, ActorID: actorID, TokenHash: tokenHash, ExpiresAt: expiresAt, CreatedAt: createdAt,
		TenantID: s.currentTenantID(), FullAuthority: true,
	})
}

func (s *Store) GetSession(id string) (actorID, tokenHash, expiresAt string, err error) {
	query, args := s.bindTenant(`SELECT actor_id, token_hash, expires_at FROM sessions WHERE id = ?`, []any{id}, "", true)
	err = s.reader().QueryRow(s.q(query), args...).Scan(&actorID, &tokenHash, &expiresAt)
	if err == sql.ErrNoRows {
		return "", "", "", nil
	}
	return actorID, tokenHash, expiresAt, err
}

func (s *Store) DeleteSession(id string) error {
	query, args := s.bindTenant(`DELETE FROM sessions WHERE id = ?`, []any{id}, "", true)
	_, err := s.db.Exec(s.q(query), args...)
	return err
}
