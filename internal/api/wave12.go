package api

import (
	"net/http"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func (s *Server) drift(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/drift")
		return
	}
	if r.URL.Query().Get("attribution") == "1" || r.URL.Query().Get("leave_one_out") == "1" {
		s.driftAttribution(w, r)
		return
	}
	rows, err := s.Factory.ListDriftMetrics(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) driftAttribution(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/drift/attribution")
		return
	}
	domainID := r.URL.Query().Get("domain_id")
	if domainID == "" {
		writeErr(w, errs.Refuse("domain_id is required"))
		return
	}
	rows, err := s.Factory.LeaveOneOutDrift(domainID)
	writeResult(w, rows, err)
}

func (s *Server) circuitBreakers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/circuit-breakers")
		return
	}
	rows, err := s.Factory.ListCircuitBreakers(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) notifications(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/notifications")
		return
	}
	rows, err := s.Factory.ListOwnerNotifications(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) gaps(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/gaps")
		return
	}
	rows, err := s.Factory.ListGaps(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) gapByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/gaps/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix == "draft" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/gaps/{id}/draft")
			return
		}
		var in struct {
			Kind string `json:"kind"`
		}
		_ = readJSON(r, &in)
		result, err := s.Factory.DraftFromGap(id, actor(r).ID, in.Kind)
		writeResult(w, result, err)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/gaps/{id}")
		return
	}
	writeJSON(w, 200, s.Factory.Explain(id))
}

func (s *Server) checkBacktest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/checks/backtest")
		return
	}
	var in struct {
		DomainID string         `json:"domain_id"`
		DraftID  string         `json:"check_draft_id"`
		Check    map[string]any `json:"check"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	if in.DraftID != "" {
		report, err := s.Factory.BacktestCheckDraft(in.DraftID)
		writeResult(w, report, err)
		return
	}
	report, err := s.Factory.BacktestCheck(in.DomainID, in.Check)
	writeResult(w, report, err)
}

func (s *Server) checkDrafts(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/check-drafts")
		return
	}
	rows, err := s.Factory.ListCheckDrafts(r.URL.Query().Get("domain_id"))
	writeResult(w, rows, err)
}

func (s *Server) checkDraftByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/check-drafts/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix == "confirm" {
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/check-drafts/{id}/confirm")
			return
		}
		cfg, err := s.Factory.ConfirmCheckDraft(id, actor(r).ID)
		writeResult(w, cfg, err)
		return
	}
	if suffix == "backtest" {
		if r.Method != http.MethodPost && r.Method != http.MethodGet {
			writeMethod(w, "POST /api/check-drafts/{id}/backtest")
			return
		}
		report, err := s.Factory.BacktestCheckDraft(id)
		writeResult(w, report, err)
		return
	}
	writeJSON(w, 200, s.Factory.Explain(id))
}

func (s *Server) replayProgress(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/lessons/replay-progress")
		return
	}
	lessonID := r.URL.Query().Get("lesson_id")
	if lessonID == "" {
		writeErr(w, errs.Refuse("lesson_id is required"))
		return
	}
	progress, err := s.Factory.ReplayProgressFor(lessonID)
	writeResult(w, progress, err)
}

func (s *Server) mcpOAuthStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/mcp/oauth/start")
		return
	}
	var in struct {
		DomainID    string `json:"domain_id"`
		Server      string `json:"server"`
		RedirectURL string `json:"redirect_url"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, err)
		return
	}
	result, err := s.Factory.StartMCPOAuth(in.DomainID, in.Server, in.RedirectURL)
	if err == nil {
		if state, _ := result["state"].(string); state != "" {
			http.SetCookie(w, s.mcpOAuthStateCookie(r, state, 10*time.Minute))
		}
	}
	writeResult(w, result, err)
}

const mcpOAuthStateCookieName = "agent_factory_mcp_oauth_state"

func (s *Server) mcpOAuthStateCookie(r *http.Request, value string, ttl time.Duration) *http.Cookie {
	secure := s.requestProto(r) == "https"
	return &http.Cookie{
		Name:     mcpOAuthStateCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   int(ttl.Seconds()),
	}
}

func (s *Server) mcpOAuthCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/mcp/oauth/callback")
		return
	}
	state := r.URL.Query().Get("state")
	cookie, cookieErr := r.Cookie(mcpOAuthStateCookieName)
	if cookieErr != nil || cookie.Value == "" || cookie.Value != state {
		writeErr(w, errs.Refuse("MCP OAuth state is not bound to this browser"))
		return
	}
	http.SetCookie(w, s.mcpOAuthStateCookie(r, "", -time.Minute))
	result, err := s.Factory.FinishMCPOAuth(state, r.URL.Query().Get("code"))
	writeResult(w, result, err)
}

func (s *Server) domainDiagnose(w http.ResponseWriter, r *http.Request, domainID string) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/domains/{id}/diagnose")
		return
	}
	var in struct {
		Window string   `json:"window"`
		Failed []string `json:"failed"`
	}
	_ = readJSON(r, &in)
	if len(in.Failed) > 0 {
		gap, err := s.Factory.Diagnose(domainID, in.Failed)
		writeResult(w, gap, err)
		return
	}
	gaps, err := s.Factory.MineGaps(domainID, in.Window)
	writeResult(w, map[string]any{"domain_id": domainID, "window": in.Window, "gaps": gaps}, err)
}
