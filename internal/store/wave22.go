package store

import (
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/idristarwala/agent-factory/internal/model"
)

// InsertWikiSource stores one immutable raw source. Existing ids are refused.
func (s *Store) InsertWikiSource(rec model.WikiSource) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO wiki_sources(id, domain_id, kind, content_hash, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)`),
			rec.ID, rec.DomainID, rec.Kind, rec.ContentHash, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetWikiSource loads one source in the current tenant.
func (s *Store) GetWikiSource(id string) (*model.WikiSource, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM wiki_sources WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.WikiSource](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetWikiSourceByHash finds a source with the same content hash in a domain.
func (s *Store) GetWikiSourceByHash(domainID, hash string) (*model.WikiSource, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM wiki_sources WHERE tenant_id = ? AND domain_id = ? AND content_hash = ?`),
		s.tenantKey(), domainID, hash).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.WikiSource](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListWikiSources lists sources for a domain in the current tenant.
func (s *Store) ListWikiSources(domainID string) ([]model.WikiSource, error) {
	query := `SELECT body FROM wiki_sources WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.WikiSource](s, query, args...)
}

// UpdateWikiSource refuses every mutation of a stored raw source.
func (s *Store) UpdateWikiSource(id, content string) error {
	_ = content
	got, err := s.GetWikiSource(id)
	if err != nil {
		return err
	}
	if got == nil {
		return fmt.Errorf("unknown wiki source %s", id)
	}
	return fmt.Errorf("wiki source %s is immutable", id)
}

// PutWikiPage upserts one wiki summary page in the current tenant.
func (s *Store) PutWikiPage(rec model.WikiPage) error {
	existing, err := s.GetWikiPage(rec.ID)
	if err != nil {
		return err
	}
	if existing == nil {
		var other string
		scanErr := s.reader().QueryRow(s.q(`SELECT tenant_id FROM wiki_pages WHERE id = ?`), rec.ID).Scan(&other)
		if scanErr == nil && other != s.tenantKey() {
			return fmt.Errorf("wiki page %s belongs to another tenant", rec.ID)
		}
		if scanErr != nil && scanErr != sql.ErrNoRows {
			return scanErr
		}
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO wiki_pages(id, domain_id, path, status, body, created_at, updated_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET path = excluded.path, status = excluded.status, body = excluded.body, updated_at = excluded.updated_at
			WHERE wiki_pages.tenant_id = excluded.tenant_id`),
			rec.ID, rec.DomainID, rec.Path, rec.Status, string(raw), rec.CreatedAt, rec.UpdatedAt, s.tenantKey())
		return err
	})
}

// GetWikiPage loads one page in the current tenant.
func (s *Store) GetWikiPage(id string) (*model.WikiPage, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM wiki_pages WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.WikiPage](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// GetWikiPageByPath loads one page by domain path.
func (s *Store) GetWikiPageByPath(domainID, path string) (*model.WikiPage, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM wiki_pages WHERE tenant_id = ? AND domain_id = ? AND path = ?`),
		s.tenantKey(), domainID, path).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.WikiPage](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListWikiPages lists pages for a domain in the current tenant.
func (s *Store) ListWikiPages(domainID string) ([]model.WikiPage, error) {
	query := `SELECT body FROM wiki_pages WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	query += ` ORDER BY path, id`
	return listJSON[model.WikiPage](s, query, args...)
}

// PutWikiLintResult stores one validator run.
func (s *Store) PutWikiLintResult(rec model.WikiLintResult) error {
	raw, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	return s.retryBusy(func() error {
		_, err := s.db.Exec(s.q(`INSERT INTO wiki_lint_results(id, domain_id, page_id, status, body, created_at, tenant_id)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET status = excluded.status, body = excluded.body
			WHERE wiki_lint_results.tenant_id = excluded.tenant_id`),
			rec.ID, rec.DomainID, rec.PageID, rec.Status, string(raw), rec.CreatedAt, s.tenantKey())
		return err
	})
}

// GetWikiLintResult loads one lint result in the current tenant.
func (s *Store) GetWikiLintResult(id string) (*model.WikiLintResult, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM wiki_lint_results WHERE id = ? AND tenant_id = ?`), id, s.tenantKey()).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.WikiLintResult](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// LatestWikiLintResult returns the newest lint result for a page.
func (s *Store) LatestWikiLintResult(pageID string) (*model.WikiLintResult, error) {
	var body string
	err := s.reader().QueryRow(s.q(`SELECT body FROM wiki_lint_results WHERE tenant_id = ? AND page_id = ? ORDER BY created_at DESC, id DESC LIMIT 1`),
		s.tenantKey(), pageID).Scan(&body)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec, err := scanJSON[model.WikiLintResult](body)
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// ListWikiLintResults lists lint results for a page or domain.
func (s *Store) ListWikiLintResults(domainID, pageID string) ([]model.WikiLintResult, error) {
	query := `SELECT body FROM wiki_lint_results WHERE tenant_id = ?`
	args := []any{s.tenantKey()}
	if domainID != "" {
		query += ` AND domain_id = ?`
		args = append(args, domainID)
	}
	if pageID != "" {
		query += ` AND page_id = ?`
		args = append(args, pageID)
	}
	query += ` ORDER BY created_at, id`
	return listJSON[model.WikiLintResult](s, query, args...)
}
