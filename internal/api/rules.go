package api

import (
	"net/http"
	"strings"
)

// domainRules serves /api/domains/{id}/rules and /api/domains/{id}/rules/learn.
func (s *Server) domainRules(w http.ResponseWriter, r *http.Request, domainID string, rest []string) {
	switch {
	case len(rest) == 0 && r.Method == http.MethodGet:
		rules, err := s.fac(r).ListRules(domainID)
		writeResult(w, rules, err)
	case len(rest) == 0 && r.Method == http.MethodPost:
		var in struct {
			Statement string `json:"statement"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		rule, err := s.fac(r).SupplyRule(r.Context(), domainID, actor(r).ID, in.Statement)
		writeResult(w, rule, err)
	case len(rest) == 1 && rest[0] == "learn" && r.Method == http.MethodPost:
		err := s.fac(r).StartLearning(domainID, actor(r).ID)
		writeResult(w, map[string]any{"domain_id": domainID, "status": "learning"}, err)
	default:
		writeMethod(w, "GET or POST /api/domains/{id}/rules, POST /api/domains/{id}/rules/learn")
	}
}

func (s *Server) approveRule(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Reason string `json:"reason"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	rule, err := s.fac(r).ApproveRule(strings.TrimSpace(r.PathValue("id")), actor(r).ID, in.Reason)
	writeResult(w, rule, err)
}

func (s *Server) pauseRule(w http.ResponseWriter, r *http.Request) {
	rule, err := s.fac(r).PauseRule(strings.TrimSpace(r.PathValue("id")), actor(r).ID)
	writeResult(w, rule, err)
}
