package store

import (
	"database/sql"
	"encoding/json"
)

// ListTx reads tenant-scoped records of one kind inside an existing transaction.
// Callers needing serialization on PostgreSQL should lock a tenant coordination
// row with LockTenantKeyTx before calling ListTx.
func (s *Store) ListTx(tx *sql.Tx, kind string, limit, offset int) ([]map[string]any, error) {
	query, args := s.bindTenant(`SELECT body FROM records WHERE kind = ?`, []any{kind}, "", true)
	query += ` ORDER BY id`
	if limit > 0 {
		query += ` LIMIT ?`
		args = append(args, limit)
	}
	if offset > 0 {
		query += ` OFFSET ?`
		args = append(args, offset)
	}
	rows, err := tx.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []map[string]any
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var item map[string]any
		if err := json.Unmarshal([]byte(body), &item); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// LockTenantKeyTx acquires a per-tenant row lock inside tx on PostgreSQL
// (using INSERT ... ON CONFLICT DO NOTHING followed by SELECT ... FOR UPDATE).
// On SQLite, Store.Tx already serializes writers via the store mutex.
func (s *Store) LockTenantKeyTx(tx *sql.Tx, kind, id string) error {
	if s.dialect != Postgres {
		return nil
	}
	if _, err := tx.Exec(
		s.q(`INSERT INTO records(kind, id, body, tenant_id) VALUES (?, ?, '{}', ?) ON CONFLICT(tenant_id, kind, id) DO NOTHING`),
		kind, s.recordKey(id), s.currentTenantID(),
	); err != nil {
		return err
	}
	_, err := s.GetTxForUpdate(tx, kind, id)
	return err
}
