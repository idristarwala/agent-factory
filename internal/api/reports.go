package api

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/reports"
)

func writeHTML(w http.ResponseWriter, html string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; img-src data:; base-uri 'none'; form-action 'none'")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, html)
}

func (s *Server) renderReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/reports/render")
		return
	}
	var in struct {
		Kind string          `json:"kind"`
		Data json.RawMessage `json:"data"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 2<<20))
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := json.Unmarshal(raw, &in); err != nil {
		writeErr(w, err)
		return
	}
	payload := in.Data
	if len(payload) == 0 {
		payload = raw
	}
	html, err := reports.RenderJSON(in.Kind, payload)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeHTML(w, html)
}

func reportPathID(r *http.Request, prefix string) string {
	if id := strings.TrimSpace(r.PathValue("id")); id != "" {
		return id
	}
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, prefix), "/")
	id, _, _ := strings.Cut(path, "/")
	return id
}

func (s *Server) findingReport(w http.ResponseWriter, r *http.Request) {
	s.writeFindingHTML(w, r, reportPathID(r, "/api/findings/"))
}

func (s *Server) patternReport(w http.ResponseWriter, r *http.Request) {
	s.writeFindingHTML(w, r, reportPathID(r, "/api/patterns/"))
}

func (s *Server) writeFindingHTML(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET report")
		return
	}
	id = strings.TrimSpace(id)
	if id == "" {
		writeErr(w, errs.NewNotFound("finding"))
		return
	}
	view, err := s.fac(r).GetPatternReview(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	raw, err := json.Marshal(view)
	if err != nil {
		writeErr(w, err)
		return
	}
	report, err := reports.ParseFinding(raw)
	if err != nil {
		writeErr(w, err)
		return
	}
	report.Epic = attachSubjectDone(s.fac(r), report.Epic, "finding", id)
	html, err := reports.RenderFinding(report)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeHTML(w, html)
}

func (s *Server) scorecardReport(w http.ResponseWriter, r *http.Request) {
	version := strings.TrimSpace(r.URL.Query().Get("version"))
	if version == "" {
		version = "latest"
	}
	s.writeScorecardHTML(w, r, version)
}

func (s *Server) scorecardReportByVersion(w http.ResponseWriter, r *http.Request) {
	version := strings.TrimSpace(r.PathValue("version"))
	s.writeScorecardHTML(w, r, version)
}

func (s *Server) writeScorecardHTML(w http.ResponseWriter, r *http.Request, version string) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET scorecard report")
		return
	}
	if err := confine.SafeSegment(strings.TrimPrefix(version, "v")); err != nil {
		writeErr(w, err)
		return
	}
	card, err := engine.LoadProveItScorecard(version)
	if err != nil {
		writeJSON(w, 404, map[string]any{"error": err.Error()})
		return
	}
	raw, err := json.Marshal(card)
	if err != nil {
		writeErr(w, err)
		return
	}
	html, err := reports.RenderJSON(reports.KindScorecard, raw)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeHTML(w, html)
}

func (s *Server) evaluationReport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/evaluations/{id}/report")
		return
	}
	run, err := s.fac(r).GetEvalRun(r.PathValue("id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	raw, err := json.Marshal(run)
	if err != nil {
		writeErr(w, err)
		return
	}
	report, err := reports.ParseRun(raw)
	if err != nil {
		writeErr(w, err)
		return
	}
	report.Epic = attachSubjectDone(s.fac(r), report.Epic, "evaluation", run.ID)
	html, err := reports.RenderRun(report)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeHTML(w, html)
}

func (s *Server) investigationReport(w http.ResponseWriter, r *http.Request, id string) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/investigations/{id}/report")
		return
	}
	run, err := s.fac(r).GetInvestigation(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	raw, err := json.Marshal(run)
	if err != nil {
		writeErr(w, err)
		return
	}
	report, err := reports.ParseRun(raw)
	if err != nil {
		writeErr(w, err)
		return
	}
	if run.DoneEvaluationID != "" {
		if eval, evalErr := s.fac(r).GetDoneEvaluation(run.DoneEvaluationID); evalErr == nil {
			report.Epic = reports.AttachDoneEvaluation(report.Epic, eval)
		}
	} else {
		report.Epic = attachSubjectDone(s.fac(r), report.Epic, "investigation", run.ID)
	}
	html, err := reports.RenderRun(report)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeHTML(w, html)
}

func attachSubjectDone(f *engine.Factory, epic reports.EpicFields, kind, id string) reports.EpicFields {
	if f == nil {
		return epic
	}
	rows, err := f.ListDoneEvaluations(kind, id)
	if err != nil || len(rows) == 0 {
		return epic
	}
	return reports.AttachDoneEvaluation(epic, rows[len(rows)-1])
}
