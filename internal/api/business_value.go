package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

func (s *Server) businessValue(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListBusinessValueRuns(r.URL.Query().Get("dataset_id"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/business-value")
		return
	}
	var in engine.BusinessValueInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rec, err := s.fac(r).ScoreBusinessValue(actor(r).ID, in)
	writeResult(w, rec, err)
}

func (s *Server) businessValueByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/business-value/"), "/")
	if id == "" || r.Method != http.MethodGet {
		writeMethod(w, "GET /api/business-value/{id}")
		return
	}
	rec, err := s.fac(r).GetBusinessValueRun(id)
	writeResult(w, rec, err)
}

func (s *Server) publicSubmissions(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListPublicSubmissions(r.URL.Query().Get("benchmark"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/benchmarks/submissions")
		return
	}
	if err := s.requireOwnerOrPolicy(r, "benchmark submission writes require owner or policy authority"); err != nil {
		writeErr(w, err)
		return
	}
	var in engine.PublicSubmissionInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if strings.TrimSpace(in.OutDir) == "" {
		if strings.TrimSpace(s.AllowedRoot) == "" {
			writeErr(w, errs.NewForbidden("HTTP path loads require AGENT_FACTORY_ALLOWED_ROOT; send an inline payload"))
			return
		}
		in.OutDir = s.AllowedRoot
	}
	confined, confErr := confine.PathForWrite(s.AllowedRoot, in.OutDir)
	if confErr != nil {
		writeErr(w, confineWriteError(confErr))
		return
	}
	in.OutDir, in.OutputRoot = confined, s.AllowedRoot
	rec, err := s.fac(r).PreparePublicSubmission(actor(r).ID, in)
	writeResult(w, rec, err)
}

func (s *Server) publicSubmissionByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/benchmarks/submissions/"), "/")
	parts := strings.Split(path, "/")
	if parts[0] == "" {
		writeMethod(w, "GET /api/benchmarks/submissions/{id}")
		return
	}
	if len(parts) == 2 && parts[1] == "status" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/benchmarks/submissions/{id}/status")
			return
		}
		var body struct {
			Status string `json:"status"`
			Link   string `json:"link"`
		}
		if err := readJSON(r, &body); err != nil {
			writeErr(w, err)
			return
		}
		rec, err := s.fac(r).RecordPublicSubmissionStatus(parts[0], body.Status, body.Link, actor(r).ID)
		writeResult(w, rec, err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/benchmarks/submissions/{id}")
		return
	}
	rec, err := s.fac(r).GetPublicSubmission(parts[0])
	writeResult(w, rec, err)
}

func (s *Server) publicSubmissionRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/benchmarks/status/refresh")
		return
	}
	out, err := s.fac(r).RefreshPublicSubmissionStatus()
	writeResult(w, out, err)
}

func (s *Server) challengePacks(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListChallengePacks()
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/challenges/packs")
		return
	}
	var body struct {
		Path        string `json:"path"`
		PrivateHold bool   `json:"private_holdout"`
	}
	if err := readJSON(r, &body); err != nil {
		writeErr(w, err)
		return
	}
	confined, confErr := confine.Path(s.AllowedRoot, body.Path)
	if confErr != nil {
		writeErr(w, confErr)
		return
	}
	rec, err := s.fac(r).IntakeChallengePack(actor(r).ID, confined, body.PrivateHold)
	writeResult(w, rec, err)
}

func (s *Server) challengePackByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/challenges/packs/"), "/")
	parts := strings.Split(path, "/")
	if parts[0] == "" {
		writeMethod(w, "GET /api/challenges/packs/{id}")
		return
	}
	if len(parts) == 2 && parts[1] == "evaluate" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/challenges/packs/{id}/evaluate")
			return
		}
		rec, err := s.fac(r).EvaluateChallengePack(parts[0])
		writeResult(w, rec, err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/challenges/packs/{id}")
		return
	}
	rec, err := s.fac(r).GetChallengePack(parts[0])
	writeResult(w, rec, err)
}

func (s *Server) challengePlan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/challenges/plan")
		return
	}
	out, err := s.fac(r).ChallengeEvalPlan()
	writeResult(w, out, err)
}
