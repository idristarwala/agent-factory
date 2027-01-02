package engine

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/ids"
	"github.com/idristarwala/agent-factory/internal/model"
)

// WikiSourceInput is the ingest payload for one immutable raw source.
type WikiSourceInput struct {
	ID       string `json:"id,omitempty"`
	DomainID string `json:"domain_id"`
	Kind     string `json:"kind"`
	Title    string `json:"title,omitempty"`
	Content  string `json:"content"`
	ActorID  string `json:"actor_id,omitempty"`
}

// WikiPageInput is the create/update payload for one wiki summary page.
type WikiPageInput struct {
	ID        string               `json:"id,omitempty"`
	DomainID  string               `json:"domain_id"`
	Path      string               `json:"path"`
	Title     string               `json:"title"`
	Body      string               `json:"body"`
	Citations []model.WikiCitation `json:"citations,omitempty"`
	ActorID   string               `json:"actor_id,omitempty"`
}

// WikiAnswerInput asks the wiki for a cited navigation answer.
type WikiAnswerInput struct {
	DomainID string   `json:"domain_id"`
	PageIDs  []string `json:"page_ids"`
	Question string   `json:"question,omitempty"`
}

func wikiContentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

func wikiSourceKind(kind string) string {
	switch strings.TrimSpace(kind) {
	case model.WikiSourceRecord, model.WikiSourceToolOutput, model.WikiSourceTranscript, model.WikiSourceDocument:
		return strings.TrimSpace(kind)
	case "":
		return model.WikiSourceDocument
	default:
		return strings.TrimSpace(kind)
	}
}

func wikiGovernanceMode(d model.Domain) string {
	if strings.TrimSpace(d.Memory.GovernanceMode) != "" {
		return memoryGovernanceMode(d)
	}
	switch strings.TrimSpace(d.GovernanceMode) {
	case model.GovernanceAutonomous, model.GovernanceHumanGoverned, model.GovernanceHybrid:
		return strings.TrimSpace(d.GovernanceMode)
	default:
		return model.GovernanceHybrid
	}
}

// IngestWikiSource stores an immutable content-hashed raw source.
func (f *Factory) IngestWikiSource(in WikiSourceInput) (model.WikiSource, error) {
	in.DomainID = strings.TrimSpace(in.DomainID)
	if in.DomainID == "" {
		return model.WikiSource{}, fmt.Errorf("domain_id is required")
	}
	if strings.TrimSpace(in.Content) == "" {
		return model.WikiSource{}, fmt.Errorf("wiki source content is required")
	}
	hash := wikiContentHash(in.Content)
	if existing, err := f.Store.GetWikiSourceByHash(in.DomainID, hash); err != nil {
		return model.WikiSource{}, err
	} else if existing != nil {
		return *existing, nil
	}
	id := strings.TrimSpace(in.ID)
	if id == "" {
		id = "src_" + hash[:16]
	}
	if got, err := f.Store.GetWikiSource(id); err != nil {
		return model.WikiSource{}, err
	} else if got != nil {
		return model.WikiSource{}, errs.Refuse("wiki source " + id + " is immutable")
	}
	rec := model.WikiSource{
		ID: id, TenantID: f.Store.CurrentTenant(), DomainID: in.DomainID, Kind: wikiSourceKind(in.Kind),
		Title: strings.TrimSpace(in.Title), Content: in.Content, ContentHash: hash,
		CreatedBy: strings.TrimSpace(in.ActorID), CreatedAt: f.Clock.NowISO(),
	}
	if err := f.Store.InsertWikiSource(rec); err != nil {
		return model.WikiSource{}, err
	}
	f.event("wiki_source_ingested", map[string]any{"source_id": rec.ID, "domain_id": rec.DomainID, "content_hash": rec.ContentHash, "kind": rec.Kind})
	return rec, nil
}

// GetWikiSource reads one immutable raw source.
func (f *Factory) GetWikiSource(id string) (model.WikiSource, error) {
	got, err := f.Store.GetWikiSource(strings.TrimSpace(id))
	if err != nil {
		return model.WikiSource{}, err
	}
	if got == nil {
		return model.WikiSource{}, fmt.Errorf("unknown wiki source %s", id)
	}
	return *got, nil
}

// ListWikiSources lists raw sources for a domain.
func (f *Factory) ListWikiSources(domainID string) ([]model.WikiSource, error) {
	return f.Store.ListWikiSources(strings.TrimSpace(domainID))
}

// ModifyWikiSource refuses every attempt to change a stored raw source.
func (f *Factory) ModifyWikiSource(id, content string) error {
	got, err := f.Store.GetWikiSource(strings.TrimSpace(id))
	if err != nil {
		return err
	}
	if got == nil {
		return fmt.Errorf("unknown wiki source %s", id)
	}
	if wikiContentHash(content) == got.ContentHash && content == got.Content {
		return errs.Refuse("wiki source " + got.ID + " is immutable")
	}
	return errs.Refuse("wiki source " + got.ID + " is immutable")
}

// PutWikiPage creates or updates a wiki summary and runs citation lint.
func (f *Factory) PutWikiPage(in WikiPageInput) (model.WikiPage, model.WikiLintResult, error) {
	in.DomainID = strings.TrimSpace(in.DomainID)
	in.Path = strings.TrimSpace(in.Path)
	in.Title = strings.TrimSpace(in.Title)
	if in.DomainID == "" || in.Path == "" {
		return model.WikiPage{}, model.WikiLintResult{}, fmt.Errorf("domain_id and path are required")
	}
	if strings.TrimSpace(in.Body) == "" {
		return model.WikiPage{}, model.WikiLintResult{}, fmt.Errorf("wiki page body is required")
	}
	mode := model.GovernanceHybrid
	if d, err := f.getDomain(in.DomainID); err == nil {
		mode = wikiGovernanceMode(d)
	}
	now := f.Clock.NowISO()
	id := strings.TrimSpace(in.ID)
	created := now
	createdBy := strings.TrimSpace(in.ActorID)
	if id == "" {
		if existing, err := f.Store.GetWikiPageByPath(in.DomainID, in.Path); err != nil {
			return model.WikiPage{}, model.WikiLintResult{}, err
		} else if existing != nil {
			id = existing.ID
			created = existing.CreatedAt
			createdBy = existing.CreatedBy
		} else {
			id = ids.New("wiki")
		}
	} else if existing, err := f.Store.GetWikiPage(id); err != nil {
		return model.WikiPage{}, model.WikiLintResult{}, err
	} else if existing != nil {
		if existing.DomainID != in.DomainID {
			return model.WikiPage{}, model.WikiLintResult{}, errs.Refuse("wiki page " + id + " belongs to another domain")
		}
		created = existing.CreatedAt
		createdBy = existing.CreatedBy
	}
	status := model.WikiPagePublished
	if mode == model.GovernanceHumanGoverned {
		status = model.WikiPagePendingReview
	}
	page := model.WikiPage{
		ID: id, TenantID: f.Store.CurrentTenant(), DomainID: in.DomainID, Path: in.Path, Title: in.Title,
		Body: in.Body, Citations: in.Citations, Status: status, GovernanceMode: mode,
		CreatedBy: createdBy, UpdatedBy: strings.TrimSpace(in.ActorID), CreatedAt: created, UpdatedAt: now,
	}
	lint, err := f.lintWikiPage(page)
	if err != nil {
		return model.WikiPage{}, model.WikiLintResult{}, err
	}
	page.LintStatus = lint.Status
	if lint.Status == "flagged" && page.Status == model.WikiPagePublished {
		page.Status = model.WikiPageFlagged
	}
	if err := f.Store.PutWikiPage(page); err != nil {
		return model.WikiPage{}, model.WikiLintResult{}, err
	}
	f.event("wiki_page_written", map[string]any{"page_id": page.ID, "domain_id": page.DomainID, "lint_status": page.LintStatus, "status": page.Status, "governance_mode": mode})
	return page, lint, nil
}

// GetWikiPage reads one wiki page.
func (f *Factory) GetWikiPage(id string) (model.WikiPage, error) {
	got, err := f.Store.GetWikiPage(strings.TrimSpace(id))
	if err != nil {
		return model.WikiPage{}, err
	}
	if got == nil {
		return model.WikiPage{}, fmt.Errorf("unknown wiki page %s", id)
	}
	return *got, nil
}

// ListWikiPages lists wiki pages for a domain.
func (f *Factory) ListWikiPages(domainID string) ([]model.WikiPage, error) {
	return f.Store.ListWikiPages(strings.TrimSpace(domainID))
}

// LintWikiPage re-runs the citation validator before a page is used as evidence.
func (f *Factory) LintWikiPage(id string) (model.WikiLintResult, error) {
	page, err := f.GetWikiPage(id)
	if err != nil {
		return model.WikiLintResult{}, err
	}
	return f.lintWikiPage(page)
}

func (f *Factory) lintWikiPage(page model.WikiPage) (model.WikiLintResult, error) {
	sources, err := f.wikiSourceMap(page.DomainID)
	if err != nil {
		return model.WikiLintResult{}, err
	}
	claims, findings := LintWikiText(page.Body, sources)
	for _, cite := range page.Citations {
		if _, ok := sources[cite.SourceID]; !ok {
			findings = append(findings, model.WikiLintFinding{
				Kind: cite.Kind, Claim: cite.Claim, Reason: model.WikiLintMissing, SourceID: cite.SourceID, Quote: cite.Quote,
				Detail: "structured citation names a missing source",
			})
		}
	}
	result := model.WikiLintResult{
		ID: ids.New("wlint"), TenantID: f.Store.CurrentTenant(), DomainID: page.DomainID, PageID: page.ID,
		Status: wikiLintStatus(findings), Findings: findings, Claims: claims, CreatedAt: f.Clock.NowISO(),
	}
	if result.Findings == nil {
		result.Findings = []model.WikiLintFinding{}
	}
	if err := f.Store.PutWikiLintResult(result); err != nil {
		return model.WikiLintResult{}, err
	}
	return result, nil
}

func (f *Factory) wikiSourceMap(domainID string) (map[string]model.WikiSource, error) {
	rows, err := f.Store.ListWikiSources(domainID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]model.WikiSource, len(rows))
	for _, row := range rows {
		out[row.ID] = row
	}
	return out, nil
}

// UseWikiPageAsEvidence lints a page and returns it with cited raw sources.
func (f *Factory) UseWikiPageAsEvidence(id string) (model.WikiPage, model.WikiLintResult, []model.WikiSource, error) {
	page, err := f.GetWikiPage(id)
	if err != nil {
		return model.WikiPage{}, model.WikiLintResult{}, nil, err
	}
	lint, err := f.lintWikiPage(page)
	if err != nil {
		return model.WikiPage{}, model.WikiLintResult{}, nil, err
	}
	page.LintStatus = lint.Status
	_ = f.Store.PutWikiPage(page)
	sources, err := f.citedWikiSources(page)
	return page, lint, sources, err
}

func (f *Factory) citedWikiSources(page model.WikiPage) ([]model.WikiSource, error) {
	seen := map[string]bool{}
	var out []model.WikiSource
	add := func(id string) error {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			return nil
		}
		got, err := f.Store.GetWikiSource(id)
		if err != nil {
			return err
		}
		// A page can name any source id, so one from another domain is left out.
		if got == nil || got.DomainID != page.DomainID {
			return nil
		}
		seen[id] = true
		out = append(out, *got)
		return nil
	}
	for _, cite := range extractWikiCitations(page.Body) {
		if err := add(cite.cite.SourceID); err != nil {
			return nil, err
		}
	}
	for _, cite := range page.Citations {
		if err := add(cite.SourceID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// requireWikiPageDomain refuses a page of another domain in the same words as a
// page that does not exist.
func (f *Factory) requireWikiPageDomain(id, domainID string) error {
	page, err := f.GetWikiPage(id)
	if err != nil {
		return err
	}
	if page.DomainID != domainID {
		return fmt.Errorf("unknown wiki page %s", id)
	}
	return nil
}

func (f *Factory) requireWikiSourceDomain(id, domainID string) error {
	src, err := f.GetWikiSource(id)
	if err != nil {
		return err
	}
	if src.DomainID != domainID {
		return fmt.Errorf("unknown wiki source %s", id)
	}
	return nil
}

// requireWikiReviewer allows an owner, a policy person, or someone who may decide
// in the page's domain.
func (f *Factory) requireWikiReviewer(actorID, domainID string) error {
	person, err := f.person(actorID)
	if err != nil {
		return f.refuse("wiki", "unknown reviewer")
	}
	if contains(person.Authorities, "owner") || contains(person.Authorities, "policy") {
		return nil
	}
	if d, err := f.getDomain(domainID); err == nil && hasAuthority(person, d, "decide") {
		return nil
	}
	return f.refuse("wiki", "the person lacks authority to review wiki pages in this domain")
}

// ReviewWikiPage records a reviewer decision for a human-governed wiki page.
func (f *Factory) ReviewWikiPage(actorID, id, verdict string) (model.WikiPage, error) {
	page, err := f.GetWikiPage(id)
	if err != nil {
		return model.WikiPage{}, err
	}
	if err := f.requireWikiReviewer(strings.TrimSpace(actorID), page.DomainID); err != nil {
		return model.WikiPage{}, err
	}
	switch strings.TrimSpace(verdict) {
	case "accept", "approved":
		if page.LintStatus == "flagged" {
			page.Status = model.WikiPageFlagged
		} else {
			page.Status = model.WikiPagePublished
		}
	case "reject", "rejected":
		page.Status = model.WikiPagePendingReview
	default:
		return model.WikiPage{}, fmt.Errorf("verdict must be accept or reject")
	}
	page.UpdatedBy = strings.TrimSpace(actorID)
	page.UpdatedAt = f.Clock.NowISO()
	if err := f.Store.PutWikiPage(page); err != nil {
		return model.WikiPage{}, err
	}
	f.event("wiki_page_reviewed", map[string]any{"page_id": page.ID, "verdict": verdict, "actor_id": actorID, "status": page.Status})
	return page, nil
}

// WikiAnswer uses wiki pages for navigation, pulls cited raw sources, and marks flagged claims unverified.
func (f *Factory) WikiAnswer(in WikiAnswerInput) (model.WikiAnswer, error) {
	in.DomainID = strings.TrimSpace(in.DomainID)
	if in.DomainID == "" {
		return model.WikiAnswer{}, fmt.Errorf("domain_id is required")
	}
	if len(in.PageIDs) == 0 {
		pages, err := f.ListWikiPages(in.DomainID)
		if err != nil {
			return model.WikiAnswer{}, err
		}
		for _, page := range pages {
			in.PageIDs = append(in.PageIDs, page.ID)
		}
	}
	answer := model.WikiAnswer{DomainID: in.DomainID, PageIDs: in.PageIDs}
	var parts []string
	seenSrc := map[string]bool{}
	for _, id := range in.PageIDs {
		if err := f.requireWikiPageDomain(id, in.DomainID); err != nil {
			return model.WikiAnswer{}, err
		}
		page, lint, sources, err := f.UseWikiPageAsEvidence(id)
		if err != nil {
			return model.WikiAnswer{}, err
		}
		answer.Lint = append(answer.Lint, lint)
		if lint.Status == "flagged" || page.Status == model.WikiPagePendingReview || page.Status == model.WikiPageFlagged {
			answer.Unverified = true
			answer.FlaggedClaims = append(answer.FlaggedClaims, lint.Findings...)
		}
		parts = append(parts, page.Title+"\n"+page.Body)
		for _, src := range sources {
			if !seenSrc[src.ID] {
				seenSrc[src.ID] = true
				answer.Sources = append(answer.Sources, src)
			}
		}
	}
	answer.Text = strings.TrimSpace(strings.Join(parts, "\n\n"))
	if in.Question != "" {
		answer.Text = strings.TrimSpace(in.Question) + "\n\n" + answer.Text
	}
	if answer.Unverified {
		answer.Text = "[unverified] " + answer.Text
	}
	f.event("wiki_answer", map[string]any{"domain_id": in.DomainID, "unverified": answer.Unverified, "pages": len(in.PageIDs)})
	return answer, nil
}

// ListWikiLintResults lists persisted validator output.
func (f *Factory) ListWikiLintResults(domainID, pageID string) ([]model.WikiLintResult, error) {
	return f.Store.ListWikiLintResults(strings.TrimSpace(domainID), strings.TrimSpace(pageID))
}
