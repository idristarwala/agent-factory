package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func (s *Server) outcomes(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListOutcomes(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/outcomes")
		return
	}
	var in engine.OutcomeInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rec, err := s.fac(r).RecordOutcome(actor(r).ID, in)
	writeResult(w, rec, err)
}

func (s *Server) outcomeBatch(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/outcomes/batch")
		return
	}
	var in struct {
		Outcomes []engine.OutcomeInput `json:"outcomes"`
		Items    []engine.OutcomeInput `json:"items"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	items := in.Outcomes
	if len(items) == 0 {
		items = in.Items
	}
	rows, err := s.fac(r).RecordOutcomeBatch(actor(r).ID, items)
	writeResult(w, rows, err)
}

func (s *Server) outcomePull(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/outcomes/pull")
		return
	}
	var in struct {
		DomainID string `json:"domain_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rows, err := s.fac(r).PullOutcomes(in.DomainID, actor(r).ID)
	writeResult(w, rows, err)
}

func (s *Server) predictions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListPredictions(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) liveCalibration(w http.ResponseWriter, r *http.Request) {
	report, err := s.fac(r).ForecastCalibration(r.URL.Query().Get("domain_id"))
	writeResult(w, report, err)
}

func (s *Server) backtests(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListPointInTimeBacktests(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/backtests")
		return
	}
	var in engine.PointInTimeRequest
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	report, err := s.fac(r).RunPointInTimeBacktest(in)
	writeResult(w, report, err)
}

func (s *Server) backtestByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/backtests/"), "/")
	if path == "rolling" {
		s.rollingBacktest(w, r)
		return
	}
	report, err := s.fac(r).GetPointInTimeBacktest(path)
	writeResult(w, report, err)
}

func (s *Server) rollingBacktest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/backtests/rolling")
		return
	}
	var in struct {
		DomainID string   `json:"domain_id"`
		Horizon  string   `json:"horizon"`
		Cutoffs  []string `json:"cutoffs"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	report, err := s.fac(r).RunRollingOriginBacktest(in.DomainID, in.Horizon, in.Cutoffs)
	writeResult(w, report, err)
}

func (s *Server) reassessLessons(w http.ResponseWriter, r *http.Request) {
	if err := s.requireOwnerOrPolicy(r, "lesson reassessment requires owner or policy authority"); err != nil {
		writeErr(w, err)
		return
	}
	var in struct {
		DomainID string `json:"domain_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rows, err := s.fac(r).ReassessLessons(in.DomainID)
	writeResult(w, rows, err)
}

func (s *Server) discoveryRuns(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DomainID string `json:"domain_id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	run, err := s.fac(r).StartDiscoveryRun(in.DomainID)
	writeResult(w, run, err)
}

func (s *Server) discoveryRunByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/discovery-runs/"), "/")
	parts := strings.Split(path, "/")
	if parts[0] == "" {
		writeMethod(w, "GET /api/discovery-runs/{id}")
		return
	}
	if len(parts) == 1 {
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/discovery-runs/{id}")
			return
		}
		run, err := s.fac(r).GetDiscoveryRun(parts[0])
		writeResult(w, run, err)
		return
	}
	switch parts[1] {
	case "hypotheses":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/discovery-runs/{id}/hypotheses")
			return
		}
		var in struct {
			Statement string  `json:"statement"`
			Status    string  `json:"status"`
			RawP      float64 `json:"raw_p"`
			Slice     string  `json:"slice"`
			LessonID  string  `json:"lesson_id"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		run, err := s.fac(r).RecordHypothesis(parts[0], in.Statement, in.Status, in.RawP, in.Slice, in.LessonID)
		writeResult(w, run, err)
	case "close":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/discovery-runs/{id}/close")
			return
		}
		run, err := s.fac(r).CloseDiscoveryRun(parts[0])
		writeResult(w, run, err)
	default:
		writeMethod(w, "GET /api/discovery-runs/{id}")
	}
}

func (s *Server) validatePattern(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DomainID         string               `json:"domain_id"`
		Statement        string               `json:"statement"`
		Slice            string               `json:"slice"`
		DiscoveryRunID   string               `json:"discovery_run_id"`
		DiscoveryCaseIDs []string             `json:"discovery_case_ids"`
		Baseline         map[string][]float64 `json:"baseline"`
		Candidate        map[string][]float64 `json:"candidate"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	pattern, err := s.fac(r).ValidatePattern(in.DomainID, in.Statement, in.Slice, in.DiscoveryRunID, in.DiscoveryCaseIDs, in.Baseline, in.Candidate)
	writeResult(w, pattern, err)
}

func (s *Server) patternByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/patterns/"), "/")
	parts := strings.Split(path, "/")
	if parts[0] == "" || parts[0] == "validate" {
		s.validatePattern(w, r)
		return
	}
	if parts[0] == "monitor" {
		s.patternMonitor(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "report" {
		s.patternReport(w, r)
		return
	}
	if len(parts) == 2 && parts[1] == "review" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/patterns/{id}/review")
			return
		}
		var in struct {
			Action string `json:"action"`
			Reason string `json:"reason"`
			Note   string `json:"note"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		view, err := s.fac(r).ReviewPattern(parts[0], actor(r).ID, in.Action, in.Reason, in.Note)
		writeResult(w, view, err)
		return
	}
	if len(parts) == 2 && parts[1] == "audit" {
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/patterns/{id}/audit")
			return
		}
		view, err := s.fac(r).GetPatternReview(parts[0])
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, 200, view.Audit)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/patterns/{id}")
		return
	}
	if view, err := s.fac(r).GetPatternReview(parts[0]); err == nil && view.ID != "" {
		writeJSON(w, 200, view)
		return
	}
	pattern, err := s.fac(r).GetPattern(parts[0])
	writeResult(w, pattern, err)
}

func (s *Server) domainHoldoutSplit(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		writeMethod(w, "GET /api/domains/{id}/holdout-split")
		return
	}
	split, err := s.fac(r).EnsureHoldoutSplit(domainID)
	writeResult(w, split, err)
}

func (s *Server) domainDiscoveryCases(w http.ResponseWriter, r *http.Request, domainID string, rest []string) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/domains/{id}/discovery-cases")
		return
	}
	if len(rest) > 0 && rest[0] != "" {
		c, err := s.fac(r).GetDiscoveryCase(domainID, rest[0])
		writeResult(w, c, err)
		return
	}
	rows, err := s.fac(r).ListDiscoveryCases(domainID)
	writeResult(w, rows, err)
}

func (s *Server) domainWave120(w http.ResponseWriter, r *http.Request, path string) bool {
	parts := strings.Split(path, "/")
	if len(parts) < 2 {
		return false
	}
	switch parts[1] {
	case "holdout-split":
		s.domainHoldoutSplit(w, r, parts[0])
		return true
	case "discovery-cases":
		s.domainDiscoveryCases(w, r, parts[0], parts[2:])
		return true
	default:
		return false
	}
}

func (s *Server) experimentReadouts(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.fac(r).ListExperimentReadouts(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
		return
	}
	if r.Method != http.MethodPost {
		writeMethod(w, "GET or POST /api/outcomes/experiments")
		return
	}
	var in engine.ExperimentReadoutInput
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rec, err := s.fac(r).RecordExperimentReadout(r.Context(), actor(r).ID, in)
	writeResult(w, rec, err)
}
