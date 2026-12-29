package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

func (s *Server) wikiSources(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListWikiSources(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	var in engine.WikiSourceInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if p, ok := r.Context().Value(principalKey).(principal); ok {
		in.ActorID = p.Person.ID
	}
	got, err := s.fac(r).IngestWikiSource(in)
	writeResult(w, got, err)
}

func (s *Server) wikiSourceByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if r.Method == http.MethodGet {
		got, err := s.fac(r).GetWikiSource(id)
		writeResult(w, got, err)
		return
	}
	var in engine.WikiSourceInput
	_ = readJSON(r, &in)
	writeErr(w, errs.Refuse("wiki source "+id+" is immutable"))
}

func (s *Server) wikiPages(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListWikiPages(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	var in engine.WikiPageInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if p, ok := r.Context().Value(principalKey).(principal); ok {
		in.ActorID = p.Person.ID
	}
	page, lint, err := s.fac(r).PutWikiPage(in)
	writeResult(w, map[string]any{"page": page, "lint": lint}, err)
}

func (s *Server) wikiPageByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	got, err := s.fac(r).GetWikiPage(id)
	writeResult(w, got, err)
}

func (s *Server) wikiPageLint(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	got, err := s.fac(r).LintWikiPage(id)
	writeResult(w, got, err)
}

func (s *Server) wikiPageEvidence(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	page, lint, sources, err := s.fac(r).UseWikiPageAsEvidence(id)
	writeResult(w, map[string]any{"page": page, "lint": lint, "sources": sources, "unverified": lint.Status == "flagged" || page.Status == "pending_review"}, err)
}

func (s *Server) wikiPageReview(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Verdict string `json:"verdict"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	actor := ""
	if p, ok := r.Context().Value(principalKey).(principal); ok {
		actor = p.Person.ID
	}
	got, err := s.fac(r).ReviewWikiPage(actor, id, in.Verdict)
	writeResult(w, got, err)
}

func (s *Server) wikiLint(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListWikiLintResults(r.URL.Query().Get("domain_id"), r.URL.Query().Get("page_id"))
	writeResult(w, rows, err)
}

func (s *Server) wikiAnswer(w http.ResponseWriter, r *http.Request) {
	var in engine.WikiAnswerInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	got, err := s.fac(r).WikiAnswer(in)
	writeResult(w, got, err)
}
