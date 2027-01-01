package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Store) PutPin(pin model.DecisionPin) error {
	return s.Tx(func(tx *sql.Tx) error {
		return s.PutPinTx(tx, pin)
	})
}

func (s *Store) PutPinTx(tx *sql.Tx, pin model.DecisionPin) error {
	raw, err := canonical.JSON(pin.Value)
	if err != nil {
		return err
	}
	active := 0
	if pin.Active {
		active = 1
	}
	_, err = tx.Exec(s.q(`INSERT INTO decision_pins(id, domain_id, subject_id, field, value, reason, actor_id, created_at, released_at, released_by, active, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET
			value = excluded.value,
			reason = excluded.reason,
			released_at = excluded.released_at,
			released_by = excluded.released_by,
			active = excluded.active`),
		pin.ID, pin.DomainID, pin.SubjectID, pin.Field, string(raw), pin.Reason, pin.ActorID, pin.CreatedAt, emptyToNil(pin.ReleasedAt), emptyToNil(pin.ReleasedBy), active, s.currentTenantID())
	return err
}

func (s *Store) GetPin(id string) (*model.DecisionPin, error) {
	var pin model.DecisionPin
	var found bool
	err := s.retryBusy(func() error {
		query, args := s.bindTenant(`SELECT id, domain_id, subject_id, field, value, reason, actor_id, created_at, released_at, released_by, active FROM decision_pins WHERE id = ?`, []any{id}, "", true)
		got, err := s.scanPin(s.reader().QueryRow(s.q(query), args...))
		if err == sql.ErrNoRows {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		pin = got
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &pin, nil
}

func (s *Store) ActivePin(domainID, subjectID, field string) (*model.DecisionPin, error) {
	return s.activePinQuery(nil, domainID, subjectID, field)
}

func (s *Store) ActivePinTx(tx *sql.Tx, domainID, subjectID, field string) (*model.DecisionPin, error) {
	return s.activePinQuery(tx, domainID, subjectID, field)
}

func (s *Store) activePinQuery(tx *sql.Tx, domainID, subjectID, field string) (*model.DecisionPin, error) {
	query, args := s.bindTenant(`SELECT id, domain_id, subject_id, field, value, reason, actor_id, created_at, released_at, released_by, active
		FROM decision_pins WHERE domain_id = ? AND subject_id = ? AND field = ? AND active = 1`, []any{domainID, subjectID, field}, "", true)
	var row *sql.Row
	if tx != nil {
		row = tx.QueryRow(s.q(query), args...)
	} else {
		row = s.reader().QueryRow(s.q(query), args...)
	}
	pin, err := s.scanPin(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pin, nil
}

func (s *Store) ListPins(domainID string, activeOnly bool) ([]model.DecisionPin, error) {
	query := `SELECT id, domain_id, subject_id, field, value, reason, actor_id, created_at, released_at, released_by, active FROM decision_pins`
	args := []any{}
	switch {
	case domainID != "" && activeOnly:
		query += ` WHERE domain_id = ? AND active = 1`
		args = append(args, domainID)
	case domainID != "":
		query += ` WHERE domain_id = ?`
		args = append(args, domainID)
	case activeOnly:
		query += ` WHERE active = 1`
	}
	query, args = s.bindTenant(query, args, "", domainID != "" || activeOnly)
	query += ` ORDER BY created_at, id`
	var out []model.DecisionPin
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var pins []model.DecisionPin
		for rows.Next() {
			pin, err := s.scanPin(rows)
			if err != nil {
				return err
			}
			pins = append(pins, pin)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		out = pins
		return nil
	})
	if out == nil {
		out = []model.DecisionPin{}
	}
	return out, err
}

func (s *Store) ReleasePinTx(tx *sql.Tx, id, actorID, at string) error {
	query, args := s.bindTenant(`UPDATE decision_pins SET active = 0, released_at = ?, released_by = ? WHERE id = ? AND active = 1`, []any{at, actorID, id}, "", true)
	res, err := tx.Exec(s.q(query), args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("pin %s is not active", id)
	}
	return nil
}

type pinScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanPin(row pinScanner) (model.DecisionPin, error) {
	var pin model.DecisionPin
	var value string
	var releasedAt, releasedBy sql.NullString
	var active int
	if err := row.Scan(&pin.ID, &pin.DomainID, &pin.SubjectID, &pin.Field, &value, &pin.Reason, &pin.ActorID, &pin.CreatedAt, &releasedAt, &releasedBy, &active); err != nil {
		return pin, err
	}
	if err := json.Unmarshal([]byte(value), &pin.Value); err != nil {
		pin.Value = value
	}
	pin.ReleasedAt = releasedAt.String
	pin.ReleasedBy = releasedBy.String
	pin.Active = active == 1
	return pin, nil
}

func (s *Store) PutProposalSetTx(tx *sql.Tx, set model.ProposalSet) error {
	_, err := tx.Exec(s.q(`INSERT INTO proposal_sets(id, domain_id, title, state, manifest, created_at, decided_at, actor_id, comment, hold_reason, version, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET
			title = excluded.title,
			state = excluded.state,
			manifest = excluded.manifest,
			decided_at = excluded.decided_at,
			actor_id = excluded.actor_id,
			comment = excluded.comment,
			hold_reason = excluded.hold_reason,
			version = excluded.version`),
		set.ID, set.DomainID, set.Title, set.State, set.Manifest, set.CreatedAt, emptyToNil(set.DecidedAt), emptyToNil(set.ActorID), emptyToNil(set.Comment), emptyToNil(set.HoldReason), set.Version, s.currentTenantID())
	return err
}

func (s *Store) PutProposalSetMemberTx(tx *sql.Tx, setID, proposalID, caseID string, position int) error {
	_, err := tx.Exec(s.q(`INSERT INTO proposal_set_members(set_id, proposal_id, case_id, position, tenant_id) VALUES (?, ?, ?, ?, ?)`), setID, proposalID, caseID, position, s.currentTenantID())
	return err
}

func (s *Store) ReplaceProposalSetMemberTx(tx *sql.Tx, setID, oldProposalID, newProposalID, caseID string, position int) error {
	if oldProposalID != "" && oldProposalID != newProposalID {
		del, delArgs := s.bindTenant(`DELETE FROM proposal_set_members WHERE set_id = ? AND proposal_id = ?`, []any{setID, oldProposalID}, "", true)
		if _, err := tx.Exec(s.q(del), delArgs...); err != nil {
			return err
		}
	}
	return s.PutProposalSetMemberTx(tx, setID, newProposalID, caseID, position)
}

func (s *Store) GetProposalSet(id string) (*model.ProposalSet, error) {
	var set model.ProposalSet
	var found bool
	err := s.retryBusy(func() error {
		got, err := s.loadProposalSet(nil, id)
		if err == sql.ErrNoRows {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		set = got
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &set, nil
}

func (s *Store) GetProposalSetTx(tx *sql.Tx, id string) (*model.ProposalSet, error) {
	set, err := s.loadProposalSet(tx, id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &set, nil
}

func (s *Store) loadProposalSet(tx *sql.Tx, id string) (model.ProposalSet, error) {
	query, args := s.bindTenant(`SELECT id, domain_id, title, state, manifest, created_at, decided_at, actor_id, comment, hold_reason, version FROM proposal_sets WHERE id = ?`, []any{id}, "", true)
	var row *sql.Row
	if tx != nil {
		lock := query
		if s.dialect == Postgres {
			lock += ` FOR UPDATE`
		}
		row = tx.QueryRow(s.q(lock), args...)
	} else {
		row = s.reader().QueryRow(s.q(query), args...)
	}
	var set model.ProposalSet
	var decidedAt, actorID, comment, holdReason sql.NullString
	if err := row.Scan(&set.ID, &set.DomainID, &set.Title, &set.State, &set.Manifest, &set.CreatedAt, &decidedAt, &actorID, &comment, &holdReason, &set.Version); err != nil {
		return set, err
	}
	set.DecidedAt = decidedAt.String
	set.ActorID = actorID.String
	set.Comment = comment.String
	set.HoldReason = holdReason.String
	members, err := s.listSetMembers(tx, id)
	if err != nil {
		return set, err
	}
	for _, member := range members {
		set.ProposalIDs = append(set.ProposalIDs, member[0])
		set.CaseIDs = append(set.CaseIDs, member[1])
	}
	if set.ProposalIDs == nil {
		set.ProposalIDs = []string{}
	}
	if set.CaseIDs == nil {
		set.CaseIDs = []string{}
	}
	return set, nil
}

func (s *Store) listSetMembers(tx *sql.Tx, setID string) ([][2]string, error) {
	query, args := s.bindTenant(`SELECT proposal_id, case_id FROM proposal_set_members WHERE set_id = ?`, []any{setID}, "", true)
	query += ` ORDER BY position, proposal_id`
	var rows *sql.Rows
	var err error
	if tx != nil {
		rows, err = tx.Query(s.q(query), args...)
	} else {
		rows, err = s.reader().Query(s.q(query), args...)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out [][2]string
	for rows.Next() {
		var proposalID, caseID string
		if err := rows.Scan(&proposalID, &caseID); err != nil {
			return nil, err
		}
		out = append(out, [2]string{proposalID, caseID})
	}
	return out, rows.Err()
}

func (s *Store) ListProposalSets(domainID string) ([]model.ProposalSet, error) {
	query := `SELECT id FROM proposal_sets`
	args := []any{}
	if domainID != "" {
		query += ` WHERE domain_id = ?`
		args = append(args, domainID)
	}
	query, args = s.bindTenant(query, args, "", domainID != "")
	query += ` ORDER BY created_at, id`
	var ids []string
	err := s.retryBusy(func() error {
		rows, err := s.reader().Query(s.q(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		var got []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			got = append(got, id)
		}
		ids = got
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	out := make([]model.ProposalSet, 0, len(ids))
	for _, id := range ids {
		set, err := s.GetProposalSet(id)
		if err != nil {
			return nil, err
		}
		if set != nil {
			out = append(out, *set)
		}
	}
	return out, nil
}

func (s *Store) SetIDForProposal(proposalID string) (string, error) {
	var setID string
	err := s.retryBusy(func() error {
		query, args := s.bindTenant(`SELECT set_id FROM proposal_set_members WHERE proposal_id = ?`, []any{proposalID}, "", true)
		err := s.reader().QueryRow(s.q(query), args...).Scan(&setID)
		if err == sql.ErrNoRows {
			setID = ""
			return nil
		}
		return err
	})
	return setID, err
}

func (s *Store) SetIDForProposalTx(tx *sql.Tx, proposalID string) (string, error) {
	var setID string
	query, args := s.bindTenant(`SELECT set_id FROM proposal_set_members WHERE proposal_id = ?`, []any{proposalID}, "", true)
	err := tx.QueryRow(s.q(query), args...).Scan(&setID)
	if err == sql.ErrNoRows {
		return "", nil
	}
	return setID, err
}

func (s *Store) PutBulkPreview(preview model.BulkPreview) error {
	raw, err := canonical.JSON(preview)
	if err != nil {
		return err
	}
	used := 0
	if preview.Used {
		used = 1
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO bulk_previews(id, actor_id, content_hash, body, created_at, used, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET body = excluded.body, used = excluded.used, content_hash = excluded.content_hash`),
			preview.ID, preview.ActorID, preview.ContentHash, string(raw), preview.CreatedAt, used, s.currentTenantID())
		return err
	})
}

func (s *Store) GetBulkPreview(id string) (*model.BulkPreview, error) {
	var preview model.BulkPreview
	var found bool
	err := s.retryBusy(func() error {
		var body string
		var used int
		query, args := s.bindTenant(`SELECT body, used FROM bulk_previews WHERE id = ?`, []any{id}, "", true)
		err := s.reader().QueryRow(s.q(query), args...).Scan(&body, &used)
		if err == sql.ErrNoRows {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(body), &preview); err != nil {
			return err
		}
		preview.Used = used == 1
		found = true
		return nil
	})
	if err != nil || !found {
		return nil, err
	}
	return &preview, nil
}

func (s *Store) MarkBulkPreviewUsedTx(tx *sql.Tx, id string) error {
	query, args := s.bindTenant(`UPDATE bulk_previews SET used = 1 WHERE id = ? AND used = 0`, []any{id}, "", true)
	res, err := tx.Exec(s.q(query), args...)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("bulk preview %s was already used", id)
	}
	var body string
	bodyQuery, bodyArgs := s.bindTenant(`SELECT body FROM bulk_previews WHERE id = ?`, []any{id}, "", true)
	if err := tx.QueryRow(s.q(bodyQuery), bodyArgs...).Scan(&body); err != nil {
		return err
	}
	var preview model.BulkPreview
	if err := json.Unmarshal([]byte(body), &preview); err != nil {
		return err
	}
	preview.Used = true
	raw, err := canonical.JSON(preview)
	if err != nil {
		return err
	}
	upd, updArgs := s.bindTenant(`UPDATE bulk_previews SET body = ? WHERE id = ?`, []any{string(raw), id}, "", true)
	_, err = tx.Exec(s.q(upd), updArgs...)
	return err
}

func emptyToNil(value string) any {
	if value == "" {
		return nil
	}
	return value
}
