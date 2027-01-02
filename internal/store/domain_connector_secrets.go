package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

type connectorValue struct{ kind, name, field, plain string }

// domainConnectorValues lists the credentials a domain carries in memory.
func domainConnectorValues(d *model.Domain) []connectorValue {
	var out []connectorValue
	add := func(kind, name, field, plain string) {
		if strings.TrimSpace(plain) != "" {
			out = append(out, connectorValue{kind, name, field, plain})
		}
	}
	for _, item := range d.ActionTargets {
		add("action_target", item.Name, "token", item.Token)
		for key, value := range item.Headers {
			add("action_target", item.Name, "header:"+key, value)
		}
	}
	for _, item := range d.MCP {
		for key, value := range item.Headers {
			add("mcp_header", d.ID+"/"+item.Name, "header:"+key, value)
		}
	}
	return out
}

// VaultDomainSecrets seals the connector credentials of d and clears them from
// it. Every write of a domain record goes through here.
func (s *Store) VaultDomainSecrets(d *model.Domain) error {
	for _, item := range domainConnectorValues(d) {
		if err := s.PutConnectorSecret(item.kind, item.name, item.field, item.plain); err != nil {
			return err
		}
	}
	for i := range d.ActionTargets {
		d.ActionTargets[i].Token = ""
		d.ActionTargets[i].Headers = nil
	}
	for i := range d.MCP {
		d.MCP[i].Headers = nil
	}
	return nil
}

// vaultStoredDomainSecrets seals credentials that older versions left in domain
// records, for every tenant. It runs at every start, because it needs the
// encryption key and a migration would not wait for one.
func (s *Store) vaultStoredDomainSecrets() error {
	rows, err := s.db.Query(s.q(`SELECT tenant_id, id, body FROM records WHERE kind = ?
		AND (CAST(body AS TEXT) LIKE '%"token":%' OR CAST(body AS TEXT) LIKE '%"headers":%')`), "domain")
	if err != nil {
		return err
	}
	type record struct{ tenant, id, body string }
	var found []record
	for rows.Next() {
		var item record
		if err := rows.Scan(&item.tenant, &item.id, &item.body); err != nil {
			_ = rows.Close()
			return err
		}
		found = append(found, item)
	}
	err = rows.Err()
	_ = rows.Close()
	if err != nil {
		return err
	}
	for _, item := range found {
		var d model.Domain
		if json.Unmarshal([]byte(item.body), &d) != nil {
			continue
		}
		values := domainConnectorValues(&d)
		if len(values) == 0 {
			continue
		}
		view := s.For(WithTenant(context.Background(), item.tenant))
		if err := view.vaultMissing(values); err != nil {
			slog.Warn("a domain record holds connector credentials that could not be encrypted", "domain_id", d.ID, "err", err)
			continue
		}
		clean, err := withoutConnectorSecrets(item.body)
		if err != nil {
			return err
		}
		if err := s.replaceRecordBody(item.tenant, "domain", item.id, item.body, clean); err != nil {
			return err
		}
	}
	return nil
}

// vaultMissing keeps a credential that is already sealed. It is never older than
// the copy in the record.
func (s *Store) vaultMissing(values []connectorValue) error {
	for _, item := range values {
		sealed, err := s.GetConnectorSecret(item.kind, item.name, item.field)
		if err != nil {
			return err
		}
		if sealed != "" {
			continue
		}
		if err := s.PutConnectorSecret(item.kind, item.name, item.field, item.plain); err != nil {
			return err
		}
	}
	return nil
}

// replaceRecordBody leaves the record alone when it changed since it was read.
func (s *Store) replaceRecordBody(tenant, kind, id, old, body string) error {
	return s.Tx(func(tx *sql.Tx) error {
		query := `SELECT body FROM records WHERE tenant_id = ? AND kind = ? AND id = ?`
		if s.dialect == Postgres {
			query += ` FOR UPDATE`
		}
		var now string
		if err := tx.QueryRow(s.q(query), tenant, kind, id).Scan(&now); err == sql.ErrNoRows {
			return nil
		} else if err != nil {
			return err
		}
		if now != old {
			return nil
		}
		_, err := tx.Exec(s.q(`UPDATE records SET body = ? WHERE tenant_id = ? AND kind = ? AND id = ?`), body, tenant, kind, id)
		return err
	})
}

func withoutConnectorSecrets(raw string) (string, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		return "", err
	}
	for _, list := range []string{"action_targets", "mcp"} {
		items, _ := body[list].([]any)
		for _, item := range items {
			if entry, _ := item.(map[string]any); entry != nil {
				delete(entry, "token")
				delete(entry, "headers")
			}
		}
	}
	clean, err := canonical.JSON(body)
	return string(clean), err
}
