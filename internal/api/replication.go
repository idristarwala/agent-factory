package api

import (
	"net/http"
	"strings"
)

func (s *Server) replications(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListReplicationGates(r.URL.Query().Get("subject_kind"), r.URL.Query().Get("subject_id"))
	writeResult(w, rows, err)
}

func (s *Server) replicationByID(w http.ResponseWriter, r *http.Request) {
	got, err := s.fac(r).GetReplicationGate(strings.TrimSpace(r.PathValue("id")))
	writeResult(w, got, err)
}

func (s *Server) evaluatorLocks(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListEvaluatorLocks(r.URL.Query().Get("run_kind"))
	writeResult(w, rows, err)
}

func (s *Server) evaluatorLockByID(w http.ResponseWriter, r *http.Request) {
	got, err := s.fac(r).GetEvaluatorLock(strings.TrimSpace(r.PathValue("id")))
	writeResult(w, got, err)
}
