package openapi

import (
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"

	"github.com/idristarwala/agent-factory/internal/model"
)

var pathParamRE = regexp.MustCompile(`\{([^}]+)\}`)

// Route is one catalogued HTTP operation.
type Route struct {
	Method string
	Path   string
}

type schemaDoc map[string]any

// Generate builds a typed OpenAPI 3.1 document from routes and Go structs.
func Generate(routes []Route) ([]byte, error) {
	components := schemaDoc{}
	addStruct(components, "Error", reflect.TypeOf(struct {
		Error string `json:"error"`
	}{}))
	addStruct(components, "Case", reflect.TypeOf(model.Case{}))
	if caseDoc, ok := components["Case"].(schemaDoc); ok {
		// The server adds the link when it reads a case. It is never stored.
		if properties, ok := caseDoc["properties"].(schemaDoc); ok {
			properties["trace_url"] = schemaDoc{"type": "string"}
		}
	}
	addStruct(components, "Proposal", reflect.TypeOf(model.Proposal{}))
	addStruct(components, "Lesson", reflect.TypeOf(model.Lesson{}))
	addStruct(components, "Person", reflect.TypeOf(model.Person{}))
	addStruct(components, "Domain", reflect.TypeOf(model.Domain{}))
	addStruct(components, "SwarmBuild", reflect.TypeOf(model.SwarmBuild{}))
	addStruct(components, "Spending", reflect.TypeOf(model.Spending{}))
	addStruct(components, "AnswerCheck", reflect.TypeOf(model.AnswerCheck{}))
	addStruct(components, "Rule", reflect.TypeOf(model.Rule{}))
	addStruct(components, "Action", reflect.TypeOf(model.Action{}))
	addStruct(components, "Decision", reflect.TypeOf(model.Decision{}))
	addStruct(components, "APIToken", reflect.TypeOf(model.APIToken{}))
	components["LoginRequest"] = objectSchema([]string{"token"}, schemaDoc{"token": schemaDoc{"type": "string"}})
	components["LoadDomainRequest"] = objectSchema(nil, schemaDoc{
		"path": schemaDoc{"type": "string"}, "domain": ref("Domain"), "people": schemaDoc{"type": "array", "items": ref("Person")},
	})
	components["AdmitRequest"] = objectSchema([]string{"domain_id", "item_id"}, schemaDoc{
		"domain_id": schemaDoc{"type": "string"}, "item_id": schemaDoc{"type": "string"},
		"auto_advance": schemaDoc{"type": "boolean"}, "intake": schemaDoc{"type": "boolean"},
		"input":    schemaDoc{"type": "object", "additionalProperties": true},
		"metadata": schemaDoc{"type": "object", "additionalProperties": true},
		"evidence": schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true, "properties": schemaDoc{
			"name": schemaDoc{"type": "string"}, "status": schemaDoc{"type": "string"}, "value": schemaDoc{},
		}}},
	})
	components["DecideRequest"] = objectSchema([]string{"proposal_id", "verdict"}, schemaDoc{
		"proposal_id": schemaDoc{"type": "string"}, "verdict": schemaDoc{"type": "string", "enum": []any{"accept", "reject"}},
		"pin": schemaDoc{"type": "boolean"}, "comment": schemaDoc{"type": "string"},
	})
	components["TurnRequest"] = objectSchema(nil, schemaDoc{"message": schemaDoc{"type": "string"}, "content": schemaDoc{"type": "string"}})
	components["SwarmBuildRequest"] = objectSchema([]string{"goal"}, schemaDoc{
		"goal": schemaDoc{"type": "string"}, "domain_id": schemaDoc{"type": "string", "description": "Name for the new domain. In an investigation build it may name a loaded investigation pack, which then gets the agents."},
		"cases":         schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}},
		"answer_column": schemaDoc{"type": "string"}, "rules": schemaDoc{"type": "array", "items": schemaDoc{"type": "string"}},
		"answers":    schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "string"}},
		"max_rounds": schemaDoc{"type": "integer"}, "max_agents": schemaDoc{"type": "integer"},
		"team_limits": schemaDoc{"type": "object", "additionalProperties": false, "description": "Limits for the team this build makes. Each one left out comes from AGENT_FACTORY_TEAM_LIMITS, or keeps its default.", "properties": schemaDoc{
			"designs":     teamLimit("integer", 20, "Designs the steward may try, unless max_rounds is given."),
			"agents":      teamLimit("integer", 32, "Most agents on the team, unless max_agents is given."),
			"rounds":      teamLimit("integer", 10, "Rounds on one case. Above 1 the coordinator can add agents."),
			"replies":     teamLimit("integer", 10, "Times agents may answer each other on one case."),
			"turns":       teamLimit("integer", 50, "Most turns one agent takes on a case."),
			"tokens":      teamLimit("integer", 2000000, "Tokens for the whole team on one case."),
			"cost_usd":    teamLimit("number", 1000, "USD for the whole team on one case."),
			"seconds":     teamLimit("number", 3600, "Seconds for the whole team on one case."),
			"model_tiers": schemaDoc{"type": "array", "description": "Model roles the agents may use.", "items": schemaDoc{"type": "string", "enum": []any{"worker", "steward", "judge", "arbiter", "verifier", "critic"}}},
		}},
		"governance_mode":    schemaDoc{"type": "string"},
		"min_skill":          schemaDoc{"type": "number", "description": "How much lower a numeric design's error must be than repeating today's value. Default 0.10."},
		"time_field":         schemaDoc{"type": "string", "description": "Field that says when a past case happened. Practice is then the past, and the newest cases are held back. Omitted tries the usual names, such as timestamp and date."},
		"split_by":           schemaDoc{"type": "string", "description": "Field, such as store_id, whose values may not be both in practice and among the held-back cases."},
		"spending_limit":     schemaDoc{"type": "number", "exclusiveMinimum": 0, "description": "USD the build and the new domain may spend. Omitted uses AGENT_FACTORY_DEFAULT_BUILD_LIMIT_USD, or 25."},
		"unlimited_spending": schemaDoc{"type": "boolean", "description": "Have no spending limit. Send it without spending_limit. The token limit still applies."},
		"max_tokens":         schemaDoc{"type": "integer", "exclusiveMinimum": 0, "description": "Tokens the build may use. Omitted uses AGENT_FACTORY_DEFAULT_BUILD_TOKENS, or 3000000, scaled up when the spending limit is above the factory default. The spending limit remains the hard stop on money."},
		"mode":               schemaDoc{"type": "string", "description": "investigation designs a discovery swarm from a goal and datasets, without labeled cases."},
		"datasets":           schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}}},
		"records":            schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}},
	})
	components["IssueTokenRequest"] = objectSchema(nil, schemaDoc{
		"actor_id": schemaDoc{"type": "string"}, "name": schemaDoc{"type": "string"},
		"scopes": schemaDoc{"type": "array", "items": schemaDoc{"type": "string"}}, "expires_at": schemaDoc{"type": "string"},
	})
	components["Health"] = objectSchema([]string{"ok"}, schemaDoc{"ok": schemaDoc{"type": "boolean"}})
	components["Ready"] = objectSchema([]string{"ok"}, schemaDoc{
		"ok": schemaDoc{"type": "boolean"}, "schema_version": schemaDoc{"type": "string"}, "database": schemaDoc{"type": "string"},
	})
	components["Status"] = objectSchema(nil, schemaDoc{
		"counts":   schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "integer"}},
		"provider": schemaDoc{"type": "string"}, "token_usage": schemaDoc{"type": "object", "additionalProperties": true},
		"default_build_limit_usd": schemaDoc{"type": "number"},
		"default_build_tokens":    schemaDoc{"type": "integer"},
	})
	components["Investigation"] = objectSchema([]string{"id"}, schemaDoc{
		"id": schemaDoc{"type": "string"}, "domain_id": schemaDoc{"type": "string"}, "question": schemaDoc{"type": "string"},
		"status": schemaDoc{"type": "string"}, "created_at": schemaDoc{"type": "string"}, "trace_id": schemaDoc{"type": "string"},
		"patterns": schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}},
		"warning":  schemaDoc{"type": "string"}, "cost_usd": schemaDoc{"type": "number"},
	})
	components["InvestigationRequest"] = objectSchema([]string{"domain_id", "question"}, schemaDoc{
		"domain_id": schemaDoc{"type": "string"}, "question": schemaDoc{"type": "string"},
		"records":    schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}},
		"datasets":   schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}}},
		"open_ended": schemaDoc{"type": "boolean"}, "swarm": schemaDoc{"type": "boolean"},
		"hidden_columns": schemaDoc{"type": "array", "items": schemaDoc{"type": "string"}},
		"canaries":       schemaDoc{"type": "array", "items": schemaDoc{"type": "string"}},
		"max_tokens":     schemaDoc{"type": "integer"}, "max_cost_usd": schemaDoc{"type": "number"},
		"wait":    schemaDoc{"type": "boolean"},
		"tables":  schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "array", "items": schemaDoc{"type": "object", "additionalProperties": true}}},
		"sources": schemaDoc{"type": "array", "items": schemaDoc{"type": "string"}},
		"paths":   schemaDoc{"type": "array", "items": schemaDoc{"type": "string"}},
		"economics": objectSchema(nil, schemaDoc{
			"currency":     schemaDoc{"type": "string"},
			"columns":      schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "string"}},
			"rates":        schemaDoc{"type": "object", "additionalProperties": schemaDoc{"type": "number"}},
			"min_material": schemaDoc{"type": "number"},
		}),
	})
	components["Backtest"] = objectSchema([]string{"id"}, schemaDoc{
		"id": schemaDoc{"type": "string"}, "domain_id": schemaDoc{"type": "string"}, "as_of": schemaDoc{"type": "string"},
		"score": schemaDoc{"type": "number"},
	})
	components["CheckBacktest"] = objectSchema(nil, schemaDoc{
		"precision": schemaDoc{"type": "number"}, "recall": schemaDoc{"type": "number"},
		"false_positive_rate": schemaDoc{"type": "number"}, "false_negative_rate": schemaDoc{"type": "number"},
		"flips": schemaDoc{"type": "integer"},
	})
	components["Ack"] = objectSchema([]string{"ok"}, schemaDoc{"ok": schemaDoc{"type": "boolean"}, "id": schemaDoc{"type": "string"}})
	components["JSONPayload"] = objectSchema(nil, schemaDoc{
		"id": schemaDoc{"type": "string"}, "domain_id": schemaDoc{"type": "string"}, "status": schemaDoc{"type": "string"},
	})

	paths := schemaDoc{}
	for _, route := range routes {
		pathItem, _ := paths[route.Path].(schemaDoc)
		if pathItem == nil {
			pathItem = schemaDoc{}
		}
		pathItem[strings.ToLower(route.Method)] = operation(route)
		paths[route.Path] = pathItem
	}

	doc := schemaDoc{
		"openapi": "3.1.0",
		"info": schemaDoc{
			"title":       "Agent Factory API",
			"version":     "1.3.3",
			"description": "HTTP API for Agent Factory. Every /api route is also available under /api/v1. Authenticate with a bearer token or session cookie except for the public health, OpenAPI, login, OIDC, and webhook routes.",
		},
		"servers": []any{schemaDoc{"url": "/"}},
		"paths":   paths,
		"components": schemaDoc{
			"schemas": components,
			"securitySchemes": schemaDoc{
				"bearerAuth": schemaDoc{"type": "http", "scheme": "bearer"},
				"cookieAuth": schemaDoc{"type": "apiKey", "in": "cookie", "name": "af_session"},
			},
		},
		"security": []any{schemaDoc{"bearerAuth": []any{}}, schemaDoc{"cookieAuth": []any{}}},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(raw, '\n'), nil
}

func operation(route Route) schemaDoc {
	op := schemaDoc{
		"operationId": operationID(route.Method, route.Path),
		"summary":     route.Method + " " + route.Path,
		"responses": schemaDoc{
			"200": schemaDoc{
				"description": "Success",
				"content": schemaDoc{
					"application/json": schemaDoc{"schema": responseSchema(route)},
				},
			},
			"401": schemaDoc{"description": "Unauthenticated", "content": schemaDoc{"application/json": schemaDoc{"schema": ref("Error")}}},
			"403": schemaDoc{"description": "Forbidden", "content": schemaDoc{"application/json": schemaDoc{"schema": ref("Error")}}},
		},
	}
	if params := pathParams(route.Path); len(params) > 0 {
		op["parameters"] = params
	}
	if route.Method == "GET" || route.Method == "HEAD" {
		op["parameters"] = appendParams(op["parameters"], queryParams())
	}
	if route.Method == "POST" || route.Method == "PUT" {
		op["requestBody"] = schemaDoc{
			"required": false,
			"content":  schemaDoc{"application/json": schemaDoc{"schema": requestSchema(route)}},
		}
	}
	if isPublic(route) {
		op["security"] = []any{}
	}
	return op
}

func requestSchema(route Route) schemaDoc {
	switch {
	case route.Path == "/api/auth/login":
		return ref("LoginRequest")
	case route.Path == "/api/domains/load":
		return ref("LoadDomainRequest")
	case route.Path == "/api/cases" || route.Path == "/api/admit":
		return ref("AdmitRequest")
	case route.Path == "/api/decide":
		return ref("DecideRequest")
	case strings.HasSuffix(route.Path, "/turns"):
		return ref("TurnRequest")
	case route.Path == "/api/tokens":
		return ref("IssueTokenRequest")
	case route.Path == "/api/swarms/builds" && route.Method == "POST":
		return ref("SwarmBuildRequest")
	case route.Path == "/api/actors":
		return ref("Person")
	case route.Path == "/api/investigations":
		return ref("InvestigationRequest")
	case route.Path == "/api/backtests" || route.Path == "/api/backtests/rolling":
		return ref("Backtest")
	case strings.Contains(route.Path, "backtest"):
		return ref("CheckBacktest")
	default:
		return ref("JSONPayload")
	}
}

func responseSchema(route Route) schemaDoc {
	switch {
	case route.Path == "/healthz":
		return ref("Health")
	case route.Path == "/readyz":
		return ref("Ready")
	case route.Path == "/api/status" || route.Path == "/api/metrics":
		return ref("Status")
	case route.Path == "/api/cases" || strings.HasPrefix(route.Path, "/api/cases/"):
		if route.Method == "GET" && route.Path == "/api/cases" {
			return schemaDoc{"type": "array", "items": ref("Case")}
		}
		return ref("Case")
	case route.Path == "/api/proposals" || strings.HasPrefix(route.Path, "/api/proposals"):
		if route.Path == "/api/proposals" {
			return schemaDoc{"type": "array", "items": ref("Proposal")}
		}
		return ref("Proposal")
	case route.Path == "/api/lessons" || strings.HasPrefix(route.Path, "/api/lessons"):
		if route.Path == "/api/lessons" {
			return schemaDoc{"type": "array", "items": ref("Lesson")}
		}
		return ref("Lesson")
	case strings.HasSuffix(route.Path, "/rules/learn"):
		return schemaDoc{"type": "object", "properties": schemaDoc{"domain_id": schemaDoc{"type": "string"}, "status": schemaDoc{"type": "string"}}}
	case strings.HasPrefix(route.Path, "/api/rules/") || strings.HasSuffix(route.Path, "/rules"):
		if route.Method == "GET" {
			return schemaDoc{"type": "array", "items": ref("Rule")}
		}
		return ref("Rule")
	case strings.HasSuffix(route.Path, "/spending"):
		return ref("Spending")
	case strings.HasSuffix(route.Path, "/past-answers"):
		if route.Method == "GET" {
			return schemaDoc{"type": "array", "items": ref("AnswerCheck")}
		}
		return ref("AnswerCheck")
	case strings.HasPrefix(route.Path, "/api/swarms/builds") || strings.HasSuffix(route.Path, "/improve"):
		if route.Path == "/api/swarms/builds" && route.Method == "GET" {
			return schemaDoc{"type": "array", "items": ref("SwarmBuild")}
		}
		return ref("SwarmBuild")
	case route.Path == "/api/domains" || strings.HasPrefix(route.Path, "/api/domains"):
		if route.Path == "/api/domains" && route.Method == "GET" {
			return schemaDoc{"type": "array", "items": ref("Domain")}
		}
		return ref("Domain")
	case route.Path == "/api/investigations" || strings.HasPrefix(route.Path, "/api/investigations"):
		if route.Path == "/api/investigations" && route.Method == "GET" {
			return schemaDoc{"type": "array", "items": ref("Investigation")}
		}
		return ref("Investigation")
	case strings.HasPrefix(route.Path, "/api/backtests"):
		return ref("Backtest")
	case strings.Contains(route.Path, "backtest"):
		return ref("CheckBacktest")
	case route.Path == "/api/auth/me" || route.Path == "/api/auth/login":
		return ref("Person")
	default:
		if route.Method == "GET" && !strings.Contains(route.Path, "{") {
			return schemaDoc{"type": "array", "items": ref("JSONPayload")}
		}
		return ref("JSONPayload")
	}
}

func addStruct(dst schemaDoc, name string, typ reflect.Type) {
	dst[name] = schemaFromType(typ, map[reflect.Type]bool{})
}

func schemaFromType(typ reflect.Type, seen map[reflect.Type]bool) schemaDoc {
	for typ.Kind() == reflect.Pointer {
		typ = typ.Elem()
	}
	switch typ.Kind() {
	case reflect.String:
		return schemaDoc{"type": "string"}
	case reflect.Bool:
		return schemaDoc{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint64:
		return schemaDoc{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return schemaDoc{"type": "number"}
	case reflect.Slice, reflect.Array:
		return schemaDoc{"type": "array", "items": schemaFromType(typ.Elem(), seen)}
	case reflect.Map:
		return schemaDoc{"type": "object", "additionalProperties": schemaFromType(typ.Elem(), seen)}
	case reflect.Interface:
		return schemaDoc{"description": "JSON value"}
	case reflect.Struct:
		if seen[typ] {
			return schemaDoc{"type": "object", "additionalProperties": true}
		}
		seen[typ] = true
		props := schemaDoc{}
		var required []string
		for i := 0; i < typ.NumField(); i++ {
			field := typ.Field(i)
			if field.PkgPath != "" {
				continue
			}
			tag := field.Tag.Get("json")
			if tag == "-" {
				continue
			}
			name, opts, _ := strings.Cut(tag, ",")
			if name == "" {
				name = field.Name
			}
			props[name] = schemaFromType(field.Type, seen)
			if !strings.Contains(opts, "omitempty") {
				required = append(required, name)
			}
		}
		out := schemaDoc{"type": "object", "additionalProperties": false, "properties": props}
		if len(required) > 0 {
			out["required"] = required
		}
		return out
	default:
		return schemaDoc{"description": fmt.Sprintf("%s value", typ.Kind())}
	}
}

func objectSchema(required []string, props schemaDoc) schemaDoc {
	out := schemaDoc{"type": "object", "additionalProperties": false, "properties": props}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

func ref(name string) schemaDoc {
	return schemaDoc{"$ref": "#/components/schemas/" + name}
}

func pathParams(path string) []any {
	var out []any
	for _, match := range pathParamRE.FindAllStringSubmatch(path, -1) {
		out = append(out, schemaDoc{"name": match[1], "in": "path", "required": true, "schema": schemaDoc{"type": "string"}})
	}
	return out
}

func queryParams() []any {
	return []any{
		schemaDoc{"name": "limit", "in": "query", "schema": schemaDoc{"type": "integer"}},
		schemaDoc{"name": "offset", "in": "query", "schema": schemaDoc{"type": "integer"}},
		schemaDoc{"name": "cursor", "in": "query", "schema": schemaDoc{"type": "string"}},
		schemaDoc{"name": "status", "in": "query", "schema": schemaDoc{"type": "string"}},
		schemaDoc{"name": "domain_id", "in": "query", "schema": schemaDoc{"type": "string"}},
	}
}

func appendParams(existing any, extra []any) []any {
	var out []any
	if items, ok := existing.([]any); ok {
		out = append(out, items...)
	}
	return append(out, extra...)
}

func operationID(method, path string) string {
	cleaned := strings.Trim(path, "/")
	cleaned = strings.ReplaceAll(cleaned, "/", "_")
	cleaned = strings.ReplaceAll(cleaned, "{", "")
	cleaned = strings.ReplaceAll(cleaned, "}", "")
	cleaned = strings.ReplaceAll(cleaned, "-", "_")
	if cleaned == "" {
		cleaned = "root"
	}
	return strings.ToLower(method) + "_" + cleaned
}

func isPublic(route Route) bool {
	switch route.Path {
	case "/healthz", "/readyz", "/api/openapi.json", "/api/v1/openapi.json", "/api/auth/login", "/api/auth/oidc", "/api/auth/oidc/login", "/api/auth/oidc/callback", "/api/mcp/oauth/callback":
		return true
	}
	return strings.Contains(route.Path, "/triggers/webhook/")
}

func teamLimit(kind string, most int, about string) schemaDoc {
	return schemaDoc{"type": kind, "minimum": 0, "maximum": most, "description": about}
}
