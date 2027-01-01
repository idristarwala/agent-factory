package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Store) PutCaseImage(img model.ImageEvidence, proposalID, createdAt string) error {
	raw, err := canonical.JSON(img)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO case_images(id, case_id, proposal_id, body, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET proposal_id = excluded.proposal_id, body = excluded.body`),
			img.ID, img.CaseID, emptyToNil(proposalID), string(raw), createdAt, s.currentTenantID())
		return err
	})
}

func (s *Store) PutCaseImageTx(tx *sql.Tx, img model.ImageEvidence, proposalID, createdAt string) error {
	raw, err := canonical.JSON(img)
	if err != nil {
		return err
	}
	_, err = tx.Exec(s.q(`INSERT INTO case_images(id, case_id, proposal_id, body, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET proposal_id = excluded.proposal_id, body = excluded.body`),
		img.ID, img.CaseID, emptyToNil(proposalID), string(raw), createdAt, s.currentTenantID())
	return err
}

func (s *Store) ListCaseImages(caseID string) ([]model.ImageEvidence, error) {
	query, args := s.bindTenant(`SELECT body FROM case_images WHERE case_id = ?`, []any{caseID}, "", true)
	query += ` ORDER BY id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.ImageEvidence{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var img model.ImageEvidence
		if err := json.Unmarshal([]byte(body), &img); err != nil {
			return nil, err
		}
		out = append(out, img)
	}
	return out, rows.Err()
}

func (s *Store) BindImagesToProposal(caseID, proposalID string) error {
	return s.retryBusy(func() error {
		query, args := s.bindTenant(`UPDATE case_images SET proposal_id = ? WHERE case_id = ?`, []any{proposalID, caseID}, "", true)
		_, err := s.db.Exec(s.q(query), args...)
		return err
	})
}

func (s *Store) PutLineageEdge(edge model.LineageEdge) (model.LineageEdge, bool, error) {
	res, err := s.db.Exec(s.q(`INSERT INTO lineage_edges(id, root_case_id, parent_case_id, parent_proposal_id, child_case_id, link_id, from_domain_id, to_domain_id, hop_depth, trigger, shadow, created_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, parent_case_id, link_id) DO NOTHING`),
		edge.ID, edge.RootCaseID, edge.ParentCaseID, emptyToNil(edge.ParentProposalID), edge.ChildCaseID, edge.LinkID,
		edge.FromDomainID, edge.ToDomainID, edge.HopDepth, edge.Trigger, boolToInt(edge.Shadow), edge.CreatedAt, s.currentTenantID())
	if err != nil {
		if existing, getErr := s.LineageEdgeByParentLink(edge.ParentCaseID, edge.LinkID); getErr == nil && existing != nil {
			return *existing, false, nil
		}
		return edge, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		existing, getErr := s.LineageEdgeByParentLink(edge.ParentCaseID, edge.LinkID)
		if getErr != nil {
			return edge, false, getErr
		}
		if existing != nil {
			return *existing, false, nil
		}
	}
	return edge, true, nil
}

func (s *Store) LineageEdgeByParentLink(parentCaseID, linkID string) (*model.LineageEdge, error) {
	query, args := s.bindTenant(`SELECT id, root_case_id, parent_case_id, parent_proposal_id, child_case_id, link_id, from_domain_id, to_domain_id, hop_depth, trigger, shadow, created_at
		FROM lineage_edges WHERE parent_case_id = ? AND link_id = ?`, []any{parentCaseID, linkID}, "", true)
	row := s.reader().QueryRow(s.q(query), args...)
	edge, err := scanLineage(row)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return edge, err
}

func (s *Store) ListLineageByRoot(rootCaseID string) ([]model.LineageEdge, error) {
	query, args := s.bindTenant(`SELECT id, root_case_id, parent_case_id, parent_proposal_id, child_case_id, link_id, from_domain_id, to_domain_id, hop_depth, trigger, shadow, created_at
		FROM lineage_edges WHERE root_case_id = ?`, []any{rootCaseID}, "", true)
	query += ` ORDER BY hop_depth, created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLineageRows(rows)
}

func (s *Store) ListLineageByCase(caseID string) ([]model.LineageEdge, error) {
	query := `SELECT id, root_case_id, parent_case_id, parent_proposal_id, child_case_id, link_id, from_domain_id, to_domain_id, hop_depth, trigger, shadow, created_at
		FROM lineage_edges WHERE (parent_case_id = ? OR child_case_id = ? OR root_case_id = ?)`
	args := []any{caseID, caseID, caseID}
	query, args = s.bindTenant(query, args, "", true)
	query += ` ORDER BY hop_depth, created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanLineageRows(rows)
}

func (s *Store) PutAddon(addon model.InstalledAddon) error {
	raw, err := canonical.JSON(addon)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO addons(id, name, version, checksum, body, reviewed, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, id) DO UPDATE SET checksum = excluded.checksum, body = excluded.body, reviewed = excluded.reviewed`),
			addon.ID, addon.Name, addon.Version, addon.Checksum, string(raw), boolToInt(addon.Reviewed), addon.InstalledAt, s.currentTenantID())
		return err
	})
}

func (s *Store) GetAddon(name, version string) (*model.InstalledAddon, error) {
	var body string
	query, args := s.bindTenant(`SELECT body FROM addons WHERE name = ? AND version = ?`, []any{name, version}, "", true)
	err := s.reader().QueryRow(s.q(query), args...).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var addon model.InstalledAddon
	if err := json.Unmarshal([]byte(body), &addon); err != nil {
		return nil, err
	}
	return &addon, nil
}

func (s *Store) ListAddons() ([]model.InstalledAddon, error) {
	query, args := s.bindTenant(`SELECT body FROM addons`, nil, "", false)
	query += ` ORDER BY name, version`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.InstalledAddon{}
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var addon model.InstalledAddon
		if err := json.Unmarshal([]byte(body), &addon); err != nil {
			return nil, err
		}
		out = append(out, addon)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAddon(name, version string) error {
	return s.retryBusy(func() error {
		query, args := s.bindTenant(`DELETE FROM addons WHERE name = ? AND version = ?`, []any{name, version}, "", true)
		_, err := s.db.Exec(s.q(query), args...)
		return err
	})
}

func (s *Store) PutAddonPin(pin model.AddonPin) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO addon_pins(id, domain_id, addon_name, version, pinned_by, pinned_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(tenant_id, domain_id, addon_name) DO UPDATE SET version = excluded.version, pinned_by = excluded.pinned_by, pinned_at = excluded.pinned_at, id = excluded.id`),
			pin.ID, pin.DomainID, pin.AddonName, pin.Version, emptyToNil(pin.PinnedBy), pin.PinnedAt, s.currentTenantID())
		return err
	})
}

func (s *Store) ListAddonPins(domainID string) ([]model.AddonPin, error) {
	query := `SELECT id, domain_id, addon_name, version, pinned_by, pinned_at FROM addon_pins`
	args := []any{}
	if domainID != "" {
		query += ` WHERE domain_id = ?`
		args = append(args, domainID)
	}
	query, args = s.bindTenant(query, args, "", domainID != "")
	query += ` ORDER BY domain_id, addon_name`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.AddonPin{}
	for rows.Next() {
		var pin model.AddonPin
		var pinnedBy sql.NullString
		if err := rows.Scan(&pin.ID, &pin.DomainID, &pin.AddonName, &pin.Version, &pinnedBy, &pin.PinnedAt); err != nil {
			return nil, err
		}
		pin.PinnedBy = pinnedBy.String
		out = append(out, pin)
	}
	return out, rows.Err()
}

func (s *Store) DeleteAddonPin(domainID, name string) error {
	return s.retryBusy(func() error {
		query, args := s.bindTenant(`DELETE FROM addon_pins WHERE domain_id = ? AND addon_name = ?`, []any{domainID, name}, "", true)
		_, err := s.db.Exec(s.q(query), args...)
		return err
	})
}

func (s *Store) AddonPinCount(name, version string) (int, error) {
	var n int
	query, args := s.bindTenant(`SELECT COUNT(*) FROM addon_pins WHERE addon_name = ? AND version = ?`, []any{name, version}, "", true)
	err := s.reader().QueryRow(s.q(query), args...).Scan(&n)
	return n, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanLineage(row rowScanner) (*model.LineageEdge, error) {
	var edge model.LineageEdge
	var parentProposal sql.NullString
	var shadow int
	if err := row.Scan(&edge.ID, &edge.RootCaseID, &edge.ParentCaseID, &parentProposal, &edge.ChildCaseID, &edge.LinkID,
		&edge.FromDomainID, &edge.ToDomainID, &edge.HopDepth, &edge.Trigger, &shadow, &edge.CreatedAt); err != nil {
		return nil, err
	}
	edge.ParentProposalID = parentProposal.String
	edge.Shadow = shadow != 0
	return &edge, nil
}

func scanLineageRows(rows *sql.Rows) ([]model.LineageEdge, error) {
	out := []model.LineageEdge{}
	for rows.Next() {
		edge, err := scanLineage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *edge)
	}
	return out, rows.Err()
}

func boolToInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Store) requireV090() error {
	if s == nil || s.db == nil {
		return fmt.Errorf("store is closed")
	}
	return nil
}
