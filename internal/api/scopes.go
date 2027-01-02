package api

import (
	"net/http"
	"strings"

	"github.com/idristarwala/agent-factory/internal/errs"
)

func requiredScope(r *http.Request) string {
	if r.Method == http.MethodOptions || r.Method == http.MethodHead {
		return ""
	}
	desc, ok := LookupRoute(r.Method, r.URL.Path)
	if !ok {
		if r.Method == http.MethodGet {
			return "decide"
		}
		return "policy"
	}
	return desc.scopeFor(r.Method)
}

func privilegedMutation(r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
		return false
	}
	desc, ok := LookupRoute(r.Method, r.URL.Path)
	return ok && desc.MinAuthority != ""
}

func forbidWiderScopes(r *http.Request, requested []string) error {
	p, _ := r.Context().Value(principalKey).(principal)
	if p.Token.FullAuthority {
		return nil
	}
	if p.Token.ID == "" {
		return errs.Refuse("cannot mint a token wider than the caller token")
	}
	if len(p.Token.Scopes) == 0 {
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
