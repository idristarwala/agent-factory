package store

import (
	"database/sql"
	"encoding/json"
)

// APIToken is one named, scoped, hashed credential.
type APIToken struct {
	ID         string
	ActorID    string
	Name       string
	TokenHash  string
	Scopes     []string
	ExpiresAt  string
	RevokedAt  string
	CreatedAt  string
	LastUsedAt string
	TenantID   string
}

// SessionRow is one stored browser session.
type SessionRow struct {
	ID        string
	ActorID   string
	ExpiresAt string
	CreatedAt string
}

// ReviewClaim is one reviewer lease on a waiting case.
type ReviewClaim struct {
	CaseID       string
	ClaimedBy    string
	ClaimedUntil string
	ClaimedAt    string
	SessionID    string
	RenewedAt    string
}

// ForceOverride is a pending two-person force override.
type ForceOverride struct {
	ID              string
	Kind            string
	SubjectID       string
	DomainID        string
	ActorID         string
	SessionID       string
	Signature       string
	Reason          string
	Payload         string
	Status          string
	SecondActorID   string
	SecondSessionID string
	SecondSignature string
	CreatedAt       string
	SettledAt       string
}

func (s *Store) PutAPIToken(tok APIToken) error {
	scopes, err := json.Marshal(tok.Scopes)
	if err != nil {
		return err
	}
	tenant := tok.TenantID
	if tenant == "" {
		tenant = s.currentTenantID()
	}
	_, err = s.db.Exec(s.q(`INSERT INTO api_tokens(id, actor_id, name, token_hash, scopes, expires_at, revoked_at, created_at, last_used_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET actor_id = excluded.actor_id, name = excluded.name, token_hash = excluded.token_hash,
		scopes = excluded.scopes, expires_at = excluded.expires_at, revoked_at = excluded.revoked_at, last_used_at = excluded.last_used_at`),
		tok.ID, tok.ActorID, tok.Name, tok.TokenHash, string(scopes), nullIfEmpty(tok.ExpiresAt), nullIfEmpty(tok.RevokedAt), tok.CreatedAt, nullIfEmpty(tok.LastUsedAt), tenant)
	return err
}

func (s *Store) APITokenByHash(tokenHash string) (*APIToken, error) {
	// Login looks up a token before the request tenant is bound, so this read
	// stays global. Token hashes are unique enough that a collision across
	// tenants is not a practical isolation path; later reads use GetAPIToken.
	row := s.reader().QueryRow(s.q(`SELECT id, actor_id, name, token_hash, scopes, expires_at, revoked_at, created_at, last_used_at, tenant_id FROM api_tokens WHERE token_hash = ?`), tokenHash)
	return scanAPIToken(row)
}

func (s *Store) GetAPIToken(id string) (*APIToken, error) {
	query, args := s.bindTenant(`SELECT id, actor_id, name, token_hash, scopes, expires_at, revoked_at, created_at, last_used_at, tenant_id FROM api_tokens WHERE id = ?`, []any{id}, "", true)
	row := s.reader().QueryRow(s.q(query), args...)
	return scanAPIToken(row)
}

func (s *Store) ListAPITokens(actorID string) ([]APIToken, error) {
	query := `SELECT id, actor_id, name, token_hash, scopes, expires_at, revoked_at, created_at, last_used_at, tenant_id FROM api_tokens`
	args := []any{}
	if actorID != "" {
		query += ` WHERE actor_id = ?`
		args = append(args, actorID)
	}
	query, args = s.bindTenant(query, args, "", actorID != "")
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []APIToken
	for rows.Next() {
		tok, err := scanAPIToken(rows)
		if err != nil {
			return nil, err
		}
		if tok != nil {
			out = append(out, *tok)
		}
	}
	return out, rows.Err()
}

func (s *Store) TouchAPIToken(id, lastUsedAt string) error {
	query, args := s.bindTenant(`UPDATE api_tokens SET last_used_at = ? WHERE id = ?`, []any{lastUsedAt, id}, "", true)
	_, err := s.db.Exec(s.q(query), args...)
	return err
}

func (s *Store) ListSessions(actorID string) ([]SessionRow, error) {
	query := `SELECT id, actor_id, expires_at, created_at FROM sessions`
	args := []any{}
	if actorID != "" {
		query += ` WHERE actor_id = ?`
		args = append(args, actorID)
	}
	query, args = s.bindTenant(query, args, "", actorID != "")
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []SessionRow
	for rows.Next() {
		var row SessionRow
		if err := rows.Scan(&row.ID, &row.ActorID, &row.ExpiresAt, &row.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

func (s *Store) PutReviewClaim(claim ReviewClaim) error {
	_, err := s.db.Exec(s.q(`INSERT INTO review_claims(case_id, claimed_by, claimed_until, claimed_at, session_id, renewed_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, case_id) DO UPDATE SET claimed_by = excluded.claimed_by, claimed_until = excluded.claimed_until,
		claimed_at = excluded.claimed_at, session_id = excluded.session_id, renewed_at = excluded.renewed_at`),
		claim.CaseID, claim.ClaimedBy, claim.ClaimedUntil, claim.ClaimedAt, nullIfEmpty(claim.SessionID), nullIfEmpty(claim.RenewedAt), s.currentTenantID())
	return err
}

func (s *Store) GetReviewClaim(caseID string) (*ReviewClaim, error) {
	var claim ReviewClaim
	var sessionID, renewedAt sql.NullString
	query, args := s.bindTenant(`SELECT case_id, claimed_by, claimed_until, claimed_at, session_id, renewed_at FROM review_claims WHERE case_id = ?`, []any{caseID}, "", true)
	err := s.reader().QueryRow(s.q(query), args...).
		Scan(&claim.CaseID, &claim.ClaimedBy, &claim.ClaimedUntil, &claim.ClaimedAt, &sessionID, &renewedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	claim.SessionID = sessionID.String
	claim.RenewedAt = renewedAt.String
	return &claim, nil
}

func (s *Store) DeleteReviewClaim(caseID string) error {
	query, args := s.bindTenant(`DELETE FROM review_claims WHERE case_id = ?`, []any{caseID}, "", true)
	_, err := s.db.Exec(s.q(query), args...)
	return err
}

// DeleteReviewClaimTx drops this tenant's claim on a case inside tx.
func (s *Store) DeleteReviewClaimTx(tx *sql.Tx, caseID string) error {
	query, args := s.bindTenant(`DELETE FROM review_claims WHERE case_id = ?`, []any{caseID}, "", true)
	_, err := tx.Exec(s.q(query), args...)
	return err
}

func (s *Store) ListReviewClaims() ([]ReviewClaim, error) {
	query, args := s.bindTenant(`SELECT case_id, claimed_by, claimed_until, claimed_at, session_id, renewed_at FROM review_claims`, nil, "", false)
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReviewClaim
	for rows.Next() {
		var claim ReviewClaim
		var sessionID, renewedAt sql.NullString
		if err := rows.Scan(&claim.CaseID, &claim.ClaimedBy, &claim.ClaimedUntil, &claim.ClaimedAt, &sessionID, &renewedAt); err != nil {
			return nil, err
		}
		claim.SessionID = sessionID.String
		claim.RenewedAt = renewedAt.String
		out = append(out, claim)
	}
	return out, rows.Err()
}

func (s *Store) PutOIDCState(id, nonce, verifier, createdAt, expiresAt string) error {
	_, err := s.db.Exec(s.q(`INSERT INTO oidc_states(id, nonce, code_verifier, created_at, expires_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET nonce = excluded.nonce, code_verifier = excluded.code_verifier, expires_at = excluded.expires_at`),
		id, nonce, verifier, createdAt, expiresAt, s.currentTenantID())
	return err
}

func (s *Store) TakeOIDCState(id string) (nonce, verifier, expiresAt string, err error) {
	err = s.retryBusy(func() error {
		nonce, verifier, expiresAt = "", "", ""
		scanErr := s.db.QueryRow(s.q(`DELETE FROM oidc_states WHERE id = ? AND COALESCE(tenant_id, '') = ? RETURNING nonce, code_verifier, expires_at`), id, s.currentTenantID()).Scan(&nonce, &verifier, &expiresAt)
		if scanErr == sql.ErrNoRows {
			return nil
		}
		return scanErr
	})
	return nonce, verifier, expiresAt, err
}

func (s *Store) PutForceOverride(row ForceOverride) error {
	_, err := s.db.Exec(s.q(`INSERT INTO force_overrides(id, kind, subject_id, domain_id, actor_id, session_id, signature, reason, payload, status, second_actor_id, second_session_id, second_signature, created_at, settled_at, tenant_id)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, id) DO UPDATE SET status = excluded.status, second_actor_id = excluded.second_actor_id, second_session_id = excluded.second_session_id,
		second_signature = excluded.second_signature, settled_at = excluded.settled_at`),
		row.ID, row.Kind, row.SubjectID, row.DomainID, row.ActorID, nullIfEmpty(row.SessionID), row.Signature, row.Reason, row.Payload, row.Status,
		nullIfEmpty(row.SecondActorID), nullIfEmpty(row.SecondSessionID), nullIfEmpty(row.SecondSignature), row.CreatedAt, nullIfEmpty(row.SettledAt), s.currentTenantID())
	return err
}

func (s *Store) GetForceOverride(id string) (*ForceOverride, error) {
	query, args := s.bindTenant(`SELECT id, kind, subject_id, domain_id, actor_id, session_id, signature, reason, payload, status, second_actor_id, second_session_id, second_signature, created_at, settled_at FROM force_overrides WHERE id = ?`, []any{id}, "", true)
	row := s.reader().QueryRow(s.q(query), args...)
	return scanForceOverride(row)
}

func (s *Store) ListForceOverrides(status string) ([]ForceOverride, error) {
	query := `SELECT id, kind, subject_id, domain_id, actor_id, session_id, signature, reason, payload, status, second_actor_id, second_session_id, second_signature, created_at, settled_at FROM force_overrides`
	args := []any{}
	if status != "" {
		query += ` WHERE status = ?`
		args = append(args, status)
	}
	query, args = s.bindTenant(query, args, "", status != "")
	query += ` ORDER BY created_at, id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ForceOverride
	for rows.Next() {
		item, err := scanForceOverride(rows)
		if err != nil {
			return nil, err
		}
		if item != nil {
			out = append(out, *item)
		}
	}
	return out, rows.Err()
}

type scanner interface {
	Scan(dest ...any) error
}

func scanAPIToken(row scanner) (*APIToken, error) {
	var tok APIToken
	var scopes string
	var expires, revoked, lastUsed sql.NullString
	var tenant sql.NullString
	err := row.Scan(&tok.ID, &tok.ActorID, &tok.Name, &tok.TokenHash, &scopes, &expires, &revoked, &tok.CreatedAt, &lastUsed, &tenant)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(scopes), &tok.Scopes)
	tok.ExpiresAt = expires.String
	tok.RevokedAt = revoked.String
	tok.LastUsedAt = lastUsed.String
	tok.TenantID = tenant.String
	return &tok, nil
}

func scanForceOverride(row scanner) (*ForceOverride, error) {
	var item ForceOverride
	var sessionID, secondActor, secondSession, secondSig, settled sql.NullString
	err := row.Scan(&item.ID, &item.Kind, &item.SubjectID, &item.DomainID, &item.ActorID, &sessionID, &item.Signature, &item.Reason, &item.Payload, &item.Status, &secondActor, &secondSession, &secondSig, &item.CreatedAt, &settled)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	item.SessionID = sessionID.String
	item.SecondActorID = secondActor.String
	item.SecondSessionID = secondSession.String
	item.SecondSignature = secondSig.String
	item.SettledAt = settled.String
	return &item, nil
}
