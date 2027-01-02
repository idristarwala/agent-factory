package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func (s *Server) generality(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListGenerality()
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/generality")
		return
	}
	if err := s.requireOwnerOrPolicy(r, "generality writes require owner or policy authority"); err != nil {
		writeErr(w, err)
		return
	}
	var in engine.GeneralityRequest
	if r.Body != nil && r.ContentLength != 0 {
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
	}
	report, err := s.fac(r).RunGeneralityEval(in)
	writeResult(w, report, err)
}

func (s *Server) generalityByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/generality/"), "/")
	report, err := s.fac(r).GetGenerality(id)
	writeResult(w, report, err)
}

func (s *Server) learningCurves(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListLearningCurves()
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/learning-curves")
		return
	}
	if err := s.requireOwnerOrPolicy(r, "learning-curve writes require owner or policy authority"); err != nil {
		writeErr(w, err)
		return
	}
	var in engine.LearningCurveRequest
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	in.OutputRoot = s.AllowedRoot
	report, err := s.fac(r).RunLearningCurveReplay(in)
	writeResult(w, report, err)
}

func (s *Server) learningCurveByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/learning-curves/"), "/")
	if id := r.PathValue("id"); id != "" {
		path = id
	}
	if strings.HasSuffix(path, "/resume") {
		s.resumeLearningCurveID(w, r, strings.TrimSuffix(path, "/resume"))
		return
	}
	report, err := s.fac(r).GetLearningCurve(path)
	writeResult(w, report, err)
}

func (s *Server) resumeLearningCurve(w http.ResponseWriter, r *http.Request) {
	s.resumeLearningCurveID(w, r, r.PathValue("id"))
}

func (s *Server) resumeLearningCurveID(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/learning-curves/{id}/resume")
		return
	}
	id = strings.Trim(id, "/")
	report, err := s.fac(r).RunLearningCurveReplay(engine.LearningCurveRequest{ResumeID: id})
	writeResult(w, report, err)
}
