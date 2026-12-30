package store

import (
	"database/sql"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/secrets"
)

// ConnectorSecret is one sealed connector credential.
type ConnectorSecret struct {
	Kind       string
	Name       string
	Field      string
	Ciphertext string
	UpdatedAt  string
}

func connectorAAD(kind, name, field string) string {
	return "connector_secrets:" + kind + ":" + name + ":" + field
}

// PutConnectorSecret seals and stores a connector credential. Plaintext is never persisted.
func (s *Store) PutConnectorSecret(kind, name, field, plain string) error {
	if plain == "" {
		return s.DeleteConnectorSecret(kind, name, field)
	}
	sealed, err := secrets.SealRequired(plain, connectorAAD(kind, name, field))
	if err != nil {
		return err
	}
	now := clock.Format(time.Now().UTC())
	_, err = s.db.Exec(s.q(`INSERT INTO connector_secrets(tenant_id, kind, name, field, ciphertext, updated_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, kind, name, field) DO UPDATE SET ciphertext = excluded.ciphertext, updated_at = excluded.updated_at`),
		s.currentTenantID(), kind, name, field, sealed, now)
	return err
}

// GetConnectorSecret opens a sealed connector credential.
func (s *Store) GetConnectorSecret(kind, name, field string) (string, error) {
	var stored string
	err := s.reader().QueryRow(s.q(`SELECT ciphertext FROM connector_secrets WHERE tenant_id = ? AND kind = ? AND name = ? AND field = ?`),
		s.currentTenantID(), kind, name, field).Scan(&stored)
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if stored != "" && !secrets.IsSealed(stored) {
		return "", fmt.Errorf("connector secret %s/%s/%s is not sealed", kind, name, field)
	}
	return secrets.OpenAAD(stored, connectorAAD(kind, name, field))
}

// DeleteConnectorSecret removes one sealed credential.
func (s *Store) DeleteConnectorSecret(kind, name, field string) error {
	_, err := s.db.Exec(s.q(`DELETE FROM connector_secrets WHERE tenant_id = ? AND kind = ? AND name = ? AND field = ?`),
		s.currentTenantID(), kind, name, field)
	return err
}

// ListConnectorSecrets returns sealed rows for rotation.
func (s *Store) ListConnectorSecrets() ([]ConnectorSecret, error) {
	rows, err := s.reader().Query(s.q(`SELECT kind, name, field, ciphertext, updated_at FROM connector_secrets WHERE tenant_id = ?`), s.currentTenantID())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ConnectorSecret
	for rows.Next() {
		var item ConnectorSecret
		if err := rows.Scan(&item.Kind, &item.Name, &item.Field, &item.Ciphertext, &item.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *Store) rotateConnectorSecrets() (int, error) {
	rows, err := s.db.Query(`SELECT tenant_id, kind, name, field, ciphertext FROM connector_secrets`)
	if err != nil {
		if isMissingTable(err) {
			return 0, nil
		}
		return 0, err
	}
	type row struct{ tenant, kind, name, field, cipher string }
	var items []row
	for rows.Next() {
		var item row
		if err := rows.Scan(&item.tenant, &item.kind, &item.name, &item.field, &item.cipher); err != nil {
			_ = rows.Close()
			return 0, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	_ = rows.Close()
	n := 0
	for _, item := range items {
		rotated, err := secrets.RotateAAD(item.cipher, connectorAAD(item.kind, item.name, item.field))
		if err != nil {
			return n, err
		}
		if _, err := s.db.Exec(s.q(`UPDATE connector_secrets SET ciphertext = ?, updated_at = ? WHERE tenant_id = ? AND kind = ? AND name = ? AND field = ?`),
			rotated, clock.Format(time.Now().UTC()), item.tenant, item.kind, item.name, item.field); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
