package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

func (s *Server) listSwarmBuilds(w http.ResponseWriter, r *http.Request) {
	rows, err := s.fac(r).ListSwarmBuilds(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) swarmBuild(w http.ResponseWriter, r *http.Request) {
	build, err := s.fac(r).GetSwarmBuild(strings.TrimSpace(r.PathValue("id")))
	writeResult(w, build, err)
}

// startSwarmBuild returns at once; the build record shows progress.
func (s *Server) startSwarmBuild(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Goal          string            `json:"goal"`
		DomainID      string            `json:"domain_id"`
		Cases         []map[string]any  `json:"cases"`
		AnswerColumn  string            `json:"answer_column"`
		Rules         []string          `json:"rules"`
		Answers       map[string]string `json:"answers"`
		MaxRounds     int               `json:"max_rounds"`
		MaxAgents     int               `json:"max_agents"`
		SpendingLimit *float64          `json:"spending_limit"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	req := engine.BuildSwarmInput{
		Goal: in.Goal, DomainID: in.DomainID, Rules: in.Rules, Answers: in.Answers, ActorID: actor(r).ID,
		MaxRounds: in.MaxRounds, MaxAgents: in.MaxAgents,
	}
	if in.SpendingLimit != nil {
		if err := engine.CheckBuildSpendingLimit(*in.SpendingLimit); err != nil {
			writeErr(w, errs.Refuse(err.Error()))
			return
		}
		req.SpendingLimit = *in.SpendingLimit
	}
	if len(in.Cases) > 0 {
		cases, err := engine.PastCases(in.Cases, in.AnswerColumn)
		if err != nil {
			writeErr(w, errs.Refuse(err.Error()))
			return
		}
		req.Cases = cases
	}
	build, err := s.fac(r).StartSwarmBuild(req)
	writeResult(w, build, err)
}

func (s *Server) improveSwarm(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/domains/{id}/improve")
		return
	}
	build, err := s.fac(r).StartSwarmImprove(domainID, actor(r).ID)
	writeResult(w, build, err)
}
