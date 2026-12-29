package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func (s *Server) investigations(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.Factory.ListInvestigations(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
	case http.MethodPost:
		var in engine.InvestigationRequest
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		run, err := s.Factory.StartInvestigation(in)
		writeResult(w, run, err)
	default:
		writeMethod(w, "GET or POST /api/investigations")
	}
}

func (s *Server) investigationByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/investigations/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	switch suffix {
	case "cancel":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/investigations/{id}/cancel")
			return
		}
		run, err := s.Factory.CancelInvestigation(id)
		writeResult(w, run, err)
	case "results":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/results")
			return
		}
		rows, err := s.Factory.InvestigationResults(id)
		writeResult(w, rows, err)
	default:
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}")
			return
		}
		run, err := s.Factory.GetInvestigation(id)
		writeResult(w, run, err)
	}
}
