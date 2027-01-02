package store

import (
	"bytes"
	"database/sql"
	"encoding/json"

	"github.com/idristarwala/agent-factory/internal/canonical"
)

// applySchemaV29 removes webhook secrets that older versions wrote into domain
// records, for every tenant. Loading a domain always copied them to
// inbound_triggers, where signatures are checked, so nothing is lost. There is
// no way down, because putting plaintext secrets back would serve nobody.
func (s *Store) applySchemaV29() error {
	// The migration lock already holds the SQLite write lock that Tx takes.
	return s.retryBusy(func() error {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if err := s.removeTriggerSecretsTx(tx); err != nil {
			_ = tx.Rollback()
			return err
		}
		return tx.Commit()
	})
}

func (s *Store) removeTriggerSecretsTx(tx *sql.Tx) error {
	type record struct{ tenant, id, body string }
	rows, err := tx.Query(s.q(`SELECT tenant_id, id, body FROM records WHERE kind = ?`), "domain")
	if err != nil {
		return err
	}
	defer rows.Close()
	var changed []record
	for rows.Next() {
		var item record
		if err := rows.Scan(&item.tenant, &item.id, &item.body); err != nil {
			return err
		}
		clean, found, err := withoutTriggerSecrets(item.body)
		if err != nil {
			return err
		}
		if found {
			item.body = clean
			changed = append(changed, item)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	_ = rows.Close()
	for _, item := range changed {
		if _, err := tx.Exec(s.q(`UPDATE records SET body = ? WHERE tenant_id = ? AND kind = ? AND id = ?`),
			item.body, item.tenant, "domain", item.id); err != nil {
			return err
		}
	}
	return nil
}

func withoutTriggerSecrets(raw string) (string, bool, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var body map[string]any
	if err := dec.Decode(&body); err != nil {
		return "", false, err
	}
	triggers, _ := body["triggers"].([]any)
	found := false
	for _, item := range triggers {
		trigger, _ := item.(map[string]any)
		secret, has := trigger["secret"]
		if !has {
			continue
		}
		delete(trigger, "secret")
		if text, _ := secret.(string); text != "" {
			trigger["has_secret"] = true
		}
		found = true
	}
	if !found {
		return "", false, nil
	}
	clean, err := canonical.JSON(body)
	return string(clean), true, err
}
