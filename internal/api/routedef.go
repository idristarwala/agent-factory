package api

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/idristarwala/agent-factory/internal/confine"
	"github.com/idristarwala/agent-factory/internal/errs"
)

// ConfinedPathField names a filesystem field confined by middleware.
type ConfinedPathField struct {
	Name   string
	Source string // json or path
	Mode   string // read, write, or segment
}

// RouteDescriptor is the declarative security record for one HTTP operation.
type RouteDescriptor struct {
	Method             string
	Path               string
	ReadScope          string
	WriteScope         string
	MinAuthority       string
	RateLimitBucket    string
	ConfinedPathFields []ConfinedPathField
	Public             bool
	Webhook            bool
}

var (
	routeOnce   sync.Once
	routeIndex  map[string]RouteDescriptor
	routeList   []RouteDescriptor
	routeByPath []RouteDescriptor
)

func loadRouteTable() {
	routeOnce.Do(func() {
		routeList = generatedRouteDescriptors()
		routeIndex = make(map[string]RouteDescriptor, len(routeList))
		routeByPath = append([]RouteDescriptor{}, routeList...)
		for _, item := range routeList {
			routeIndex[item.Method+" "+item.Path] = item
		}
	})
}

// RouteDescriptors returns the declarative security table.
func RouteDescriptors() []RouteDescriptor {
	loadRouteTable()
	out := make([]RouteDescriptor, len(routeList))
	copy(out, routeList)
	return out
}

func canonicalAPIPath(path string) string {
	if strings.HasPrefix(path, "/api/v1/") {
		return "/api/" + strings.TrimPrefix(path, "/api/v1/")
	}
	return path
}

func matchTemplate(template, path string) bool {
	if template == path {
		return true
	}
	tparts := strings.Split(strings.Trim(template, "/"), "/")
	pparts := strings.Split(strings.Trim(path, "/"), "/")
	if len(tparts) != len(pparts) {
		return false
	}
	for i := range tparts {
		if strings.HasPrefix(tparts[i], "{") && strings.HasSuffix(tparts[i], "}") {
			if pparts[i] == "" {
				return false
			}
			continue
		}
		if tparts[i] != pparts[i] {
			return false
		}
	}
	return true
}

func pathParam(template, path, name string) string {
	tparts := strings.Split(strings.Trim(template, "/"), "/")
	pparts := strings.Split(strings.Trim(path, "/"), "/")
	if len(tparts) != len(pparts) {
		return ""
	}
	want := "{" + name + "}"
	for i := range tparts {
		if tparts[i] == want {
			return pparts[i]
		}
	}
	return ""
}

func pathRegistered(path string) bool {
	loadRouteTable()
	path = canonicalAPIPath(path)
	for _, item := range routeByPath {
		if item.Path == path || matchTemplate(item.Path, path) {
			return true
		}
	}
	return false
}

// LookupRoute finds the descriptor for a method and request path.
func LookupRoute(method, path string) (RouteDescriptor, bool) {
	loadRouteTable()
	path = canonicalAPIPath(path)
	if method == http.MethodHead {
		if item, ok := LookupRoute(http.MethodGet, path); ok {
			return item, true
		}
	}
	if item, ok := routeIndex[method+" "+path]; ok {
		return item, true
	}
	for _, item := range routeByPath {
		if item.Method != method {
			continue
		}
		if matchTemplate(item.Path, path) {
			return item, true
		}
	}
	return RouteDescriptor{}, false
}

func (d RouteDescriptor) scopeFor(method string) string {
	if method == http.MethodGet || method == http.MethodHead {
		return d.ReadScope
	}
	return d.WriteScope
}

func (s *Server) enforceRouteSecurity(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	desc, ok := LookupRoute(r.Method, r.URL.Path)
	if !ok {
		path := canonicalAPIPath(r.URL.Path)
		if strings.HasPrefix(path, "/api/") {
			if pathRegistered(path) {
				writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": "method not allowed"})
				return r, false
			}
			writeJSON(w, http.StatusForbidden, map[string]any{"error": "unmapped route refused"})
			return r, false
		}
		return r, true
	}
	if scope := desc.scopeFor(r.Method); scope != "" {
		if err := s.requireScope(r, scope); err != nil {
			writeErr(w, err)
			return r, false
		}
	}
	if desc.MinAuthority == "owner" {
		if err := s.requireOwner(r, "only an owner can build or change a team"); err != nil {
			writeErr(w, err)
			return r, false
		}
	}
	if desc.MinAuthority == "owner_or_policy" {
		if err := s.requireOwnerOrPolicy(r, "privileged mutation requires owner or policy authority"); err != nil {
			writeErr(w, err)
			return r, false
		}
	}
	if len(desc.ConfinedPathFields) == 0 {
		return r, true
	}
	next, err := s.confineDeclaredPaths(r, desc)
	if err != nil {
		writeErr(w, err)
		return r, false
	}
	return next, true
}

func (s *Server) confineDeclaredPaths(r *http.Request, desc RouteDescriptor) (*http.Request, error) {
	var body map[string]json.RawMessage
	rewrote := false
	for _, field := range desc.ConfinedPathFields {
		switch field.Source {
		case "path":
			value := pathParam(desc.Path, canonicalAPIPath(r.URL.Path), field.Name)
			if value == "" {
				continue
			}
			if err := confine.SafeSegment(value); err != nil {
				return r, err
			}
		case "json":
			if body == nil && r.Body != nil {
				raw, err := io.ReadAll(r.Body)
				_ = r.Body.Close()
				if err != nil {
					return r, err
				}
				r.Body = io.NopCloser(bytes.NewReader(raw))
				if len(bytes.TrimSpace(raw)) == 0 {
					body = map[string]json.RawMessage{}
				} else if body, err = declaredPathBody(raw, desc.ConfinedPathFields); err != nil {
					return r, err
				}
			}
			if body == nil {
				continue
			}
			key := foldedKey(body, field.Name)
			var raw string
			_ = json.Unmarshal(body[key], &raw)
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			var confined string
			var err error
			if strings.TrimSpace(s.AllowedRoot) == "" {
				return r, &errs.Forbidden{Reason: "HTTP path loads require AGENT_FACTORY_ALLOWED_ROOT; send an inline payload"}
			}
			if field.Mode == "write" {
				confined, err = confine.PathForWrite(s.AllowedRoot, raw)
			} else {
				confined, err = confine.Path(s.AllowedRoot, raw)
			}
			if err != nil {
				return r, err
			}
			if confined != raw {
				encoded, err := json.Marshal(confined)
				if err != nil {
					return r, err
				}
				body[key] = encoded
				rewrote = true
			}
		}
	}
	if rewrote {
		encoded, err := json.Marshal(body)
		if err != nil {
			return r, err
		}
		r.Body = io.NopCloser(bytes.NewReader(encoded))
		r.ContentLength = int64(len(encoded))
		r.Header.Set("Content-Type", "application/json")
	}
	return r, nil
}

// declaredPathBody reads the top level of a JSON body. Handlers match keys
// without regard to case, and a repeated key can leave them with a value this
// check never saw, so a confined field may appear only once in any casing.
func declaredPathBody(raw []byte, fields []ConfinedPathField) (map[string]json.RawMessage, error) {
	var body map[string]json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, errs.Refuse("request body must be JSON")
	}
	if body == nil {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if _, err := dec.Token(); err != nil {
		return nil, errs.Refuse("request body must be JSON")
	}
	seen := map[string]bool{}
	for dec.More() {
		token, err := dec.Token()
		if err != nil {
			return nil, errs.Refuse("request body must be JSON")
		}
		var skipped json.RawMessage
		if err := dec.Decode(&skipped); err != nil {
			return nil, errs.Refuse("request body must be JSON")
		}
		key, _ := token.(string)
		for _, field := range fields {
			if field.Source != "json" || !strings.EqualFold(key, field.Name) {
				continue
			}
			if seen[field.Name] {
				return nil, errs.Refuse("request body repeats " + field.Name)
			}
			seen[field.Name] = true
		}
	}
	return body, nil
}

// foldedKey returns the key in body that a handler would read as name.
func foldedKey(body map[string]json.RawMessage, name string) string {
	for key := range body {
		if strings.EqualFold(key, name) {
			return key
		}
	}
	return name
}

func (s *Server) applyRateLimit(w http.ResponseWriter, r *http.Request) bool {
	if s.DisableRateLimit {
		return true
	}
	desc, ok := LookupRoute(r.Method, r.URL.Path)
	if !ok {
		return true
	}
	switch desc.RateLimitBucket {
	case "login":
		if !s.loginLimit.allow(s.clientIP(r)) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
			return false
		}
	case "webhook":
		if !s.webhookLimit.allow(s.clientIP(r)) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
			return false
		}
	case "llm":
		if r.Method == http.MethodPost {
			key := actor(r).ID
			if key == "" {
				key = s.clientIP(r)
			}
			if !s.llmLimit.allow(key) {
				writeJSON(w, http.StatusTooManyRequests, map[string]any{"error": "rate limit exceeded"})
				return false
			}
		}
	}
	return true
}
