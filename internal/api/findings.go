package api

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) findings(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListFindings(r.URL.Query().Get("domain_id"), r.URL.Query().Get("status"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/findings")
		return
	}
	var in engine.FindingInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.IdempotencyKey == "" {
		in.IdempotencyKey = strings.TrimSpace(r.Header.Get("Idempotency-Key"))
	}
	finding, err := s.fac(r).SubmitFinding(actor(r).ID, in)
	writeResult(w, finding, err)
}

func (s *Server) findingByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/findings/"), "/")
	if strings.HasSuffix(id, "/report") {
		s.writeFindingHTML(w, r, strings.TrimSuffix(id, "/report"))
		return
	}
	if id == "" {
		writeMethod(w, "GET /api/findings/{id}")
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/findings/{id}")
		return
	}
	finding, err := s.fac(r).GetFinding(id)
	writeResult(w, finding, err)
}

func (s *Server) patternList(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/patterns")
		return
	}
	minConf, _ := strconv.ParseFloat(r.URL.Query().Get("min_confidence"), 64)
	rows, err := s.fac(r).ListPatternReviews(r.URL.Query().Get("domain_id"), r.URL.Query().Get("status"), r.URL.Query().Get("since"), minConf)
	if r.URL.Query().Get("sort") == "impact" {
		engine.RankPatternsByImpact(rows)
	}
	writeResult(w, rows, err)
}

func (s *Server) patternAlerts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/pattern-alerts")
		return
	}
	rows, err := s.fac(r).ListPatternAlerts(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) patternAlertByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/pattern-alerts/"), "/")
	parts := strings.Split(path, "/")
	if parts[0] == "" {
		writeMethod(w, "POST /api/pattern-alerts/{id}/ack")
		return
	}
	if len(parts) == 2 && parts[1] == "ack" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/pattern-alerts/{id}/ack")
			return
		}
		alert, err := s.fac(r).AckPatternAlert(parts[0], actor(r).ID)
		writeResult(w, alert, err)
		return
	}
	writeMethod(w, "POST /api/pattern-alerts/{id}/ack")
}

func (s *Server) patternMonitor(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/patterns/monitor")
		return
	}
	rows, err := s.fac(r).MonitorConfirmedPatterns()
	writeResult(w, rows, err)
}

func writePausedTurn(w http.ResponseWriter, err error) bool {
	paused, ok := engine.IsPausedTurn(err)
	if !ok {
		if typed, ok := err.(model.PausedTurnError); ok {
			paused = typed
		} else {
			return false
		}
	}
	writeJSON(w, http.StatusConflict, map[string]any{
		"error": paused.Error(), "paused": true, "deferred_id": paused.DeferredID,
		"kind": paused.Kind, "status": paused.Status, "resolve": paused.Resolve, "queued": false,
		"case_id": paused.CaseID,
	})
	return true
}
