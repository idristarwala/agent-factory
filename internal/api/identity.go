package api

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/idristarwala/agent-factory/internal/auth"
	"github.com/idristarwala/agent-factory/internal/engine"
	"github.com/idristarwala/agent-factory/internal/errs"
	"github.com/idristarwala/agent-factory/internal/model"
)

const oidcStateCookieName = "agent_factory_oidc_state"

func (s *Server) oidcStateCookie(r *http.Request, value string, ttl time.Duration) *http.Cookie {
	secure := s.requestProto(r) == "https"
	return &http.Cookie{
		Name:     oidcStateCookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   secure,
		MaxAge:   int(ttl.Seconds()),
	}
}

func (s *Server) actors(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, 200, s.fac(r).ListActors())
	case http.MethodPost:
		var in model.Person
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		person, err := s.fac(r).UpsertActor(actor(r).ID, in)
		writeResult(w, person, err)
	default:
		writeMethod(w, "GET or POST /api/actors")
	}
}

func (s *Server) actorByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/actors/"), "/")
	if id == "" {
		s.actors(w, r)
		return
	}
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/actors/{id}")
		return
	}
	person, err := s.fac(r).GetActor(id)
	writeResult(w, person, err)
}

func (s *Server) tokens(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.fac(r).ListTokens(actor(r).ID, r.URL.Query().Get("actor_id"))
		writeResult(w, rows, err)
	case http.MethodPost:
		var in struct {
			ActorID   string   `json:"actor_id"`
			Name      string   `json:"name"`
			Scopes    []string `json:"scopes"`
			ExpiresAt string   `json:"expires_at"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if in.ActorID == "" {
			in.ActorID = actor(r).ID
		}
		if err := forbidWiderScopes(r, in.Scopes); err != nil {
			writeErr(w, err)
			return
		}
		tok, err := s.fac(r).IssueNamedToken(actor(r).ID, in.ActorID, in.Name, in.Scopes, in.ExpiresAt)
		writeResult(w, tok, err)
	default:
		writeMethod(w, "GET or POST /api/tokens")
	}
}

func (s *Server) tokenByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/tokens/"), "/")
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeMethod(w, "DELETE /api/tokens/{id}")
		return
	}
	tok, err := s.fac(r).RevokeToken(actor(r).ID, id)
	writeResult(w, tok, err)
}

func (s *Server) sessions(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/sessions")
		return
	}
	rows, err := s.fac(r).ListSessions(actor(r).ID, r.URL.Query().Get("actor_id"))
	writeResult(w, rows, err)
}

func (s *Server) sessionByID(w http.ResponseWriter, r *http.Request) {
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/sessions/"), "/")
	if r.Method != http.MethodDelete && r.Method != http.MethodPost {
		writeMethod(w, "DELETE /api/sessions/{id}")
		return
	}
	writeResult(w, map[string]any{"ok": true}, s.fac(r).RevokeSession(actor(r).ID, id))
}

func (s *Server) standingPermissions(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		rows, err := s.fac(r).ListStandingPermissions(r.URL.Query().Get("domain_id"))
		writeResult(w, rows, err)
	case http.MethodPost:
		var in struct {
			DomainID         string  `json:"domain_id"`
			CaseKind         string  `json:"case_kind"`
			Action           string  `json:"action"`
			ConfigurationMin int     `json:"configuration_min"`
			ConfigurationMax int     `json:"configuration_max"`
			MaxAmount        float64 `json:"max_amount"`
			EndsAt           string  `json:"ends_at"`
			ErrorLimit       float64 `json:"error_limit"`
		}
		if err := readJSON(r, &in); err != nil {
			writeErr(w, err)
			return
		}
		if in.CaseKind == "" {
			in.CaseKind = "*"
		}
		if in.Action == "" {
			in.Action = "act"
		}
		perm, err := s.fac(r).GrantStanding(actor(r).ID, in.DomainID, in.CaseKind, in.Action, in.ConfigurationMin, in.ConfigurationMax, in.MaxAmount, in.EndsAt, in.ErrorLimit)
		writeResult(w, perm, err)
	default:
		writeMethod(w, "GET or POST /api/standing-permissions")
	}
}

func (s *Server) standingPermissionByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/standing-permissions/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	switch suffix {
	case "":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/standing-permissions/{id}")
			return
		}
		budget, err := s.fac(r).StandingBudget(id)
		writeResult(w, budget, err)
	case "withdraw":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/standing-permissions/{id}/withdraw")
			return
		}
		perm, err := s.fac(r).WithdrawStanding(id, actor(r).ID)
		writeResult(w, perm, err)
	case "extend":
		if r.Method != http.MethodPost {
			writeMethod(w, "POST /api/standing-permissions/{id}/extend")
			return
		}
		perm, err := s.fac(r).ExtendFreedom(id, actor(r).ID)
		writeResult(w, perm, err)
	case "budget":
		if r.Method != http.MethodGet {
			writeMethod(w, "GET /api/standing-permissions/{id}/budget")
			return
		}
		budget, err := s.fac(r).StandingBudget(id)
		writeResult(w, budget, err)
	default:
		writeMethod(w, "GET /api/standing-permissions/{id}")
	}
}

func (s *Server) reviewQueue(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/review/queue")
		return
	}
	rows, err := s.fac(r).ReviewQueue(actor(r).ID, r.URL.Query().Get("domain_id"), r.URL.Query().Get("skill"))
	writeResult(w, rows, err)
}

func (s *Server) calibration(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/review/calibration")
		return
	}
	report, err := s.fac(r).CalibrationReport(r.URL.Query().Get("domain_id"))
	writeResult(w, report, err)
}

func (s *Server) reviewTick(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethod(w, "POST /api/review/tick")
		return
	}
	writeResult(w, map[string]any{"ok": true}, s.fac(r).TickReviewOps())
}

func (s *Server) overrides(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/overrides")
		return
	}
	rows, err := s.fac(r).ListForceOverrides(r.URL.Query().Get("status"))
	writeResult(w, rows, err)
}

func (s *Server) overrideByID(w http.ResponseWriter, r *http.Request) {
	path := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/overrides/"), "/")
	id, suffix, _ := strings.Cut(path, "/")
	if suffix != "cosign" {
		writeMethod(w, "POST /api/overrides/{id}/cosign")
		return
	}
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "POST required"})
		return
	}
	row, result, err := s.fac(r).CosignForceOverride(id, actor(r).ID, sessionOrToken(r))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"override": row, "result": result})
}

func (s *Server) oidcStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/auth/oidc")
		return
	}
	cfg := engine.LoadOIDCConfig()
	writeJSON(w, 200, map[string]any{
		"enabled":          cfg.Enabled(),
		"issuer":           cfg.Issuer,
		"client_id_set":    cfg.ClientID != "",
		"redirect_url":     cfg.RedirectURL,
		"authority_claim":  cfg.AuthorityClaim,
		"authority_mapped": len(cfg.AuthorityMap) > 0,
		"login_path":       "/api/auth/oidc/login",
		"callback_path":    "/api/auth/oidc/callback",
	})
}

func (s *Server) oidcLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/auth/oidc/login")
		return
	}
	redirect, err := s.fac(r).StartOIDCLogin()
	if err != nil {
		writeErr(w, err)
		return
	}
	if parsed, parseErr := url.Parse(redirect); parseErr == nil {
		if state := parsed.Query().Get("state"); state != "" {
			http.SetCookie(w, s.oidcStateCookie(r, state, 10*time.Minute))
		}
	}
	http.Redirect(w, r, redirect, http.StatusFound)
}

func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethod(w, "GET /api/auth/oidc/callback")
		return
	}
	state := r.URL.Query().Get("state")
	cookie, cookieErr := r.Cookie(oidcStateCookieName)
	if cookieErr != nil || cookie.Value == "" || cookie.Value != state {
		writeErr(w, errs.Refuse("OIDC state is not bound to this browser"))
		return
	}
	person, session, err := s.fac(r).FinishOIDCLogin(r.URL.Query().Get("code"), state)
	if err != nil {
		writeErr(w, err)
		return
	}
	http.SetCookie(w, s.oidcStateCookie(r, "", -time.Minute))
	http.SetCookie(w, s.sessionCookie(r, session, 12*time.Hour))
	_ = person
	http.Redirect(w, r, "/", http.StatusFound)
}

func sessionOrToken(r *http.Request) string {
	if id := sessionID(r); id != "" {
		return id
	}
	p, _ := r.Context().Value(principalKey).(principal)
	if p.TokenID != "" {
		return "token:" + p.TokenID
	}
	if tok := auth.BearerToken(r.Header.Get("Authorization")); tok != "" {
		return "bearer:" + auth.HashToken(tok)[:16]
	}
	return ""
}

func (s *Server) requireScope(r *http.Request, scope string) error {
	p, _ := r.Context().Value(principalKey).(principal)
	if p.Token.FullAuthority {
		return nil
	}
	if p.Token.ID == "" {
		return errs.NewForbidden("token scope does not allow " + scope)
	}
	if s.fac(r).TokenAllows(p.Token, scope) {
		return nil
	}
	if scope == "findings" && (s.fac(r).TokenAllows(p.Token, "policy") || s.fac(r).TokenAllows(p.Token, "owner")) {
		return nil
	}
	if !s.fac(r).TokenAllows(p.Token, scope) {
		return errs.NewForbidden("token scope does not allow " + scope)
	}
	return nil
}
