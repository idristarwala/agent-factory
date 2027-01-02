"""Typed Python client for the Agent Factory HTTP API."""

from __future__ import annotations

import json
import urllib.error
import urllib.parse
import urllib.request
from typing import Any, Iterator


class AgentFactoryClient:
    def __init__(self, base_url: str, token: str = "", timeout: float = 30.0) -> None:
        self.base_url = base_url.rstrip("/")
        self.token = token
        self.timeout = timeout

    def _request(self, method: str, path: str, body: Any | None = None, accept: str = "application/json") -> Any:
        data = None if body is None else json.dumps(body).encode("utf-8")
        req = urllib.request.Request(self.base_url + path, data=data, method=method)
        if body is not None:
            req.add_header("Content-Type", "application/json")
        req.add_header("Accept", accept)
        if self.token:
            req.add_header("Authorization", "Bearer " + self.token)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                raw = resp.read()
        except urllib.error.HTTPError as err:
            detail = err.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"agent-factory {method} {path}: HTTP {err.code}: {detail}") from err
        if not raw:
            return {}
        text = raw.decode("utf-8")
        if "json" not in accept:
            return text
        return json.loads(text)

    def health(self) -> dict[str, Any]:
        return self._request("GET", "/healthz")

    def ready(self) -> dict[str, Any]:
        return self._request("GET", "/readyz")

    def openapi(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/openapi.json")

    def status(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/status")

    def me(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/auth/me")

    def login(self, token: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/auth/login", {"token": token})

    def oidc_status(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/auth/oidc")

    def load_domain(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/domains/load", body)

    def admit(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/cases", body)

    def get_case(self, case_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/cases/" + urllib.parse.quote(case_id, safe=""))

    def list_cases(self) -> Any:
        return self._request("GET", "/api/v1/cases")

    def decide(self, proposal_id: str, verdict: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/decide", {"proposal_id": proposal_id, "verdict": verdict})

    def turn(self, case_id: str, message: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/cases/" + urllib.parse.quote(case_id, safe="") + "/turns", {"message": message})

    def stream_turn(self, case_id: str, message: str, on_chunk: Any | None = None) -> str:
        data = json.dumps({"message": message}).encode("utf-8")
        path = "/api/v1/cases/" + urllib.parse.quote(case_id, safe="") + "/turns?stream=1"
        req = urllib.request.Request(self.base_url + path, data=data, method="POST")
        req.add_header("Content-Type", "application/json")
        req.add_header("Accept", "text/event-stream")
        if self.token:
            req.add_header("Authorization", "Bearer " + self.token)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                parts: list[str] = []
                while True:
                    chunk = resp.read(1024)
                    if not chunk:
                        break
                    text = chunk.decode("utf-8")
                    parts.append(text)
                    if on_chunk is not None:
                        on_chunk(text)
                return "".join(parts)
        except urllib.error.HTTPError as err:
            detail = err.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"agent-factory POST {path}: HTTP {err.code}: {detail}") from err

    def iter_stream_turn(self, case_id: str, message: str) -> Iterator[dict[str, str]]:
        data = json.dumps({"message": message}).encode("utf-8")
        path = "/api/v1/cases/" + urllib.parse.quote(case_id, safe="") + "/turns?stream=1"
        req = urllib.request.Request(self.base_url + path, data=data, method="POST")
        req.add_header("Content-Type", "application/json")
        req.add_header("Accept", "text/event-stream")
        if self.token:
            req.add_header("Authorization", "Bearer " + self.token)
        try:
            with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                event = "message"
                payload = ""
                buf = ""
                while True:
                    chunk = resp.read(1024)
                    if not chunk:
                        break
                    buf += chunk.decode("utf-8")
                    while "\n" in buf:
                        line, buf = buf.split("\n", 1)
                        line = line.rstrip("\r")
                        if line.startswith("event:"):
                            event = line[6:].strip()
                        elif line.startswith("data:"):
                            payload += ("\n" if payload else "") + line[5:].strip()
                        elif line == "":
                            if payload or event != "message":
                                yield {"event": event, "data": payload}
                            event = "message"
                            payload = ""
                if payload:
                    yield {"event": event, "data": payload}
        except urllib.error.HTTPError as err:
            detail = err.read().decode("utf-8", errors="replace")
            raise RuntimeError(f"agent-factory POST {path}: HTTP {err.code}: {detail}") from err

    def read_stream(self, case_id: str, offset: str = "-1") -> str:
        return self._request(
            "GET",
            "/api/v1/streams/cases/" + urllib.parse.quote(case_id, safe="") + "?offset=" + urllib.parse.quote(offset, safe=""),
            None,
            "text/plain",
        )

    def list_actors(self) -> Any:
        return self._request("GET", "/api/v1/actors")

    def upsert_actor(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/actors", body)

    def list_tokens(self) -> Any:
        return self._request("GET", "/api/v1/tokens")

    def issue_token(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/tokens", body)

    def revoke_token(self, token_id: str) -> dict[str, Any]:
        return self._request("DELETE", "/api/v1/tokens/" + urllib.parse.quote(token_id, safe=""))

    def list_sessions(self) -> Any:
        return self._request("GET", "/api/v1/sessions")

    def list_standing_permissions(self) -> Any:
        return self._request("GET", "/api/v1/standing-permissions")

    def grant_standing(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/standing-permissions", body)

    def standing_budget(self, permission_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/standing-permissions/" + urllib.parse.quote(permission_id, safe="") + "/budget")

    def withdraw_standing(self, permission_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/standing-permissions/" + urllib.parse.quote(permission_id, safe="") + "/withdraw", {})

    def cosign_authorization(self, authorization_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/authorizations/" + urllib.parse.quote(authorization_id, safe="") + "/cosign", {})

    def list_overrides(self) -> Any:
        return self._request("GET", "/api/v1/overrides")

    def cosign_override(self, override_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/overrides/" + urllib.parse.quote(override_id, safe="") + "/cosign", {})

    def list_check_drafts(self) -> Any:
        return self._request("GET", "/api/v1/check-drafts")

    def confirm_check_draft(self, draft_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/check-drafts/" + urllib.parse.quote(draft_id, safe="") + "/confirm", {})

    def backtest_check_draft(self, draft_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/check-drafts/" + urllib.parse.quote(draft_id, safe="") + "/backtest", {})

    def backtest_check(self, domain_id: str, check: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/checks/backtest", {"domain_id": domain_id, "check": check})

    def drift_attribution(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/drift/attribution?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def start_mcp_oauth(self, domain_id: str, server: str, redirect_url: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/mcp/oauth/start", {"domain_id": domain_id, "server": server, "redirect_url": redirect_url})

    def list_memories(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/memories?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def promote_memory(self, memory_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/memories/" + urllib.parse.quote(memory_id, safe="") + "/promote", {})

    def quarantine_memory(self, memory_id: str, reason: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/memories/" + urllib.parse.quote(memory_id, safe="") + "/quarantine", {"reason": reason})

    def list_deferred(self) -> Any:
        return self._request("GET", "/api/v1/deferred")

    def resolve_deferred(self, deferred_id: str, approved: bool) -> dict[str, Any]:
        return self._request("POST", "/api/v1/deferred/" + urllib.parse.quote(deferred_id, safe="") + "/resolve", {"approved": approved})

    def start_investigation(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/investigations", body)

    def list_investigations(self, domain_id: str = "") -> Any:
        path = "/api/v1/investigations"
        if domain_id:
            path += "?domain_id=" + urllib.parse.quote(domain_id, safe="")
        return self._request("GET", path)

    def get_investigation(self, investigation_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe=""))

    def investigation_results(self, investigation_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/results")

    def cancel_investigation(self, investigation_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/cancel", {})

    def investigation_findings(self, investigation_id: str) -> Any:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/findings")

    def post_investigation_finding(self, investigation_id: str, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/findings", body)

    def investigation_hypotheses(self, investigation_id: str) -> Any:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/hypotheses")

    def investigation_rounds(self, investigation_id: str) -> Any:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/rounds")

    def investigation_partitions(self, investigation_id: str) -> Any:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/partitions")

    def list_hypotheses(self, domain_id: str = "", investigation_id: str = "") -> Any:
        params = []
        if domain_id:
            params.append("domain_id=" + urllib.parse.quote(domain_id, safe=""))
        if investigation_id:
            params.append("investigation_id=" + urllib.parse.quote(investigation_id, safe=""))
        path = "/api/v1/hypotheses"
        if params:
            path += "?" + "&".join(params)
        return self._request("GET", path)

    def investigation_tree(self, investigation_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/tree")

    def investigation_traces(self, investigation_id: str) -> Any:
        return self._request("GET", "/api/v1/investigations/" + urllib.parse.quote(investigation_id, safe="") + "/traces")

    def list_patterns_by_impact(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/patterns?domain_id=" + urllib.parse.quote(domain_id, safe="") + "&sort=impact")

    def list_data_requests(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/data-requests?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def list_experiments(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/outcomes/experiments?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def record_experiment(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/outcomes/experiments", body)

    def list_rollouts(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/rollouts?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def propose_rollout(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/rollouts", body)

    def start_rollout(self, rollout_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/rollouts/" + urllib.parse.quote(rollout_id, safe="") + "/start", {})

    def observe_rollout(self, rollout_id: str, rows: list[dict[str, Any]]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/rollouts/" + urllib.parse.quote(rollout_id, safe="") + "/observe", {"rows": rows})

    def stop_rollout(self, rollout_id: str, reason: str = "") -> dict[str, Any]:
        return self._request("POST", "/api/v1/rollouts/" + urllib.parse.quote(rollout_id, safe="") + "/stop", {"reason": reason})

    def record_outcome(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/outcomes", body)

    def record_outcome_batch(self, outcomes: list[dict[str, Any]]) -> Any:
        return self._request("POST", "/api/v1/outcomes/batch", {"outcomes": outcomes})

    def list_outcomes(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/outcomes?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def list_predictions(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/predictions?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def forecast_calibration(self, domain_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/calibration?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def pull_outcomes(self, domain_id: str) -> Any:
        return self._request("POST", "/api/v1/outcomes/pull", {"domain_id": domain_id})

    def run_backtest(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/backtests", body)

    def list_backtests(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/backtests?domain_id=" + urllib.parse.quote(domain_id, safe=""))

    def get_backtest(self, backtest_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/backtests/" + urllib.parse.quote(backtest_id, safe=""))

    def run_rolling_backtest(self, domain_id: str, horizon: str, cutoffs: list[str]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/backtests/rolling", {"domain_id": domain_id, "horizon": horizon, "cutoffs": cutoffs})

    def reassess_lessons(self, domain_id: str = "") -> Any:
        return self._request("POST", "/api/v1/lessons/reassess", {"domain_id": domain_id})

    def run_generality(self, body: dict[str, Any] | None = None) -> dict[str, Any]:
        return self._request("POST", "/api/v1/generality", body or {})

    def list_generality(self) -> Any:
        return self._request("GET", "/api/v1/generality")

    def get_generality(self, report_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/generality/" + urllib.parse.quote(report_id, safe=""))

    def run_learning_curve(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/learning-curves", body)

    def list_learning_curves(self) -> Any:
        return self._request("GET", "/api/v1/learning-curves")

    def get_learning_curve(self, run_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/learning-curves/" + urllib.parse.quote(run_id, safe=""))

    def resume_learning_curve(self, run_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/learning-curves/" + urllib.parse.quote(run_id, safe="") + "/resume", {})

    def holdout_split(self, domain_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/holdout-split")

    def discovery_cases(self, domain_id: str) -> Any:
        return self._request("GET", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/discovery-cases")

    def start_discovery_run(self, domain_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/discovery-runs", {"domain_id": domain_id})

    def get_discovery_run(self, run_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/discovery-runs/" + urllib.parse.quote(run_id, safe=""))

    def record_hypothesis(self, run_id: str, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/discovery-runs/" + urllib.parse.quote(run_id, safe="") + "/hypotheses", body)

    def close_discovery_run(self, run_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/discovery-runs/" + urllib.parse.quote(run_id, safe="") + "/close", {})

    def validate_pattern(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/patterns/validate", body)

    def get_pattern(self, pattern_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/patterns/" + urllib.parse.quote(pattern_id, safe=""))

    def list_patterns(self) -> Any:
        return self._request("GET", "/api/v1/patterns")

    def submit_finding(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/findings", body)

    def get_finding(self, finding_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/findings/" + urllib.parse.quote(finding_id, safe=""))

    def list_findings(self) -> Any:
        return self._request("GET", "/api/v1/findings")

    def review_pattern(self, pattern_id: str, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/patterns/" + urllib.parse.quote(pattern_id, safe="") + "/review", body)

    def pattern_audit(self, pattern_id: str) -> Any:
        return self._request("GET", "/api/v1/patterns/" + urllib.parse.quote(pattern_id, safe="") + "/audit")

    def monitor_patterns(self) -> Any:
        return self._request("POST", "/api/v1/patterns/monitor", {})

    def list_pattern_alerts(self) -> Any:
        return self._request("GET", "/api/v1/pattern-alerts")

    def ack_pattern_alert(self, alert_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/pattern-alerts/" + urllib.parse.quote(alert_id, safe="") + "/ack", {})

    def proveit_catalog(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/proveit/catalog")

    def list_proveit_baselines(self) -> Any:
        return self._request("GET", "/api/v1/proveit/baselines")

    def record_proveit_baseline(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/proveit/baselines", body)

    def get_proveit_baseline(self, run_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/proveit/baselines/" + urllib.parse.quote(run_id, safe=""))

    def list_proveit_holdouts(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/proveit/holdouts")

    def freeze_proveit_release(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/proveit/holdouts", body)

    def get_proveit_holdout(self, domain_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/proveit/holdouts/" + urllib.parse.quote(domain_id, safe=""))

    def get_proveit_fdr_gate(self) -> Any:
        return self._request("GET", "/api/v1/proveit/fdr-gate")

    def run_proveit_fdr_gate(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/proveit/fdr-gate", body)

    def run_proveit_release_gate(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/proveit/release-gate", body)

    def proveit_discover(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/proveit/discover", body)

    def list_proveit_scorecards(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/proveit/scorecards")

    def get_proveit_scorecard(self, version: str | None = None) -> dict[str, Any]:
        if version:
            return self._request("GET", "/api/v1/proveit/scorecard/" + urllib.parse.quote(version, safe=""))
        return self._request("GET", "/api/v1/proveit/scorecard")

    def generate_proveit_scorecard(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/proveit/scorecard", body)

    def stats_binomial(self, k: int, n: int) -> dict[str, Any]:
        return self._request("POST", "/api/v1/stats/binomial", {"k": k, "n": n})

    def stats_adjust(self, p_values: list[float], method: str = "benjamini_hochberg") -> dict[str, Any]:
        return self._request("POST", "/api/v1/stats/adjust", {"p_values": p_values, "method": method})

    def stats_slice_search(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/stats/slice-search", body)

    def score_business_value(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/business-value", body)

    def list_business_value(self) -> Any:
        return self._request("GET", "/api/v1/business-value")

    def get_business_value(self, run_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/business-value/" + urllib.parse.quote(run_id, safe=""))

    def prepare_public_submission(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/benchmarks/submissions", body)

    def list_public_submissions(self) -> Any:
        return self._request("GET", "/api/v1/benchmarks/submissions")

    def get_public_submission(self, submission_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/benchmarks/submissions/" + urllib.parse.quote(submission_id, safe=""))

    def record_public_submission_status(self, submission_id: str, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/benchmarks/submissions/" + urllib.parse.quote(submission_id, safe="") + "/status", body)

    def refresh_public_submission_status(self) -> dict[str, Any]:
        return self._request("POST", "/api/v1/benchmarks/status/refresh", {})

    def intake_challenge_pack(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/challenges/packs", body)

    def list_challenge_packs(self) -> Any:
        return self._request("GET", "/api/v1/challenges/packs")

    def get_challenge_pack(self, pack_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/challenges/packs/" + urllib.parse.quote(pack_id, safe=""))

    def evaluate_challenge_pack(self, pack_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/challenges/packs/" + urllib.parse.quote(pack_id, safe="") + "/evaluate", {})

    def challenge_plan(self) -> dict[str, Any]:
        return self._request("GET", "/api/v1/challenges/plan")

    def validate_done_criteria(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/done-criteria/validate", body)

    def list_done_evaluations(self, subject_kind: str = "", subject_id: str = "") -> Any:
        query = urllib.parse.urlencode({k: v for k, v in {"subject_kind": subject_kind, "subject_id": subject_id}.items() if v})
        path = "/api/v1/done-evaluations" + (("?" + query) if query else "")
        return self._request("GET", path)

    def get_done_evaluation(self, evaluation_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/done-evaluations/" + urllib.parse.quote(evaluation_id, safe=""))

    def evaluate_case_done(self, case_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/cases/" + urllib.parse.quote(case_id, safe="") + "/done-criteria/evaluate", {})

    def list_replications(self, subject_kind: str = "", subject_id: str = "") -> Any:
        query = urllib.parse.urlencode({k: v for k, v in {"subject_kind": subject_kind, "subject_id": subject_id}.items() if v})
        path = "/api/v1/replications" + (("?" + query) if query else "")
        return self._request("GET", path)

    def get_replication(self, replication_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/replications/" + urllib.parse.quote(replication_id, safe=""))

    def list_evaluator_locks(self, run_kind: str = "") -> Any:
        query = urllib.parse.urlencode({k: v for k, v in {"run_kind": run_kind}.items() if v})
        path = "/api/v1/evaluator-locks" + (("?" + query) if query else "")
        return self._request("GET", path)

    def get_evaluator_lock(self, lock_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/evaluator-locks/" + urllib.parse.quote(lock_id, safe=""))

    def build_swarm(self, body: dict[str, Any]) -> dict[str, Any]:
        """The steward builds agents for a goal in the background. Follow it with get_swarm_build.

        body may include min_skill for numeric goals, spending_limit (USD, greater than zero), and max_tokens (a whole number greater than zero). Omitted spending uses the factory default. Omitted tokens use the factory default, scaled up when the spending limit is above that default.
        """
        return self._request("POST", "/api/v1/swarms/builds", body)

    def get_swarm_build(self, build_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/swarms/builds/" + urllib.parse.quote(build_id, safe=""))

    def spending(self, domain_id: str) -> dict[str, Any]:
        """What a domain has spent, and its limit in USD."""
        return self._request("GET", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/spending")

    def set_spending(self, domain_id: str, limit: float = 0, unlimited: bool = False) -> dict[str, Any]:
        """Give a new limit in USD, or unlimited=True to have none."""
        body = {"spending_limit": limit, "unlimited_spending": unlimited}
        return self._request("POST", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/spending", body)

    def past_answers(self, domain_id: str) -> Any:
        """Past answers the evidence contradicts, and what became of them."""
        return self._request("GET", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/past-answers")

    def settle_past_answer(self, domain_id: str, case_id: str, choice: str, answer: Any = None) -> dict[str, Any]:
        """choice is "restore", "accept" or "set". Only "set" uses answer."""
        body = {"case_id": case_id, "choice": choice, "answer": answer}
        return self._request("POST", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/past-answers", body)

    def list_rules(self, domain_id: str) -> Any:
        """Every rule with its source and whether it helps or harms."""
        return self._request("GET", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/rules")

    def add_rule(self, domain_id: str, statement: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/rules", {"statement": statement})

    def learn_rules(self, domain_id: str) -> dict[str, Any]:
        """Read new feedback and look for new rules in the background."""
        return self._request("POST", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/rules/learn", {})

    def approve_rule(self, rule_id: str, reason: str = "") -> dict[str, Any]:
        return self._request("POST", "/api/v1/rules/" + urllib.parse.quote(rule_id, safe="") + "/approve", {"reason": reason})

    def pause_rule(self, rule_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/rules/" + urllib.parse.quote(rule_id, safe="") + "/pause", {})

    def improve_swarm(self, domain_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/domains/" + urllib.parse.quote(domain_id, safe="") + "/improve", {})

    def run_triage(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/triage", body)

    def get_triage_run(self, run_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/triage/" + urllib.parse.quote(run_id, safe=""))

    def list_intakes(self) -> Any:
        return self._request("GET", "/api/v1/intake")

    def get_intake(self, intake_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/intake/" + urllib.parse.quote(intake_id, safe=""))

    def confirm_intake(self, intake_id: str, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/intake/" + urllib.parse.quote(intake_id, safe="") + "/confirm", body)

    def list_tool_trust(self, domain_id: str = "") -> Any:
        path = "/api/v1/tool-trust"
        if domain_id:
            path += "?domain_id=" + urllib.parse.quote(domain_id, safe="")
        return self._request("GET", path)

    def list_critic_reviews(self, case_id: str = "") -> Any:
        path = "/api/v1/critic-reviews"
        if case_id:
            path += "?case_id=" + urllib.parse.quote(case_id, safe="")
        return self._request("GET", path)

    def get_critic_review(self, review_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/critic-reviews/" + urllib.parse.quote(review_id, safe=""))

    def approve_critic_review(self, review_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/critic-reviews/" + urllib.parse.quote(review_id, safe="") + "/approve", {})

    def list_wiki_sources(self, domain_id: str = "") -> Any:
        path = "/api/v1/wiki/sources" + (("?domain_id=" + urllib.parse.quote(domain_id, safe="")) if domain_id else "")
        return self._request("GET", path)

    def ingest_wiki_source(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/wiki/sources", body)

    def get_wiki_source(self, source_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/wiki/sources/" + urllib.parse.quote(source_id, safe=""))

    def list_wiki_pages(self, domain_id: str = "") -> Any:
        path = "/api/v1/wiki/pages" + (("?domain_id=" + urllib.parse.quote(domain_id, safe="")) if domain_id else "")
        return self._request("GET", path)

    def put_wiki_page(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/wiki/pages", body)

    def get_wiki_page(self, page_id: str) -> dict[str, Any]:
        return self._request("GET", "/api/v1/wiki/pages/" + urllib.parse.quote(page_id, safe=""))

    def lint_wiki_page(self, page_id: str) -> dict[str, Any]:
        return self._request("POST", "/api/v1/wiki/pages/" + urllib.parse.quote(page_id, safe="") + "/lint", {})

    def wiki_answer(self, body: dict[str, Any]) -> dict[str, Any]:
        return self._request("POST", "/api/v1/wiki/answer", body)

    def render_report(self, kind: str, data: dict[str, Any]) -> str:
        return self._request("POST", "/api/v1/reports/render", {"kind": kind, "data": data}, accept="text/html")

    def get_finding_report(self, finding_id: str) -> str:
        return self._request("GET", "/api/v1/findings/" + urllib.parse.quote(finding_id, safe="") + "/report", accept="text/html")

    def get_pattern_report(self, pattern_id: str) -> str:
        return self._request("GET", "/api/v1/patterns/" + urllib.parse.quote(pattern_id, safe="") + "/report", accept="text/html")

    def get_scorecard_report(self, version: str | None = None) -> str:
        if version:
            return self._request("GET", "/api/v1/reports/scorecard/" + urllib.parse.quote(version, safe=""), accept="text/html")
        return self._request("GET", "/api/v1/proveit/scorecard/report", accept="text/html")

    def get_evaluation_report(self, evaluation_id: str) -> str:
        return self._request("GET", "/api/v1/evaluations/" + urllib.parse.quote(evaluation_id, safe="") + "/report", accept="text/html")
