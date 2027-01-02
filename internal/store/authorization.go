package store

import (
	"database/sql"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

// UpdateAuthorization changes an authorization as it is now, in one transaction.
// Saving a copy that was read earlier could clear "used", so the same approval
// could send twice. change may write related records with the same transaction.
func (s *Store) UpdateAuthorization(authID string, change func(tx *sql.Tx, auth *model.Authorization) error) (model.Authorization, error) {
	var out model.Authorization
	err := s.Tx(func(tx *sql.Tx) error {
		raw, err := s.GetTxForUpdate(tx, "authorization", authID)
		if err != nil {
			return err
		}
		if raw == nil {
			return fmt.Errorf("no authorization")
		}
		auth, err := Decode[model.Authorization](raw)
		if err != nil {
			return err
		}
		if err := change(tx, &auth); err != nil {
			return err
		}
		if err := s.PutTx(tx, "authorization", auth.ID, auth); err != nil {
			return err
		}
		out = auth
		return nil
	})
	return out, err
}

// InterruptAction marks an action unknown after a restart, if it is still marked
// as being sent. The process that sent it may have recorded the result since.
func (s *Store) InterruptAction(actionID string, receipt model.Receipt) error {
	return s.Tx(func(tx *sql.Tx) error {
		raw, err := s.GetTxForUpdate(tx, "action", actionID)
		if err != nil || raw == nil {
			return err
		}
		action, err := Decode[model.Action](raw)
		if err != nil || action.State != model.ActionSent {
			return err
		}
		action.State = model.ActionUnknown
		if err := s.PutTx(tx, "action", action.ID, action); err != nil {
			return err
		}
		return s.PutTx(tx, "receipt", receipt.ID, receipt)
	})
}

// PutInForce stores a new configuration and points the domain at it: both, or
// neither. ActivateConfiguration does the same together with a lesson.
func (s *Store) PutInForce(domain model.Domain, config model.Configuration) error {
	if domain.CurrentConfigurationID != config.ID {
		return fmt.Errorf("domain %s does not point at configuration %s", domain.ID, config.ID)
	}
	return s.Tx(func(tx *sql.Tx) error { return s.putInForceTx(tx, domain, config) })
}

// putInForceTx refuses a configuration that was built from one that is no longer
// in force. Saving it would silently drop what another process activated since.
func (s *Store) putInForceTx(tx *sql.Tx, domain model.Domain, config model.Configuration) error {
	if config.ParentID != "" {
		raw, err := s.GetTxForUpdate(tx, "domain", domain.ID)
		if err != nil {
			return err
		}
		if now, _ := raw["current_configuration_id"].(string); now != "" && now != config.ParentID {
			return errs.NewConflict("the configuration in force changed at the same time; try again")
		}
	}
	if err := s.PutTx(tx, "configuration", config.ID, config); err != nil {
		return err
	}
	return s.PutTx(tx, "domain", domain.ID, domain)
}
