package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) validateDoneCriteria(w http.ResponseWriter, r *http.Request) {
	var in model.DoneCriteria
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	normalized, err := engine.ValidateDoneCriteria(in)
	writeResult(w, normalized, err)
}

func (s *Server) doneEvaluations(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Factory.ListDoneEvaluations(r.URL.Query().Get("subject_kind"), r.URL.Query().Get("subject_id"))
	writeResult(w, rows, err)
}

func (s *Server) doneEvaluationByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	got, err := s.Factory.GetDoneEvaluation(id)
	writeResult(w, got, err)
}

func (s *Server) evaluateCaseDone(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	got, err := s.Factory.EvaluateCaseDone(id)
	writeResult(w, got, err)
}
