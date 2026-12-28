package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func (s *Server) drift(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/drift")
		return
	}
	rows, err := s.Factory.ListDriftMetrics(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) circuitBreakers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/circuit-breakers")
		return
	}
	rows, err := s.Factory.ListCircuitBreakers(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/notifications")
		return
	}
	rows, err := s.Factory.ListOwnerNotifications(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) gaps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/gaps")
		return
	}
	rows, err := s.Factory.ListGaps(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) gapByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/gaps/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix == "draft" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/gaps/{id}/draft")
			return
		}
		var in struct {
			Kind string `json:"kind"`
		}
		_ = readJSON(r, &in)
		result, err := s.Factory.DraftFromGap(id, actor(r).ID, in.Kind)
		writeResult(w, result, err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/gaps/{id}")
		return
	}
	writeJSON(w, 200, s.Factory.Explain(id))
}

func (s *Server) checkDrafts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/check-drafts")
		return
	}
	rows, err := s.Factory.ListCheckDrafts(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) checkDraftByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/check-drafts/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix == "confirm" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/check-drafts/{id}/confirm")
			return
		}
		cfg, err := s.Factory.ConfirmCheckDraft(id, actor(r).ID)
		writeResult(w, cfg, err)
		return
	}
	writeJSON(w, 200, s.Factory.Explain(id))
}

func (s *Server) replayProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/lessons/replay-progress")
		return
	}
	lessonID := r.URL.Query().Get("lesson_id")
	if lessonID == "" {
		writeErr(w, errs.Refuse("lesson_id is required"))
		return
	}
	progress, err := s.Factory.ReplayProgressFor(lessonID)
	writeResult(w, progress, err)
}

func (s *Server) domainDiagnose(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/domains/{id}/diagnose")
		return
	}
	var in struct {
		Window string   `json:"window"`
		Failed []string `json:"failed"`
	}
	_ = readJSON(r, &in)
	if len(in.Failed) > 0 {
		gap, err := s.Factory.Diagnose(domainID, in.Failed)
		writeResult(w, gap, err)
		return
	}
	gaps, err := s.Factory.MineGaps(domainID, in.Window)
	writeResult(w, map[string]any{"domain_id": domainID, "window": in.Window, "gaps": gaps}, err)
}
