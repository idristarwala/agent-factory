package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
)

func (s *Server) outcomes(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.Factory.ListOutcomes(r.URL.Query().Get("domain_id"))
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
	rec, err := s.Factory.RecordOutcome(actor(r).ID, in)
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
	rows, err := s.Factory.RecordOutcomeBatch(actor(r).ID, items)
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
	rows, err := s.Factory.PullOutcomes(in.DomainID, actor(r).ID)
	writeResult(w, rows, err)
}

func (s *Server) predictions(w http.ResponseWriter, r *http.Request) {
	rows, err := s.Factory.ListPredictions(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) liveCalibration(w http.ResponseWriter, r *http.Request) {
	report, err := s.Factory.ForecastCalibration(r.URL.Query().Get("domain_id"))
	writeResult(w, report, err)
}

func (s *Server) backtests(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		rows, err := s.Factory.ListPointInTimeBacktests(r.URL.Query().Get("domain_id"))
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
	report, err := s.Factory.RunPointInTimeBacktest(in)
	writeResult(w, report, err)
}

func (s *Server) backtestByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/backtests/"), "/")
	if path == "rolling" {
		s.rollingBacktest(w, r)
		return
	}
	report, err := s.Factory.GetPointInTimeBacktest(path)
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
	report, err := s.Factory.RunRollingOriginBacktest(in.DomainID, in.Horizon, in.Cutoffs)
	writeResult(w, report, err)
}
