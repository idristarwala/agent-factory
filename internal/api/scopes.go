package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func requiredScope(r *http.Request) string {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return ""
	}
	path := r.URL.Path
	switch {
	case strings.HasPrefix(path, "/api/tokens") || strings.HasPrefix(path, "/api/actors") || strings.HasPrefix(path, "/api/sessions"):
		return "owner"
	case path == "/api/decide" || path == "/api/corrections" || path == "/api/feedback" || path == "/api/approvals/bulk-decide" || strings.HasSuffix(path, "/decide") || strings.Contains(path, "/conflicts/") || strings.HasSuffix(path, "/answer") || strings.Contains(path, "/claim") || strings.Contains(path, "/deferred/"):
		return "decide"
	case path == "/api/preview" || path == "/api/authorize" || path == "/api/execute" || path == "/api/settle" || strings.Contains(path, "/authorizations/") || strings.Contains(path, "/deliveries/") || strings.HasPrefix(path, "/api/actions"):
		return "act"
	case path == "/api/findings" && r.Method == http.MethodPost:
		return "findings"
	case path == "/api/business-value" && r.Method == http.MethodPost:
		return "policy"
	case path == "/api/benchmarks/submissions" && r.Method == http.MethodPost:
		return "policy"
	case strings.HasPrefix(path, "/api/benchmarks/"):
		return "policy"
	case strings.HasPrefix(path, "/api/challenges"):
		return "policy"
	case strings.HasPrefix(path, "/api/patterns/") && strings.HasSuffix(path, "/review"):
		return "decide"
	case strings.HasPrefix(path, "/api/lessons") || strings.HasPrefix(path, "/api/standing-permissions") || strings.HasPrefix(path, "/api/addons") || path == "/api/domains/load" || path == "/api/define" || strings.HasPrefix(path, "/api/pins") || strings.Contains(path, "/pins") || strings.HasPrefix(path, "/api/discovery-runs") || strings.HasPrefix(path, "/api/patterns") || strings.Contains(path, "/holdout-split") || strings.HasPrefix(path, "/api/proveit") || (strings.HasPrefix(path, "/api/streams") && (r.Method == http.MethodPut || r.Method == http.MethodPost)):
		return "policy"
	default:
		return ""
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
