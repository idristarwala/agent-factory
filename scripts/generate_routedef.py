#!/usr/bin/env python3
"""Generate internal/api/routedef_table.go from HTTPRoutes() plus the security policy."""

from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
ROUTES = (ROOT / "internal" / "api" / "routes.go").read_text(encoding="utf-8")
OUT = ROOT / "internal" / "api" / "routedef_table.go"

ROUTE_RE = re.compile(r'\{"([A-Z]+)",\s*"([^"]+)"\}')


def webhook(path: str) -> bool:
    parts = path.strip("/").split("/")
    return (
        len(parts) == 6
        and parts[0] == "api"
        and parts[1] == "domains"
        and parts[3] == "triggers"
        and parts[4] == "webhook"
        and parts[2]
        and parts[5]
    )


def public(path: str) -> bool:
    return path in {
        "/healthz",
        "/readyz",
        "/api/openapi.json",
        "/api/v1/openapi.json",
        "/api/auth/login",
        "/api/auth/oidc",
        "/api/auth/oidc/login",
        "/api/auth/oidc/callback",
        "/api/mcp/oauth/callback",
    } or webhook(path)


def required_scope(method: str, path: str) -> str:
    if method in {"OPTIONS", "HEAD"}:
        return ""
    if method == "GET":
        if path.startswith("/api/tokens") or path.startswith("/api/actors") or path.startswith("/api/sessions"):
            return "owner"
        if "/holdout-split" in path or path.startswith("/api/proveit/holdouts"):
            return "policy"
        if path == "/api/cases" or path.startswith("/api/cases/") or path == "/api/proposals" or path.startswith("/api/proposals/"):
            return "decide"
        if path.startswith("/api/findings"):
            return "findings"
        if path.startswith("/api/reports"):
            return "decide"
        if path in {"/api/status", "/api/metrics", "/api/auth/me", "/api/auth/oidc"} or path.startswith("/api/v1/openapi"):
            return ""
        if path in {"/healthz", "/readyz", "/api/openapi.json"}:
            return ""
        if path == "/metrics":
            return "owner"
        return "decide"
    if path.startswith("/api/tokens") or path.startswith("/api/actors") or path.startswith("/api/sessions"):
        return "owner"
    if (
        path in {"/api/decide", "/api/corrections", "/api/feedback", "/api/approvals/bulk-decide"}
        or path.endswith("/decide")
        or "/conflicts/" in path
        or path.endswith("/answer")
        or "/claim" in path
        or "/deferred/" in path
        or (path.endswith("/confirm") and path.startswith("/api/intake/"))
    ):
        return "decide"
    if (
        path in {"/api/preview", "/api/authorize", "/api/execute", "/api/settle"}
        or "/authorizations/" in path
        or "/deliveries/" in path
        or path.startswith("/api/actions")
    ):
        return "act"
    if path == "/api/findings" and method == "POST":
        return "findings"
    if path in {"/api/admit", "/api/cases", "/api/observe", "/api/propose", "/api/check"} or path.endswith("/turns") or "/specialists" in path:
        return "decide"
    if path == "/api/auth/logout":
        return ""
    if public(path) or path == "/metrics":
        return ""
    return "policy"


# These define a domain, which only an owner may do.
OWNER_ONLY = {("POST", "/api/swarms/builds"), ("POST", "/api/domains/{id}/improve"), ("POST", "/api/domains/{id}/spending")}

# Handlers already let a caller manage their own tokens and sessions.
# The engine asks for an owner only when the caller acts on someone else.
SELF_SERVICE = {
    ("GET", "/api/tokens"),
    ("POST", "/api/tokens"),
    ("DELETE", "/api/tokens/{id}"),
    ("POST", "/api/tokens/{id}"),
    ("GET", "/api/sessions"),
    ("DELETE", "/api/sessions/{id}"),
    ("POST", "/api/sessions/{id}"),
}

# Handlers check the domain's decide or policy grant, so a global owner or
# policy role is the wrong gate. A clerk without that grant is still refused.
DOMAIN_AUTHORITY = {
    ("POST", "/api/standing-permissions"),
    ("POST", "/api/standing-permissions/{id}/extend"),
    ("POST", "/api/pins"),
    ("DELETE", "/api/pins/{id}"),
    ("POST", "/api/pins/{id}/release"),
    ("POST", "/api/domains/{id}/pins"),
    ("DELETE", "/api/domains/{id}/pins/{pin}"),
    ("POST", "/api/approvals/bulk-preview"),
    ("POST", "/api/lessons/confirm-understanding"),
    ("POST", "/api/feedback/confirm"),
    ("POST", "/api/lessons/pause"),
    ("POST", "/api/lessons/withdraw"),
    ("POST", "/api/lessons/activate"),
    ("POST", "/api/lessons/classify"),
    ("POST", "/api/patterns/{id}/review"),
    ("POST", "/api/cases/{id}/board"),
}


def privileged(method: str, path: str) -> bool:
    if method in {"GET", "HEAD", "OPTIONS"}:
        return False
    return any(
        [
            path.startswith("/api/investigations"),
            path.startswith("/api/swarms/"),
            path.endswith("/improve"),
            path.startswith("/api/rules/"),
            path.startswith("/api/domains/") and "/rules" in path,
            path.endswith("/past-answers"),
            path.endswith("/spending"),
            path.startswith("/api/proveit/"),
            path == "/api/lessons/reassess",
            path == "/api/generality",
            path.startswith("/api/learning-curves"),
            path.startswith("/api/outcomes"),
            path.startswith("/api/outcome-autonomy"),
            path.startswith("/api/backtests"),
            path == "/api/mcp/oauth/start",
            "/mode" in path,
            "/triggers" in path,
            "/pipelines" in path,
            "/addons" in path,
            "/check-drafts/" in path and path.endswith("/confirm"),
            path.startswith("/api/gaps/") and path.endswith("/draft"),
            path == "/api/discovery-runs",
            path.startswith("/api/stats/"),
            path == "/api/business-value",
            path.startswith("/api/benchmarks/"),
            path.startswith("/api/challenges"),
            path == "/api/done-criteria/validate",
            "/done-criteria/evaluate" in path,
            path == "/api/triage",
            path.startswith("/api/triage/"),
            path == "/api/tool-trust/record",
            path == "/api/critic/review",
            path.startswith("/api/critic-reviews/") and path.endswith("/approve"),
            path.startswith("/api/wiki/"),
            "/holdout-split" in path,
        ]
    )


def rate_bucket(method: str, path: str) -> str:
    if path in {"/api/auth/login", "/api/auth/oidc/login", "/api/auth/oidc/callback"}:
        return "login"
    if webhook(path):
        return "webhook"
    if method != "POST":
        return ""
    if path in {
        "/api/propose",
        "/api/lessons/assess",
        "/api/lessons/preview-activation",
        "/api/evaluations",
        "/api/investigations",
        "/api/swarms/builds",
        "/api/domains/{id}/improve",
        "/api/domains/{id}/rules",
        "/api/domains/{id}/rules/learn",
        "/api/triage",
        "/api/lessons/reassess",
        "/api/generality",
        "/api/proveit/discover",
        "/api/feedback",
    }:
        return "llm"
    if path.startswith("/api/learning-curves") or path.startswith("/api/backtests") or (
        path.startswith("/api/gaps/") and path.endswith("/draft")
    ):
        return "llm"
    if path.endswith("/turns") or path.endswith("/evaluate") or "/specialists/" in path:
        return "llm"
    return ""


def confined(method: str, path: str) -> list[tuple[str, str, str]]:
    fields: list[tuple[str, str, str]] = []
    if method == "POST" and path == "/api/domains/load":
        fields.append(("path", "json", "read"))
    if method == "POST" and path == "/api/addons":
        fields.append(("path", "json", "read"))
    if method == "POST" and path in {"/api/domains/{id}/evaluate", "/api/evaluations"}:
        fields.append(("cases_path", "json", "read"))
    if method == "POST" and path in {"/api/proveit/scorecard", "/api/benchmarks/submissions"}:
        fields.append(("out_dir", "json", "write"))
    if method == "POST" and path == "/api/challenges/packs":
        fields.append(("path", "json", "read"))
    if method == "GET" and path == "/api/proveit/scorecard/{version}":
        fields.append(("version", "path", "segment"))
    if method == "GET" and path == "/api/reports/scorecard/{version}":
        fields.append(("version", "path", "segment"))
    return fields


def go_string(value: str) -> str:
    return '"' + value.replace("\\", "\\\\").replace('"', '\\"') + '"'


def main() -> int:
    routes = ROUTE_RE.findall(ROUTES)
    if len(routes) < 250:
        print(f"expected 250+ routes, got {len(routes)}", file=sys.stderr)
        return 1
    lines = [
        "// Code generated by scripts/generate_routedef.py. DO NOT EDIT.",
        "",
        "package api",
        "",
        "func generatedRouteDescriptors() []RouteDescriptor {",
        "	return []RouteDescriptor{",
    ]
    for method, path in routes:
        scope = required_scope(method, path)
        read_scope = scope if method in {"GET", "HEAD"} else ""
        write_scope = scope if method not in {"GET", "HEAD", "OPTIONS"} else ""
        min_auth = "owner_or_policy" if privileged(method, path) else ""
        if min_auth == "" and (read_scope in {"owner", "policy"} or write_scope in {"owner", "policy"}):
            min_auth = "owner_or_policy"
        if (method, path) in SELF_SERVICE or (method, path) in DOMAIN_AUTHORITY:
            min_auth = ""
        if (method, path) in OWNER_ONLY:
            min_auth = "owner"
        bucket = rate_bucket(method, path)
        fields = confined(method, path)
        field_src = "nil"
        if fields:
            parts = []
            for name, source, mode in fields:
                parts.append(
                    "{Name: %s, Source: %s, Mode: %s}"
                    % (go_string(name), go_string(source), go_string(mode))
                )
            field_src = "[]ConfinedPathField{" + ", ".join(parts) + "}"
        lines.append(
            "		{Method: %s, Path: %s, ReadScope: %s, WriteScope: %s, MinAuthority: %s, RateLimitBucket: %s, ConfinedPathFields: %s, Public: %s, Webhook: %s},"
            % (
                go_string(method),
                go_string(path),
                go_string(read_scope),
                go_string(write_scope),
                go_string(min_auth),
                go_string(bucket),
                field_src,
                "true" if public(path) else "false",
                "true" if webhook(path) else "false",
            )
        )
    lines.extend(["	}", "}", ""])
    OUT.write_text("\n".join(lines), encoding="utf-8")
    print(f"wrote {OUT} ({len(routes)} routes)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
