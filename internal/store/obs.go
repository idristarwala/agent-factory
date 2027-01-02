package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/idristarwala/agent-factory/internal/clock"
)

// CurrentSchemaVersion is the stamped schema_version.
const CurrentSchemaVersion = "28"

// Ping verifies database connectivity.
func (s *Store) Ping(ctx context.Context) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("store is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return s.db.PingContext(ctx)
}

// SchemaVersion reads the stamped schema_version.
func (s *Store) SchemaVersion() (string, error) {
	var version string
	err := s.reader().QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version)
	if err == sql.ErrNoRows {
		return "", fmt.Errorf("schema_version is missing")
	}
	return version, err
}

// WorkQueueStats returns ready+leased depth and the age of the oldest leased item.
func (s *Store) WorkQueueStats(now time.Time) (depth int, leaseAge time.Duration, err error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	countQuery, countArgs := s.bindTenant(`SELECT COUNT(*) FROM work_queue WHERE status IN ('ready', 'leased')`, nil, "", true)
	err = s.reader().QueryRow(s.q(countQuery), countArgs...).Scan(&depth)
	if err != nil {
		return 0, 0, err
	}
	leaseQuery, leaseArgs := s.bindTenant(`SELECT created_at FROM work_queue WHERE status = 'leased'`, nil, "", true)
	rows, err := s.reader().Query(s.q(leaseQuery), leaseArgs...)
	if err != nil {
		return depth, 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var created string
		if scanErr := rows.Scan(&created); scanErr != nil {
			return depth, leaseAge, scanErr
		}
		at, parseErr := clock.Parse(created)
		if parseErr != nil {
			continue
		}
		age := now.Sub(at)
		if age > leaseAge {
			leaseAge = age
		}
	}
	return depth, leaseAge, rows.Err()
}

// CountActiveLessons returns active lesson counts keyed by domain, plus the total.
func (s *Store) CountActiveLessons() (map[string]int, int, error) {
	query := `SELECT COALESCE(domain_id, ''), COUNT(*) FROM records WHERE kind = 'lesson' AND state = ?`
	args := []any{"active"}
	if clause, extra := s.tenantClause(""); clause != "" {
		query += clause
		args = append(args, extra...)
	}
	query += ` GROUP BY domain_id`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	counts := map[string]int{}
	total := 0
	for rows.Next() {
		var domainID string
		var n int
		if err := rows.Scan(&domainID, &n); err != nil {
			return nil, 0, err
		}
		if domainID == "" {
			domainID = "all"
		}
		counts[domainID] += n
		total += n
	}
	return counts, total, rows.Err()
}

// UsageByDomainRole totals tokens grouped by domain and role.
func (s *Store) UsageByDomainRole() ([]UsageRow, error) {
	query, args := s.bindTenant(`SELECT domain_id, role, COALESCE(SUM(total_tokens),0) FROM model_usage`, nil, "", false)
	query += ` GROUP BY domain_id, role`
	rows, err := s.reader().Query(s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UsageRow
	for rows.Next() {
		var row UsageRow
		if err := rows.Scan(&row.DomainID, &row.Role, &row.TotalTokens); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// UsageRow is one domain/role token total.
type UsageRow struct {
	DomainID    string
	Role        string
	TotalTokens float64
}
