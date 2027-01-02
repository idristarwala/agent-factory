package store

import (
	"database/sql"
	"time"

	"github.com/idristarwala/agent-factory/internal/canonical"
	"github.com/idristarwala/agent-factory/internal/clock"
)

const buildLeaseKind = "swarm_build_lease"

// buildLeaseRecord is the heartbeat lease for one running build.
// The owner token renews expires_at. A crash leaves the token in place until that time passes.
type buildLeaseRecord struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expires_at"`
}

// ClaimBuildLease takes a build lease when none is held or expires_at has passed.
// The same token may renew its own lease. An unexpired lease held by another token is left alone.
func (s *Store) ClaimBuildLease(id, token string, ttl time.Duration, now time.Time) (bool, error) {
	if id == "" || token == "" {
		return false, nil
	}
	if ttl <= 0 {
		ttl = 20 * time.Second
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	held := false
	err := s.Tx(func(tx *sql.Tx) error {
		current, err := s.lockBuildLease(tx, id)
		if err != nil {
			return err
		}
		if current.Token != "" && current.Token != token && leaseUnexpired(current.ExpiresAt, now) {
			return nil
		}
		if err := s.PutTx(tx, buildLeaseKind, id, buildLeaseRecord{Token: token, ExpiresAt: clock.Format(now.Add(ttl))}); err != nil {
			return err
		}
		held = true
		return nil
	})
	return held, err
}

// RenewBuildLease extends expires_at only while token still holds the lease.
func (s *Store) RenewBuildLease(id, token string, ttl time.Duration, now time.Time) (bool, error) {
	if id == "" || token == "" {
		return false, nil
	}
	if ttl <= 0 {
		ttl = 20 * time.Second
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	held := false
	err := s.Tx(func(tx *sql.Tx) error {
		current, err := s.lockBuildLease(tx, id)
		if err != nil {
			return err
		}
		if current.Token != token {
			return nil
		}
		if err := s.PutTx(tx, buildLeaseKind, id, buildLeaseRecord{Token: token, ExpiresAt: clock.Format(now.Add(ttl))}); err != nil {
			return err
		}
		held = true
		return nil
	})
	return held, err
}

// ReleaseBuildLease clears a lease only while token still holds it.
// A heartbeat that arrives after the release cannot put the lease back.
func (s *Store) ReleaseBuildLease(id, token string) error {
	if id == "" || token == "" {
		return nil
	}
	return s.Tx(func(tx *sql.Tx) error {
		current, err := s.lockBuildLease(tx, id)
		if err != nil {
			return err
		}
		if current.Token != token {
			return nil
		}
		return s.PutTx(tx, buildLeaseKind, id, buildLeaseRecord{})
	})
}

// lockBuildLease inserts an empty lease row when needed, then locks it.
// Postgres FOR UPDATE does not lock a row that is not there yet, so two
// claims could otherwise both decide the lease is free.
func (s *Store) lockBuildLease(tx *sql.Tx, id string) (buildLeaseRecord, error) {
	raw, err := canonical.JSON(buildLeaseRecord{})
	if err != nil {
		return buildLeaseRecord{}, err
	}
	hot := extractHotColumns(buildLeaseKind, id, raw, s.currentTenantID())
	storedID := s.recordKey(id)
	if err := s.refuseForeignRecordTx(tx, buildLeaseKind, storedID); err != nil {
		return buildLeaseRecord{}, err
	}
	_, err = tx.Exec(s.q(`INSERT INTO records(kind, id, body, domain_id, state, case_id, created_at, tenant_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(tenant_id, kind, id) DO NOTHING`),
		buildLeaseKind, storedID, string(raw), emptyToNil(hot.DomainID), emptyToNil(hot.State), emptyToNil(hot.CaseID), emptyToNil(hot.CreatedAt), hot.TenantID)
	if err != nil {
		return buildLeaseRecord{}, err
	}
	return s.readBuildLease(tx, id)
}

func (s *Store) readBuildLease(tx *sql.Tx, id string) (buildLeaseRecord, error) {
	raw, err := s.GetTxForUpdate(tx, buildLeaseKind, id)
	if err != nil || raw == nil {
		return buildLeaseRecord{}, err
	}
	lease, err := Decode[buildLeaseRecord](raw)
	if err != nil {
		return buildLeaseRecord{}, err
	}
	return lease, nil
}

func leaseUnexpired(expiresAt string, now time.Time) bool {
	parsed, err := clock.Parse(expiresAt)
	if err != nil || parsed.IsZero() {
		return false
	}
	return parsed.After(now)
}
