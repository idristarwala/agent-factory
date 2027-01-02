package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) investigations(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.fac(r).ListInvestigations(r.URL.Query().Get("domain_id"))
		for i := range rows {
			rows[i] = withoutSealedRows(rows[i])
		}
		writeResult(w, rows, err)
	case http.MethodPost:
		if err := s.requireOwnerOrPolicy(r, "investigations require owner or policy authority"); err != nil {
			writeErr(w, err)
			return
		}
		var in engine.InvestigationRequest
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		run, err := s.fac(r).StartInvestigationContext(r.Context(), in)
		writeResult(w, withoutSealedRows(run), err)
	default:
		writeMethod(w, "GET or POST /api/investigations")
	}
}

// withoutSealedRows leaves out the rows that were kept back to check the findings,
// and the rows that wait for the intake. Agents read this API too.
func withoutSealedRows(run model.InvestigationRun) model.InvestigationRun {
	run.HoldoutRecords, run.IntakeRecords = nil, nil
	return run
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
		run, err := s.fac(r).CancelInvestigation(id)
		writeResult(w, withoutSealedRows(run), err)
	case "results":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/results")
			return
		}
		rows, err := s.fac(r).InvestigationResults(id)
		writeResult(w, rows, err)
	case "report":
		s.investigationReport(w, r, id)
	case "findings":
		if r.Method == http.MethodGet {
			rows, err := s.fac(r).ListInvestigationFindings(id)
			writeResult(w, rows, err)
			return
		}
		if r.Method != http.MethodPost {
			writeMethod(w, "GET or POST /api/investigations/{id}/findings")
			return
		}
		var in struct {
			Kind            string `json:"kind"`
			Body            string `json:"body"`
			TargetFindingID string `json:"target_finding_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		row, err := s.fac(r).ChallengeInvestigationFinding(id, actor(r).ID, in.TargetFindingID, in.Kind, in.Body)
		writeResult(w, row, err)
	case "hypotheses":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/hypotheses")
			return
		}
		run, err := s.fac(r).GetInvestigation(id)
		if err != nil {
			writeErr(w, err)
			return
		}
		rows, err := s.fac(r).ListHypotheses(run.DomainID, id)
		writeResult(w, rows, err)
	case "tree":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/tree")
			return
		}
		tree, err := s.fac(r).InvestigationTree(id)
		writeResult(w, tree, err)
	case "rounds":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/rounds")
			return
		}
		rows, err := s.fac(r).ListInvestigationRounds(id)
		writeResult(w, rows, err)
	case "partitions":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/partitions")
			return
		}
		rows, err := s.fac(r).ListInvestigationPartitions(id)
		writeResult(w, rows, err)
	case "traces":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}/traces")
			return
		}
		rows, err := s.fac(r).ListDiscoveryTraces(id)
		writeResult(w, rows, err)
	default:
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/investigations/{id}")
			return
		}
		run, err := s.fac(r).GetInvestigation(id)
		writeResult(w, withoutSealedRows(run), err)
	}
}

func (s *Server) hypotheses(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/hypotheses")
		return
	}
	rows, err := s.fac(r).ListHypotheses(r.URL.Query().Get("domain_id"), r.URL.Query().Get("investigation_id"))
	writeResult(w, rows, err)
}

func (s *Server) dataRequests(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/data-requests")
		return
	}
	rows, err := s.fac(r).ListDataRequests(r.URL.Query().Get("domain_id"), r.URL.Query().Get("investigation_id"))
	writeResult(w, rows, err)
}
