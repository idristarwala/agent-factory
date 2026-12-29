package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func (s *Server) triageRuns(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListTriageRuns(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/triage")
		return
	}
	if err := s.requireOwnerOrPolicy(r, "triage runs require owner or policy authority"); err != nil {
		writeErr(w, err)
		return
	}
	var in engine.TriageRequest
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	run, err := s.fac(r).RunTriage(in)
	writeResult(w, run, err)
}

func (s *Server) triageRunByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	run, err := s.fac(r).GetTriageRun(id)
	writeResult(w, run, err)
}

func (s *Server) intakeRecords(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListIntakes(r.URL.Query().Get("domain_id"), r.URL.Query().Get("status"))
	writeResult(w, rows, err)
}

func (s *Server) intakeByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if r.Method == http.MethodGet {
		rec, err := s.fac(r).GetIntake(id)
		writeResult(w, rec, err)
		return
	}
	writeMethod(w, "GET /api/intake/{id}")
}

func (s *Server) confirmIntake(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in engine.IntakeConfirmInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	in.ActorID = actor(r).ID
	rec, err := s.fac(r).ConfirmIntake(id, in)
	writeResult(w, rec, err)
}

func (s *Server) caseIntake(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rec, err := s.fac(r).GetSubjectIntake("case", id)
	writeResult(w, rec, err)
}
