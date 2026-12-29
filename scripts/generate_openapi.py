#!/usr/bin/env python3
"""Generate the embedded OpenAPI 3.1 document from the registered HTTP route catalog."""

from __future__ import annotations

import json
import pathlib
import re

ROOT = pathlib.Path(__file__).resolve().parents[1]
ROUTES_GO = (ROOT / "internal" / "api" / "routes.go").read_text(encoding="utf-8")
OUT = ROOT / "internal" / "openapi" / "openapi.json"

ROUTE_RE = re.compile(r'\{"(GET|POST|PUT|DELETE|HEAD)", "([^"]+)"\}')

PUBLIC = {
    ("GET", "/healthz"),
    ("GET", "/readyz"),
    ("GET", "/api/openapi.json"),
    ("GET", "/api/v1/openapi.json"),
    ("POST", "/api/auth/login"),
    ("GET", "/api/auth/oidc"),
    ("GET", "/api/auth/oidc/login"),
    ("GET", "/api/auth/oidc/callback"),
    ("GET", "/api/mcp/oauth/callback"),
    ("POST", "/api/domains/{id}/triggers/webhook/{trigger_id}"),
}

SUMMARIES = {
    ("GET", "/healthz"): "Liveness",
    ("GET", "/readyz"): "Deep readiness: database, schema version, MCP",
    ("GET", "/metrics"): "OpenMetrics/Prometheus scrape",
    ("GET", "/api/openapi.json"): "OpenAPI 3.1 document",
    ("GET", "/api/v1/openapi.json"): "OpenAPI 3.1 document",
    ("POST", "/api/auth/login"): "Exchange an API token for a session cookie",
    ("POST", "/api/auth/logout"): "End the session",
    ("GET", "/api/auth/me"): "Authenticated principal",
    ("GET", "/api/auth/oidc"): "Public OIDC SSO configuration without secrets",
    ("GET", "/api/auth/oidc/login"): "Start the OIDC authorization-code login",
    ("GET", "/api/auth/oidc/callback"): "Finish OIDC login and set the session cookie",
    ("POST", "/api/cases/{id}/turns"): "Append a user turn and run the tool loop; stream=1 returns SSE tokens",
    ("POST", "/api/checks/backtest"): "Backtest a candidate check against historical decisions",
    ("GET", "/api/check-drafts/{id}/backtest"): "Read or recompute a check-draft backtest",
    ("POST", "/api/check-drafts/{id}/backtest"): "Backtest a check draft against historical decisions",
    ("GET", "/api/drift/attribution"): "Leave-one-out drift attribution across lessons, checks, and rules",
    ("POST", "/api/mcp/oauth/start"): "Start interactive MCP OAuth 2.1 authorization-code + PKCE",
    ("POST", "/api/lessons/reassess"): "Reassess stored lessons with the stable significance test",
    ("GET", "/api/domains/{id}/holdout-split"): "Read or create the immutable discovery/validation/test split",
    ("POST", "/api/domains/{id}/holdout-split"): "Create the immutable discovery/validation/test split",
    ("GET", "/api/domains/{id}/discovery-cases"): "List discovery-partition cases hidden from validation and test",
    ("GET", "/api/domains/{id}/discovery-cases/{case}"): "Read one discovery-partition case",
    ("POST", "/api/discovery-runs"): "Start a discovery run and hypothesis family",
    ("GET", "/api/discovery-runs/{id}"): "Read a discovery run with raw and adjusted p-values",
    ("POST", "/api/discovery-runs/{id}/hypotheses"): "Record a tested, abandoned, or failed hypothesis",
    ("POST", "/api/discovery-runs/{id}/close"): "Close a discovery run and freeze adjusted p-values",
    ("POST", "/api/patterns/validate"): "Validate a candidate pattern on holdout data with matched controls",
    ("GET", "/api/patterns"): "List discovered and submitted patterns for review",
    ("GET", "/api/patterns/{id}"): "Read a stored pattern validation or review record",
    ("POST", "/api/patterns/{id}/review"): "Approve, reject, annotate, investigate, pause, or withdraw a pattern",
    ("GET", "/api/patterns/{id}/audit"): "Read the pattern review audit trail",
    ("POST", "/api/patterns/monitor"): "Revalidate confirmed patterns and emit expiry alerts",
    ("GET", "/api/findings"): "List submitted findings",
    ("POST", "/api/findings"): "Submit an untrusted finding with evidence for statistical validation",
    ("GET", "/api/findings/{id}"): "Read a finding and its validation status",
    ("GET", "/api/findings/{id}/report"): "Render a self-contained HTML finding report",
    ("GET", "/api/patterns/{id}/report"): "Render a self-contained HTML pattern report",
    ("GET", "/api/evaluations/{id}/report"): "Render a self-contained HTML evaluation run report",
    ("GET", "/api/investigations/{id}/report"): "Render a self-contained HTML investigation run report",
    ("GET", "/api/proveit/scorecard/report"): "Render the latest Prove It scorecard as self-contained HTML",
    ("POST", "/api/reports/render"): "Render a finding, scorecard, or run report from structured JSON",
    ("GET", "/api/reports/scorecard"): "Render a Prove It scorecard as self-contained HTML",
    ("GET", "/api/reports/scorecard/{version}"): "Render one Prove It scorecard version as self-contained HTML",
    ("GET", "/api/pattern-alerts"): "List pattern weakening and expiry alerts",
    ("POST", "/api/pattern-alerts/{id}/ack"): "Acknowledge a pattern alert",
    ("GET", "/api/mcp/oauth/callback"): "Finish the MCP OAuth callback and store tokens",
    ("GET", "/api/business-value"): "List persisted retail business-value scoring runs",
    ("POST", "/api/business-value"): "Score retail predictions into modeled dollars and analyst hours",
    ("GET", "/api/business-value/{id}"): "Read one persisted business-value scoring run",
    ("GET", "/api/benchmarks/submissions"): "List local public-benchmark submission records",
    ("POST", "/api/benchmarks/submissions"): "Write local TSB-AD, M5-style, or tau-bench upload files without submitting them",
    ("GET", "/api/benchmarks/submissions/{id}"): "Read one public-benchmark submission record",
    ("POST", "/api/benchmarks/submissions/{id}/status"): "Record local, submitted, accepted, or published status without uploading",
    ("POST", "/api/benchmarks/status/refresh"): "Refresh recorded external validation status for a release sweep",
    ("GET", "/api/challenges/packs"): "List adversarial domain-pack challenge intake records",
    ("POST", "/api/challenges/packs"): "Validate and intake a declarative adversarial domain pack",
    ("GET", "/api/challenges/packs/{id}"): "Read one challenge pack intake record",
    ("POST", "/api/challenges/packs/{id}/evaluate"): "Evaluate an accepted challenge pack in an isolated environment",
    ("GET", "/api/challenges/plan"): "List accepted challenge packs for generality and false-discovery evaluation",
    ("GET", "/api/wiki/sources"): "List immutable content-hashed wiki raw sources",
    ("POST", "/api/wiki/sources"): "Ingest an immutable content-hashed wiki raw source",
    ("GET", "/api/wiki/sources/{id}"): "Read one immutable wiki raw source",
    ("PUT", "/api/wiki/sources/{id}"): "Refuse modification of an immutable wiki raw source",
    ("POST", "/api/wiki/sources/{id}"): "Refuse modification of an immutable wiki raw source",
    ("GET", "/api/wiki/pages"): "List wiki summary pages",
    ("POST", "/api/wiki/pages"): "Create or update a wiki summary page and run citation lint",
    ("GET", "/api/wiki/pages/{id}"): "Read one wiki summary page",
    ("POST", "/api/wiki/pages/{id}/lint"): "Lint a wiki page for uncited or mismatched claims",
    ("GET", "/api/wiki/pages/{id}/evidence"): "Lint a wiki page and return cited raw sources",
    ("POST", "/api/wiki/pages/{id}/review"): "Record a reviewer verdict for a wiki page",
    ("GET", "/api/wiki/lint"): "List persisted wiki citation lint results",
    ("POST", "/api/wiki/answer"): "Answer from wiki pages, pull cited sources, and mark flagged claims unverified",
}


def operation_id(method: str, path: str) -> str:
    cleaned = path.strip("/").replace("/", "_").replace("{", "").replace("}", "").replace("-", "_")
    return f"{method.lower()}_{cleaned or 'root'}"


def path_params(path: str) -> list[dict]:
    params = []
    for name in re.findall(r"\{([^}]+)\}", path):
        params.append({"name": name, "in": "path", "required": True, "schema": {"type": "string"}})
    return params


def request_schema(method: str, path: str) -> dict | None:
    if method not in {"POST", "PUT"}:
        return None
    if path == "/api/auth/login":
        return {"$ref": "#/components/schemas/LoginRequest"}
    if path == "/api/domains/load":
        return {"$ref": "#/components/schemas/LoadDomainRequest"}
    if path in {"/api/cases", "/api/admit"}:
        return {"$ref": "#/components/schemas/AdmitRequest"}
    if path == "/api/decide":
        return {"$ref": "#/components/schemas/DecideRequest"}
    if path == "/api/tokens" and method == "POST":
        return {"$ref": "#/components/schemas/IssueTokenRequest"}
    if path == "/api/actors" and method == "POST":
        return {"$ref": "#/components/schemas/Person"}
    if path == "/api/standing-permissions" and method == "POST":
        return {"$ref": "#/components/schemas/GrantStandingRequest"}
    return {"type": "object"}


def main() -> None:
    routes = ROUTE_RE.findall(ROUTES_GO)
    if len(routes) < 90:
        raise SystemExit(f"expected ~90 routes, found {len(routes)}")
    paths: dict[str, dict] = {}
    for method, path in routes:
        item = paths.setdefault(path, {})
        op: dict = {
            "operationId": operation_id(method, path),
            "summary": SUMMARIES.get((method, path), f"{method} {path}"),
            "responses": {
                "200": {"description": "Success"},
                "401": {"description": "Unauthenticated"},
            },
        }
        params = path_params(path)
        if params:
            op["parameters"] = params
        schema = request_schema(method, path)
        if schema is not None:
            op["requestBody"] = {"required": method != "PUT", "content": {"application/json": {"schema": schema}}}
        if (method, path) in PUBLIC:
            op["security"] = []
        if path.endswith("/turns"):
            op["parameters"] = params + [
                {"name": "stream", "in": "query", "schema": {"type": "string"}},
            ]
        item[method.lower()] = op

    doc = {
        "openapi": "3.1.0",
        "info": {
            "title": "Agent Factory API",
            "version": "1.3.3",
            "description": "HTTP API for Agent Factory. Every /api route is also available under /api/v1. Authenticate with a bearer token or session cookie except for the public health, OpenAPI, login, OIDC, and webhook routes.",
        },
        "servers": [{"url": "/"}],
        "paths": paths,
        "components": {
            "securitySchemes": {
                "bearerAuth": {"type": "http", "scheme": "bearer"},
                "cookieAuth": {"type": "apiKey", "in": "cookie", "name": "agent_factory_session"},
            },
            "parameters": {
                "Id": {"name": "id", "in": "path", "required": True, "schema": {"type": "string"}},
                "Limit": {"name": "limit", "in": "query", "schema": {"type": "integer"}},
                "Offset": {"name": "offset", "in": "query", "schema": {"type": "integer"}},
            },
            "schemas": {
                "LoginRequest": {"type": "object", "required": ["token"], "properties": {"token": {"type": "string"}}},
                "LoadDomainRequest": {
                    "type": "object",
                    "properties": {
                        "path": {"type": "string"},
                        "domain": {"type": "object"},
                        "people": {"type": "array", "items": {"$ref": "#/components/schemas/Person"}},
                    },
                },
                "Person": {
                    "type": "object",
                    "properties": {
                        "id": {"type": "string"},
                        "name": {"type": "string"},
                        "authorities": {"type": "array", "items": {"type": "string"}},
                        "email": {"type": "string"},
                    },
                },
                "AdmitRequest": {
                    "type": "object",
                    "required": ["domain_id", "item_id"],
                    "properties": {
                        "domain_id": {"type": "string"},
                        "item_id": {"type": "string"},
                        "auto_advance": {"type": "boolean"},
                        "input": {"type": "object"},
                        "metadata": {"type": "object"},
                        "evidence": {"type": "array", "items": {"$ref": "#/components/schemas/Evidence"}},
                    },
                },
                "Evidence": {
                    "type": "object",
                    "properties": {
                        "name": {"type": "string"},
                        "status": {"type": "string", "enum": ["present", "absent", "unknown", "failed"]},
                        "value": {},
                        "source": {"type": "string"},
                    },
                },
                "DecideRequest": {
                    "type": "object",
                    "required": ["proposal_id", "verdict"],
                    "properties": {
                        "proposal_id": {"type": "string"},
                        "verdict": {"type": "string", "enum": ["accept", "reject"]},
                        "pin": {"type": "boolean"},
                    },
                },
                "IssueTokenRequest": {
                    "type": "object",
                    "properties": {
                        "actor_id": {"type": "string"},
                        "name": {"type": "string"},
                        "scopes": {"type": "array", "items": {"type": "string"}},
                        "expires_at": {"type": "string"},
                    },
                },
                "GrantStandingRequest": {
                    "type": "object",
                    "properties": {
                        "domain_id": {"type": "string"},
                        "case_kind": {"type": "string"},
                        "action": {"type": "string"},
                        "max_amount": {"type": "number"},
                        "ends_at": {"type": "string"},
                        "error_limit": {"type": "number"},
                    },
                },
                "APIToken": {
                    "type": "object",
                    "properties": {
                        "id": {"type": "string"},
                        "actor_id": {"type": "string"},
                        "name": {"type": "string"},
                        "scopes": {"type": "array", "items": {"type": "string"}},
                        "token": {"type": "string"},
                    },
                },
                "Error": {"type": "object", "properties": {"error": {"type": "string"}}},
            },
        },
        "security": [{"bearerAuth": []}, {"cookieAuth": []}],
    }
    OUT.write_text(json.dumps(doc, indent=2) + "\n", encoding="utf-8")
    print(f"wrote {OUT} with {len(paths)} paths and {len(routes)} operations")


if __name__ == "__main__":
    main()
