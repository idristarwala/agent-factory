package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func requiredScope(r *http.Request) string {
	path := r.URL.Path
	method := r.Method
	if method == http.MethodOptions || method == http.MethodHead {
		return ""
	}
	if method == http.MethodGet {
		switch {
		case strings.HasPrefix(path, "/api/tokens") || strings.HasPrefix(path, "/api/actors") || strings.HasPrefix(path, "/api/sessions"):
			return "owner"
		case strings.Contains(path, "/holdout-split") || strings.HasPrefix(path, "/api/proveit/holdouts"):
			return "policy"
		case path == "/api/cases" || strings.HasPrefix(path, "/api/cases/") || path == "/api/proposals" || strings.HasPrefix(path, "/api/proposals/"):
			return "decide"
		case strings.HasPrefix(path, "/api/findings"):
			return "findings"
		case strings.HasPrefix(path, "/api/reports"):
			return "decide"
		case path == "/api/status" || path == "/api/metrics" || path == "/api/auth/me" || path == "/api/auth/oidc" || strings.HasPrefix(path, "/api/v1/openapi"):
			return ""
		default:
			return "decide"
		}
	}
	switch {
	case strings.HasPrefix(path, "/api/tokens") || strings.HasPrefix(path, "/api/actors") || strings.HasPrefix(path, "/api/sessions"):
		return "owner"
	case path == "/api/decide" || path == "/api/corrections" || path == "/api/feedback" || path == "/api/approvals/bulk-decide" || strings.HasSuffix(path, "/decide") || strings.Contains(path, "/conflicts/") || strings.HasSuffix(path, "/answer") || strings.Contains(path, "/claim") || strings.Contains(path, "/deferred/") || strings.HasSuffix(path, "/confirm") && strings.HasPrefix(path, "/api/intake/"):
		return "decide"
	case path == "/api/preview" || path == "/api/authorize" || path == "/api/execute" || path == "/api/settle" || strings.Contains(path, "/authorizations/") || strings.Contains(path, "/deliveries/") || strings.HasPrefix(path, "/api/actions"):
		return "act"
	case path == "/api/findings" && method == http.MethodPost:
		return "findings"
	case path == "/api/admit" || path == "/api/cases" || path == "/api/observe" || path == "/api/propose" || path == "/api/check" || strings.HasSuffix(path, "/turns") || strings.Contains(path, "/specialists"):
		return "decide"
	case path == "/api/auth/logout":
		return ""
	default:
		return "policy"
	}
}

func privilegedMutation(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/api/investigations"),
		strings.HasPrefix(path, "/api/proveit/"),
		path == "/api/lessons/reassess",
		path == "/api/generality",
		strings.HasPrefix(path, "/api/learning-curves"),
		strings.HasPrefix(path, "/api/outcomes"),
		strings.HasPrefix(path, "/api/backtests"),
		path == "/api/mcp/oauth/start",
		strings.Contains(path, "/mode"),
		strings.Contains(path, "/triggers"),
		strings.Contains(path, "/pipelines"),
		strings.Contains(path, "/addons"),
		strings.Contains(path, "/check-drafts/") && strings.HasSuffix(path, "/confirm"),
		strings.HasPrefix(path, "/api/gaps/") && strings.HasSuffix(path, "/draft"),
		path == "/api/discovery-runs",
		strings.HasPrefix(path, "/api/stats/"),
		path == "/api/business-value",
		strings.HasPrefix(path, "/api/benchmarks/"),
		strings.HasPrefix(path, "/api/challenges"),
		path == "/api/done-criteria/validate",
		strings.Contains(path, "/done-criteria/evaluate"),
		path == "/api/triage",
		strings.HasPrefix(path, "/api/triage/"),
		path == "/api/tool-trust/record",
		path == "/api/critic/review",
		strings.HasPrefix(path, "/api/critic-reviews/") && strings.HasSuffix(path, "/approve"),
		strings.HasPrefix(path, "/api/wiki/"),
		strings.Contains(path, "/holdout-split"):
		return true
	default:
		return false
	}
}

func forbidWiderScopes(r *http.Request, requested []string) error {
	p, _ := r.Context().Value(principalKey).(principal)
	if p.Token.ID == "" || len(p.Token.Scopes) == 0 {
		return nil
	}
	if tokenHasScope(p.Token.Scopes, "*") {
		return nil
	}
	cleaned := requested
	if len(cleaned) == 0 {
		return errs.Refuse("cannot mint a token wider than the caller token")
	}
	for _, scope := range cleaned {
		scope = strings.TrimSpace(scope)
		if scope == "" {
			continue
		}
		if scope == "*" || !tokenHasScope(p.Token.Scopes, scope) {
			return errs.Refuse("cannot mint a token wider than the caller token")
		}
	}
	return nil
}

func tokenHasScope(scopes []string, want string) bool {
	for _, scope := range scopes {
		if scope == "*" || scope == want {
			return true
		}
	}
	return false
}
