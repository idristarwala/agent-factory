package writes

import (
	"database/sql"

	"internal/model"
)

type store struct{ db *sql.DB }

func (store) Save(kind, id string, body any) error              { return nil }
func (store) PutTx(tx *sql.Tx, kind, id string, body any) error { return nil }
func (store) Tx(fn func(tx *sql.Tx) error) error                { return fn(nil) }

func bad(s store, action model.Action, d model.Domain) {
	_ = s.Save("authorization", "a", nil)                                 // want `a single-use authorization is saved outside a transaction`
	_ = s.Save("decision", "a", nil)                                      // want `a decision is saved outside a transaction`
	_, _ = s.db.Exec(`UPDATE budget SET reserved = reserved + 1`)         // want `budget is written outside a transaction`
	_, _ = s.db.Exec("INSERT INTO decisions_by_proposal(a) VALUES ('b')") // want `decisions_by_proposal is written outside a transaction`
	action.State = model.ActionSent                                       // want `marked as sent outside a transaction`
	_ = s.Save("action", "a", model.Action{State: model.ActionSent})      // want `marked as sent outside a transaction`
}

func badActivation(s store, d model.Domain) {
	d.CurrentConfigurationID = "c2"
	_ = s.Save("domain", d.ID, d)          // want `a configuration is put in force outside a transaction`
	_ = s.Save("configuration", "c2", nil) // want `a configuration in force is saved outside a transaction`
}

func goodSaves(s store, d model.Domain) {
	_ = s.Save("domain", d.ID, d)
	_ = s.Save("case", "c", nil)
}

func good(s store, action model.Action, d model.Domain) error {
	action.State = model.ActionConfirmed
	return s.Tx(func(tx *sql.Tx) error {
		d.CurrentConfigurationID = "c2"
		action.State = model.ActionSent
		if _, err := tx.Exec(`UPDATE budget SET reserved = reserved + 1`); err != nil {
			return err
		}
		if err := s.PutTx(tx, "authorization", "a", nil); err != nil {
			return err
		}
		return s.PutTx(tx, "configuration", "c2", nil)
	})
}
