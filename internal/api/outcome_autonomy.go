package api

import (
	"net/http"
)

func (s *Server) outcomeAutonomy(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/outcome-autonomy")
		return
	}
	report, err := s.fac(r).OutcomeAutonomyStatus(r.URL.Query().Get("domain_id"))
	writeResult(w, report, err)
}

func (s *Server) outcomeAutonomyTrust(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/outcome-autonomy/trust")
		return
	}
	rows, err := s.fac(r).ListFindingTypeTrust(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) outcomeAutonomyAudit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/outcome-autonomy/audit")
		return
	}
	rows, err := s.fac(r).ListOutcomeAudit(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) outcomeAutonomyTick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/outcome-autonomy/tick")
		return
	}
	var in struct {
		DomainID string `json:"domain_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.DomainID == "" {
		rows, err := s.fac(r).CloseAllOutcomeLoops()
		writeResult(w, rows, err)
		return
	}
	report, err := s.fac(r).CloseOutcomeLoop(in.DomainID)
	writeResult(w, report, err)
}

func (s *Server) outcomeAutonomyConfirm(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/outcome-autonomy/confirm")
		return
	}
	var in struct {
		DomainID    string `json:"domain_id"`
		FindingType string `json:"finding_type"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rec, err := s.fac(r).ConfirmFindingTrust(in.DomainID, in.FindingType, actor(r).ID)
	writeResult(w, rec, err)
}
