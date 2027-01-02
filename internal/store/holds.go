package store

import (
	"database/sql"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
	"github.com/idristarwala/agent-factory/internal/ids"
)

// A hold is money that a domain sets aside before a model call. It names the
// process that made it, and that process renews its open holds every minute. A
// hold that was not renewed for abandonedAfter belongs to a process that
// stopped, so nobody will settle it, and the domain books it as spent.
const (
	renewHoldsEvery = time.Minute
	abandonedAfter  = 10 * time.Minute
)

// holdKeeper renews the open holds of one opened store. It runs only while
// there are some.
type holdKeeper struct {
	owner  string
	mu     sync.Mutex
	open   map[string]bool
	stop   chan struct{}
	wg     sync.WaitGroup
	closed bool
}

func newHoldKeeper() *holdKeeper {
	return &holdKeeper{owner: ids.New("own"), open: map[string]bool{}}
}

func (s *Store) keepHold(id string) {
	k := s.holds
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.closed {
		return
	}
	k.open[id] = true
	if k.stop != nil {
		return
	}
	stop := make(chan struct{})
	k.stop = stop
	k.wg.Go(func() { s.renewHolds(stop) })
}

func (s *Store) dropHold(id string) {
	k := s.holds
	k.mu.Lock()
	defer k.mu.Unlock()
	delete(k.open, id)
}

func (s *Store) renewHolds(stop chan struct{}) {
	ticker := time.NewTicker(renewHoldsEvery)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
		}
		if s.holds.restIfIdle() {
			return
		}
		if err := s.renewOwnHolds(time.Now()); err != nil {
			slog.Warn("the money held for running model calls could not be renewed", "error", err)
		}
	}
}

// restIfIdle ends the renewal when no hold is open. The next hold starts it again.
func (k *holdKeeper) restIfIdle() bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	if len(k.open) > 0 {
		return false
	}
	k.stop = nil
	return true
}

func (k *holdKeeper) close() {
	k.mu.Lock()
	k.closed = true
	if k.stop != nil {
		close(k.stop)
		k.stop = nil
	}
	k.mu.Unlock()
	k.wg.Wait()
}

func (s *Store) renewOwnHolds(now time.Time) error {
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`UPDATE reservations SET renewed_at = ? WHERE owner = ? AND status = 'reserved'`), clock.Format(now), s.holds.owner)
		return err
	})
}

func errNotReserved(id string) error {
	return fmt.Errorf("reservation %s is not reserved", id)
}

type abandonedHold struct{ id, tenant string }

// SettleAbandonedHolds books the money that stopped processes still hold, for
// every tenant, and returns how many holds it settled. A hold without a time
// comes from an older version, which may still be running, so its time starts now.
func (s *Store) SettleAbandonedHolds(now time.Time) (int, error) {
	if err := s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`UPDATE reservations SET renewed_at = ? WHERE status = 'reserved' AND renewed_at = ''`), clock.Format(now))
		return err
	}); err != nil {
		return 0, err
	}
	return s.settleAbandoned(now, `SELECT id, COALESCE(tenant_id, '') FROM reservations WHERE status = 'reserved' AND owner <> ? AND renewed_at <> '' AND renewed_at < ?`)
}

// settleAbandonedOf does the same for one domain of the current tenant.
func (s *Store) settleAbandonedOf(domainID string, now time.Time) (int, error) {
	return s.settleAbandoned(now, `SELECT id, COALESCE(tenant_id, '') FROM reservations WHERE status = 'reserved' AND owner <> ? AND renewed_at <> '' AND renewed_at < ? AND domain_id = ? AND COALESCE(tenant_id, '') = ?`,
		domainID, s.currentTenantID())
}

func (s *Store) settleAbandoned(now time.Time, query string, args ...any) (int, error) {
	before := clock.Format(now.Add(-abandonedAfter))
	found, err := s.abandonedHolds(query, append([]any{s.holds.owner, before}, args...)...)
	if err != nil {
		return 0, err
	}
	settled := 0
	for _, hold := range found {
		amount := 0.0
		done := false
		err := s.Tx(func(tx *sql.Tx) error {
			var err error
			amount, done, err = s.settleAbandonedTx(tx, hold, before)
			return err
		})
		if err != nil {
			return settled, err
		}
		if done {
			settled++
			slog.Warn("a process stopped while it held money for a model call; the money is booked as spent", "hold", hold.id, "amount_usd", amount)
		}
	}
	return settled, nil
}

func (s *Store) abandonedHolds(query string, args ...any) ([]abandonedHold, error) {
	rows, err := s.db.Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var found []abandonedHold
	for rows.Next() {
		var hold abandonedHold
		if err := rows.Scan(&hold.id, &hold.tenant); err != nil {
			return nil, err
		}
		found = append(found, hold)
	}
	return found, rows.Err()
}

// settleAbandonedTx books one hold at the highest price that the same kind of
// hold came to in this domain so far, because the call can have been billed.
// Without such a price it books all of it.
func (s *Store) settleAbandonedTx(tx *sql.Tx, hold abandonedHold, before string) (float64, bool, error) {
	lock := `SELECT domain_id, amount FROM reservations WHERE id = ? AND COALESCE(tenant_id, '') = ? AND status = 'reserved' AND renewed_at < ?`
	if s.dialect == Postgres {
		lock += ` FOR UPDATE`
	}
	var domainID string
	var amount float64
	err := tx.QueryRow(s.q(lock), hold.id, hold.tenant, before).Scan(&domainID, &amount)
	if err == sql.ErrNoRows {
		// Another process settled it first, or its owner is back.
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	var dearest sql.NullFloat64
	if err := tx.QueryRow(s.q(`SELECT MAX(charged) FROM reservations WHERE domain_id = ? AND COALESCE(tenant_id, '') = ? AND status = 'settled' AND amount = ?`),
		domainID, hold.tenant, amount).Scan(&dearest); err != nil {
		return 0, false, err
	}
	charged := amount
	if dearest.Valid {
		charged = math.Min(amount, dearest.Float64)
	}
	if _, err := tx.Exec(s.q(`UPDATE reservations SET status = 'abandoned', charged = ? WHERE id = ? AND COALESCE(tenant_id, '') = ?`), charged, hold.id, hold.tenant); err != nil {
		return 0, false, err
	}
	_, err = tx.Exec(s.q(`UPDATE budget SET reserved = reserved - ?, committed = committed + ? WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), amount, charged, domainID, hold.tenant)
	return charged, true, err
}

// finishHold ends a hold as settled or released. actual is what was spent, and
// nil stands for the whole hold. The owner of an abandoned hold can still come
// back, for example after the computer slept, and then its own figure replaces
// the booked one.
func (s *Store) finishHold(reservationID, status string, actual *float64) error {
	err := s.Tx(func(tx *sql.Tx) error {
		lock := `SELECT domain_id, amount, status, COALESCE(charged, 0) FROM reservations WHERE id = ? AND COALESCE(tenant_id, '') = ?`
		if s.dialect == Postgres {
			lock += ` FOR UPDATE`
		}
		var domainID, was string
		var amount, booked float64
		err := tx.QueryRow(s.q(lock), reservationID, s.currentTenantID()).Scan(&domainID, &amount, &was, &booked)
		if err == sql.ErrNoRows || err == nil && was != "reserved" && was != "abandoned" {
			return errNotReserved(reservationID)
		}
		if err != nil {
			return err
		}
		spent := amount
		if actual != nil {
			spent = math.Max(0, *actual)
		}
		res, err := tx.Exec(s.q(`UPDATE reservations SET status = ?, charged = ? WHERE id = ? AND status = ? AND COALESCE(tenant_id, '') = ?`), status, spent, reservationID, was, s.currentTenantID())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return errNotReserved(reservationID)
		}
		held := amount
		if was == "abandoned" {
			held = 0
		}
		_, err = tx.Exec(s.q(`UPDATE budget SET reserved = reserved - ?, committed = committed + ? WHERE domain_id = ? AND COALESCE(tenant_id, '') = ?`), held, spent-booked, domainID, s.currentTenantID())
		return err
	})
	if err == nil {
		s.dropHold(reservationID)
	}
	return err
}

// applySchemaV30 gives each hold its owner, the time it was last renewed and
// what it came to.
func (s *Store) applySchemaV30() error {
	var stmts []string
	for _, column := range []string{"owner TEXT NOT NULL DEFAULT ''", "created_at TEXT NOT NULL DEFAULT ''", "renewed_at TEXT NOT NULL DEFAULT ''", "charged DOUBLE PRECISION"} {
		name, _, _ := strings.Cut(column, " ")
		has, err := s.hasColumn("reservations", name)
		if err != nil {
			return err
		}
		if !has {
			stmts = append(stmts, `ALTER TABLE reservations ADD COLUMN `+column)
		}
	}
	stmts = append(stmts,
		`CREATE INDEX IF NOT EXISTS idx_reservations_renewed ON reservations (status, renewed_at)`)
	return s.execAll(stmts)
}

// MigrateDownV30 drops the index. The columns stay, as with other added columns,
// so that going up again keeps what they hold.
func (s *Store) MigrateDownV30() error {
	return s.execAll([]string{`DROP INDEX IF EXISTS idx_reservations_renewed`})
}
