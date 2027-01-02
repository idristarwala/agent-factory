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
		Goal          string                      `json:"goal"`
		DomainID      string                      `json:"domain_id"`
		Cases         []map[string]any            `json:"cases"`
		AnswerColumn  string                      `json:"answer_column"`
		Rules         []string                    `json:"rules"`
		Answers       map[string]string           `json:"answers"`
		MaxRounds     int                         `json:"max_rounds"`
		MaxAgents     int                         `json:"max_agents"`
		Team          engine.TeamLimits           `json:"team_limits"`
		MinSkill      float64                     `json:"min_skill"`
		TimeField     string                      `json:"time_field"`
		SplitBy       string                      `json:"split_by"`
		Governance    string                      `json:"governance_mode"`
		SpendingLimit *float64                    `json:"spending_limit"`
		Unlimited     bool                        `json:"unlimited_spending"`
		MaxTokens     *int                        `json:"max_tokens"`
		Mode          string                      `json:"mode"`
		Datasets      map[string][]map[string]any `json:"datasets"`
		Records       []map[string]any            `json:"records"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	req := engine.BuildSwarmInput{
		Goal: in.Goal, DomainID: in.DomainID, Rules: in.Rules, Answers: in.Answers, ActorID: actor(r).ID,
		MaxRounds: in.MaxRounds, MaxAgents: in.MaxAgents, Team: in.Team, MinSkill: in.MinSkill, TimeField: in.TimeField, SplitBy: in.SplitBy, Governance: in.Governance,
		UnlimitedSpending: in.Unlimited, Mode: in.Mode, Datasets: in.Datasets, Records: in.Records,
	}
	if err := in.Team.Check(); err != nil {
		writeErr(w, errs.Refuse(err.Error()))
		return
	}
	if in.SpendingLimit != nil {
		if err := engine.CheckBuildSpendingLimit(*in.SpendingLimit); err != nil {
			writeErr(w, errs.Refuse(err.Error()))
			return
		}
		req.SpendingLimit = *in.SpendingLimit
	}
	if in.MaxTokens != nil {
		if err := engine.CheckBuildTokenLimit(*in.MaxTokens); err != nil {
			writeErr(w, errs.Refuse(err.Error()))
			return
		}
		req.MaxTokens = *in.MaxTokens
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

// spending serves /api/domains/{id}/spending: what a domain spent, and its limit.
func (s *Server) spending(w http.ResponseWriter, r *http.Request, domainID string) {
	switch r.Method {
	case http.MethodGet:
		spending, err := s.fac(r).Spending(domainID)
		writeResult(w, spending, err)
	case http.MethodPost:
		var in struct {
			Limit     float64 `json:"spending_limit"`
			Unlimited bool    `json:"unlimited_spending"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		spending, err := s.fac(r).SetSpending(domainID, actor(r).ID, in.Limit, in.Unlimited)
		writeResult(w, spending, err)
	default:
		writeMethod(w, "GET or POST /api/domains/{id}/spending")
	}
}

// pastAnswers serves /api/domains/{id}/past-answers: the past answers the
// evidence contradicts, and a person's choice about one of them.
func (s *Server) pastAnswers(w http.ResponseWriter, r *http.Request, domainID string) {
	switch r.Method {
	case http.MethodGet:
		checks, err := s.fac(r).PastAnswers(domainID)
		writeResult(w, checks, err)
	case http.MethodPost:
		var in struct {
			CaseID string `json:"case_id"`
			Choice string `json:"choice"`
			Answer any    `json:"answer"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		check, err := s.fac(r).SettlePastAnswer(domainID, in.CaseID, actor(r).ID, in.Choice, in.Answer)
		writeResult(w, check, err)
	default:
		writeMethod(w, "GET or POST /api/domains/{id}/past-answers")
	}
}
