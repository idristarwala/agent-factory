"""Write JSON and Markdown scorecards for the live-domain proof."""

from __future__ import annotations

import json
from pathlib import Path
from typing import Any


def _fmt(value: Any) -> str:
    if value is None:
        return "—"
    if isinstance(value, float):
        return f"{value:.4f}"
    return str(value)


def _audit_state(report: dict[str, Any]) -> str:
    audit = report.get("audit")
    if not audit:
        return "not run yet"
    return "passed" if audit.get("passed") else "failed"


def render_markdown(report: dict[str, Any]) -> str:
    lines = [
        "# Live-domain proof scorecard",
        "",
        f"- Mode: `{report.get('mode')}`",
        f"- Commit: `{report.get('commit')}`",
        f"- Spend cap USD: `{report.get('spend_cap_usd')}`",
        f"- Spent USD: `{_fmt(report.get('spent_usd'))}`",
        f"- Stopped early: `{report.get('stopped_early')}`",
    ]
    attempts = report.get("attempts") or []
    if attempts:
        lines.append("- Attempts:")
        for index, attempt in enumerate(attempts, start=1):
            lines.append(
                "- Attempt {n}: cap `{cap}` USD, spent before `{before}`, spent after `{after}`".format(
                    n=index,
                    cap=attempt.get("cap_usd"),
                    before=_fmt(attempt.get("spent_before_usd")),
                    after=_fmt(attempt.get("spent_after_usd")),
                )
            )
    lines.extend([
        f"- Worker: `{report.get('worker_model')}`",
        f"- Steward: `{report.get('steward_model')}`",
        f"- Judge: `{report.get('judge_model')}`",
        f"- Arbiter: `{report.get('arbiter_model')}`",
        f"- Models the proxy saw: `{', '.join(report.get('models_seen') or []) or 'none'}`",
        f"- Sealed: `{report.get('sealed')}`",
        f"- Transcript audit: `{_audit_state(report)}`",
        f"- Temperature: `{(report.get('sampling') or {}).get('temperature')}`",
        f"- Seed: `{(report.get('sampling') or {}).get('seed')}`",
        "",
        (
            "This scorecard records a dry-run with a fake provider. Those numbers are not evidence of live accuracy."
            if report.get("mode") != "live"
            else "This scorecard records a live run of goal-plus-data builds."
        ),
        "",
        "| Domain | Metric | Team | Single | Baseline | Build USD | Team run USD | Single run USD | Team errors | Single errors |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ])
    for row in report.get("domains") or []:
        unfinished = bool(row.get("unfinished") or row.get("build_error"))
        team = None if unfinished or (row.get("team") or {}).get("unfinished") else (row.get("team") or {}).get("value")
        single = None if unfinished or (row.get("single") or {}).get("unfinished") else (row.get("single") or {}).get("value")
        baseline = (row.get("baseline") or {}).get("value")
        lines.append(
            "| {id} | {metric} | {team} | {single} | {baseline} | {build} | {team_cost} | {single_cost} | {team_err} | {single_err} |".format(
                id=row.get("id"),
                metric=row.get("metric"),
                team=_fmt(team),
                single=_fmt(single),
                baseline=_fmt(baseline),
                build=_fmt(row.get("build_cost_usd")),
                team_cost=_fmt((row.get("team") or {}).get("cost_usd")),
                single_cost=_fmt((row.get("single") or {}).get("cost_usd")),
                team_err=_fmt((row.get("team") or {}).get("errors")),
                single_err=_fmt((row.get("single") or {}).get("errors")),
            )
        )
    lines.extend(["", "## Honest summary", ""])
    summary = report.get("summary") or "No summary was written."
    lines.append(summary)
    lines.extend(["", "## Limitations", ""])
    for item in report.get("limitations") or []:
        lines.append(f"- {item}")
    lines.append("")
    return "\n".join(lines)


def write_results(out_dir: Path, report: dict[str, Any]) -> None:
    out_dir.mkdir(parents=True, exist_ok=True)
    results = out_dir / "results.json"
    scorecard = out_dir / "SCORECARD.md"
    results_tmp = out_dir / "results.json.tmp"
    scorecard_tmp = out_dir / "SCORECARD.md.tmp"
    results_tmp.write_text(json.dumps(report, indent=2) + "\n", encoding="utf-8")
    scorecard_tmp.write_text(render_markdown(report), encoding="utf-8")
    results_tmp.replace(results)
    scorecard_tmp.replace(scorecard)
