package api

import (
	"net/http"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func (s *Server) rollouts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListRollouts(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	var in engine.RolloutInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	got, err := s.fac(r).ProposeRollout(r.Context(), actor(r).ID, in)
	writeResult(w, got, err)
}

func (s *Server) startRollout(w http.ResponseWriter, r *http.Request) {
	got, err := s.fac(r).StartRollout(r.Context(), r.PathValue("id"), actor(r).ID)
	writeResult(w, got, err)
}

func (s *Server) observeRollout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Rows []map[string]any `json:"rows"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	got, err := s.fac(r).ObserveRollout(r.Context(), r.PathValue("id"), in.Rows)
	writeResult(w, got, err)
}

func (s *Server) stopRollout(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	got, err := s.fac(r).StopRollout(r.Context(), r.PathValue("id"), actor(r).ID, in.Reason)
	writeResult(w, got, err)
}
