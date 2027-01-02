package store

import (
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
)

// SchedulerLease is one named distributed lease.
type SchedulerLease struct {
	Name         string
	Holder       string
	HeartbeatAt  string
	ExpiresAt    string
	FencingToken string
}

// AcquireLease takes or renews a named lease. Expired leases are taken over.
func (s *Store) AcquireLease(name, holder, fencingToken string, ttl time.Duration, now time.Time) (SchedulerLease, bool, error) {
	name = strings.TrimSpace(name)
	holder = strings.TrimSpace(holder)
	if name == "" || holder == "" {
		return SchedulerLease{}, false, fmt.Errorf("lease name and holder are required")
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	expires := now.Add(ttl)
	var out SchedulerLease
	held := false
	err := s.Tx(func(tx *sql.Tx) error {
		var current SchedulerLease
		query := `SELECT name, holder, heartbeat_at, expires_at, fencing_token FROM scheduler_leases WHERE name = ?`
		if s.dialect == Postgres {
			query += ` FOR UPDATE`
		}
		err := tx.QueryRow(s.q(query), name).Scan(&current.Name, &current.Holder, &current.HeartbeatAt, &current.ExpiresAt, &current.FencingToken)
		if err != nil && err != sql.ErrNoRows {
			return err
		}
		nowISO := clock.Format(now)
		expISO := clock.Format(expires)
		if err == sql.ErrNoRows {
			_, execErr := tx.Exec(s.q(`INSERT INTO scheduler_leases(name, holder, heartbeat_at, expires_at, fencing_token) VALUES (?, ?, ?, ?, ?)`),
				name, holder, nowISO, expISO, fencingToken)
			if execErr != nil {
				return execErr
			}
			out = SchedulerLease{Name: name, Holder: holder, HeartbeatAt: nowISO, ExpiresAt: expISO, FencingToken: fencingToken}
			held = true
			return nil
		}
		expired := true
		if parsed, parseErr := clock.Parse(current.ExpiresAt); parseErr == nil {
			expired = !parsed.After(now)
		}
		sameHolder := current.Holder == holder && current.FencingToken == fencingToken
		if sameHolder || expired {
			_, execErr := tx.Exec(s.q(`UPDATE scheduler_leases SET holder = ?, heartbeat_at = ?, expires_at = ?, fencing_token = ? WHERE name = ?`),
				holder, nowISO, expISO, fencingToken, name)
			if execErr != nil {
				return execErr
			}
			out = SchedulerLease{Name: name, Holder: holder, HeartbeatAt: nowISO, ExpiresAt: expISO, FencingToken: fencingToken}
			held = true
			return nil
		}
		out = current
		held = false
		return nil
	})
	return out, held, err
}

// HeartbeatLease extends a lease only when holder and fencing token still match
// and the lease has not expired.
func (s *Store) HeartbeatLease(name, holder, fencingToken string, ttl time.Duration, now time.Time) (bool, error) {
	name = strings.TrimSpace(name)
	holder = strings.TrimSpace(holder)
	fencingToken = strings.TrimSpace(fencingToken)
	if name == "" || holder == "" || fencingToken == "" {
		return false, fmt.Errorf("lease name, holder, and fencing token are required")
	}
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	res, err := s.db.Exec(s.q(`UPDATE scheduler_leases SET heartbeat_at = ?, expires_at = ? WHERE name = ? AND holder = ? AND fencing_token = ? AND expires_at > ?`),
		clock.Format(now), clock.Format(now.Add(ttl)), name, holder, fencingToken, clock.Format(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// ReleaseLease drops a lease only when holder and fencing token still match.
func (s *Store) ReleaseLease(name, holder, fencingToken string) error {
	_, err := s.db.Exec(s.q(`DELETE FROM scheduler_leases WHERE name = ? AND holder = ? AND fencing_token = ?`), name, holder, fencingToken)
	return err
}

// GetLease returns the current named lease, if any.
func (s *Store) GetLease(name string) (*SchedulerLease, error) {
	var lease SchedulerLease
	err := s.reader().QueryRow(s.q(`SELECT name, holder, heartbeat_at, expires_at, fencing_token FROM scheduler_leases WHERE name = ?`), name).
		Scan(&lease.Name, &lease.Holder, &lease.HeartbeatAt, &lease.ExpiresAt, &lease.FencingToken)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &lease, nil
}
