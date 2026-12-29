package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

func (s *Server) toolTrust(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListToolTrust(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) toolTierChanges(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListTierChanges(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) recordToolOutcome(w http.ResponseWriter, r *http.Request) {
	var in struct {
		DomainID string `json:"domain_id"`
		AgentID  string `json:"agent_id"`
		ToolName string `json:"tool_name"`
		Outcome  string `json:"outcome"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	got, err := s.fac(r).RecordToolOutcome(in.DomainID, in.AgentID, in.ToolName, in.Outcome)
	writeResult(w, got, err)
}

func (s *Server) domainToolTiers(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	rows, err := s.fac(r).ListToolTrust(id)
	writeResult(w, rows, err)
}

func (s *Server) criticReviews(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListCriticReviews(r.URL.Query().Get("case_id"))
	writeResult(w, rows, err)
}

func (s *Server) criticReviewByID(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	got, err := s.fac(r).GetCriticReview(id)
	writeResult(w, got, err)
}

func (s *Server) approveCriticReview(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	got, err := s.fac(r).ApproveCriticReview(id, actor(r).ID)
	writeResult(w, got, err)
}

func (s *Server) reviewProposedAction(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CaseID   string         `json:"case_id"`
		ActionID string         `json:"action_id"`
		ToolName string         `json:"tool_name"`
		Plan     string         `json:"plan"`
		Content  map[string]any `json:"content"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	fac := s.fac(r)
	c, err := fac.CaseForCritic(in.CaseID)
	if err != nil {
		writeErr(w, err)
		return
	}
	d, err := fac.DomainForCritic(c.DomainID)
	if err != nil {
		writeErr(w, err)
		return
	}
	action := model.Action{ID: in.ActionID, CaseID: c.ID, DomainID: d.ID, Content: in.Content, Target: in.ToolName}
	if in.ActionID != "" {
		if loaded, loadErr := fac.ActionForCritic(in.ActionID); loadErr == nil {
			action = loaded
		}
	}
	got, err := fac.ReviewProposedAction(c, d, action, in.Content, in.ToolName, in.Plan)
	writeResult(w, got, err)
}
