#!/usr/bin/env python3
"""Score findings from outside the agents' reach. Every method goes through this one scorer."""

from __future__ import annotations

import argparse
import csv
import datetime as dt
import json
import sys
from itertools import combinations
from pathlib import Path

HERE = Path(__file__).resolve().parent
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))
RULES = MANIFEST["scoring"]
KINDS = ("planted", "quiet", "holiday")


class BadAnswer(ValueError):
    """The answer file cannot be read as a list of findings."""


class Places:
    """Turns a context into the store and product pairs it covers, so two names for one place count the same."""

    def __init__(self, folder: Path):
        stores, products, suppliers = (self._rows(folder / f"{name}.csv") for name in ("stores", "products", "suppliers"))
        supplier = {row["supplier_id"]: row for row in suppliers}
        self.cells = [{**supplier[p["supplier_id"]], **p, **s} for s in stores for p in products]
        self.columns = set(self.cells[0])

    @staticmethod
    def _rows(path: Path) -> list[dict]:
        with path.open(encoding="utf-8", newline="") as handle:
            return list(csv.DictReader(handle))

    def covered(self, context: dict) -> set[int]:
        if not isinstance(context, dict) or set(context) - self.columns:
            return set()
        wanted = {key: {str(v) for v in (value if isinstance(value, list) else [value])} for key, value in context.items()}
        return {i for i, cell in enumerate(self.cells) if all(cell[key] in values for key, values in wanted.items())}

    def overlap(self, left: dict, right: dict) -> float:
        a, b = self.covered(left), self.covered(right)
        return len(a & b) / len(a | b) if a and b else 0.0


def f1(given: list, wanted: list) -> float:
    a, b = {str(x) for x in given}, {str(x) for x in wanted}
    return 2 * len(a & b) / (len(a) + len(b)) if a and b else 0.0


def same_period(given, wanted) -> bool:
    if wanted is None:
        return True
    try:
        gap = dt.date.fromisoformat(str(given)[:10]) - dt.date.fromisoformat(wanted)
    except ValueError:
        return False
    return abs(gap.days) <= RULES["period_days"]


def compare(finding: dict, truth: dict, places: Places) -> dict | None:
    """Specificity of one finding against one planted problem, or None when it is not that problem."""
    best = None
    for facet in truth["facets"]:
        context = places.overlap(finding["context"], facet["context"])
        if context < RULES["context_overlap"]:
            continue
        variables = f1(finding["variables"], facet["variables"])
        if variables < RULES["variables_f1"] or finding["relationship"] not in facet["relationships"]:
            continue
        period = same_period(finding.get("from"), truth["from"])
        found = {
            "specificity": (context * (1.0 if period else 0.5) + variables + 1.0) / 3,
            "context": context, "variables": variables, "period": period, "primary": facet["primary"],
        }
        if best is None or (found["primary"], found["specificity"]) > (best["primary"], best["specificity"]):
            best = found
    if best:
        cause = finding.get("cause") or {}
        entity = cause.get("entity") if isinstance(cause.get("entity"), dict) else None
        right_place = entity is not None and places.overlap(entity, truth["cause"]["entity"]) >= RULES["context_overlap"]
        best["cause"] = bool(cause.get("table") in truth["cause"]["tables"] and right_place)
    return best


def checked(findings) -> list[dict]:
    if not isinstance(findings, list):
        raise BadAnswer("findings must be a list")
    for finding in findings:
        if not isinstance(finding, dict):
            raise BadAnswer("a finding must be an object")
        if not isinstance(finding.get("context"), dict) or not isinstance(finding.get("variables"), list):
            raise BadAnswer("a finding needs a context object and a list of variables")
        if not isinstance(finding.get("relationship"), str):
            raise BadAnswer("a finding needs a relationship")
        if not isinstance(finding.get("cause") or {}, dict):
            raise BadAnswer("a cause must be an object")
    return findings


def dollars(finding: dict) -> float | None:
    value = finding.get("impact_usd")
    return float(value) if isinstance(value, (int, float)) and not isinstance(value, bool) and 0 <= value < float("inf") else None


def score_dataset(findings: list[dict], sealed: dict, places: Places) -> dict:
    findings = checked(findings)
    truths = sealed["truths"]
    pairs = []
    for f, finding in enumerate(findings):
        for t, truth in enumerate(truths):
            found = compare(finding, truth, places)
            if found:
                pairs.append((found["primary"], found["cause"], found["specificity"], -f, -t, found))
    matched: dict[int, tuple[int, dict]] = {}
    used: set[int] = set()
    for *_, f, t, found in sorted(pairs, key=lambda pair: pair[:5], reverse=True):
        if -f not in used and -t not in matched:
            matched[-t] = (-f, found)
            used.add(-f)
    false = len(findings) - len(matched)
    result = {"kind": sealed["kind"], "findings": len(findings), "true": len(matched), "false": false, "planted": len(truths)}
    if not truths:
        return result
    ranked = []
    for left, right in combinations(range(len(truths)), 2):
        known = truths[left]["impact_usd"] > truths[right]["impact_usd"]
        claims = [dollars(findings[matched[t][0]]) if t in matched else None for t in (left, right)]
        ranked.append(None not in claims and claims[0] != claims[1] and (claims[0] > claims[1]) == known)
    close = 0
    for t, (f, _) in matched.items():
        claimed, real = dollars(findings[f]), truths[t]["impact_usd"]
        close += claimed is not None and abs(claimed - real) <= RULES["impact_tolerance"] * real
    result.update(
        with_cause=sum(found["cause"] and found["primary"] for _, found in matched.values()),
        pairs=len(ranked), pairs_right=sum(ranked), impact_close=close,
        specificity=round((sum(found["specificity"] for _, found in matched.values()) - RULES["false_finding_penalty"] * false) / len(truths), 4),
        found=sorted(truths[t]["problem"] for t in matched), missed=sorted(x["problem"] for t, x in enumerate(truths) if t not in matched),
    )
    return result


def rate(part: float, whole: float) -> float | None:
    return round(part / whole, 4) if whole else None


def summarize(results: dict[str, dict], failed: dict[str, str], cost_usd: float | None, turns: int | None) -> dict:
    """A dataset that failed counts as all of its problems missed, and blocks the pass. It is never an empty answer."""
    def total(field: str, kinds=KINDS) -> float:
        return sum(row.get(field, 0) for row in results.values() if row["kind"] in kinds)

    planted = total("planted")
    false_rates = {}
    for kind in KINDS:
        rows = [row for row in results.values() if row["kind"] == kind]
        entry = {"datasets": len(rows), "findings": total("findings", (kind,)), "false": total("false", (kind,))}
        entry["fdr"] = rate(entry["false"], entry["findings"]) if entry["findings"] else 0.0
        entry["datasets_with_false_finding"] = sum(row["false"] > 0 for row in rows)
        entry["passes"] = bool(rows) and entry["fdr"] <= RULES["max_fdr"]
        false_rates[kind] = entry
    confirmed = total("true")
    return {
        "recall": {
            "problems": rate(total("true"), planted),
            "problems_with_cause": rate(total("with_cause"), planted),
            "planted": planted,
        },
        "false_discoveries": false_rates,
        "holiday_false_positive_rate": rate(false_rates["holiday"]["datasets_with_false_finding"], false_rates["holiday"]["datasets"]),
        "root_cause_accuracy": rate(total("with_cause"), confirmed),
        "impact": {"ranking_accuracy": rate(total("pairs_right"), total("pairs")), "within_half": rate(total("impact_close"), confirmed)},
        "specificity": round(sum(row["specificity"] for row in results.values() if "specificity" in row) / max(1, false_rates["planted"]["datasets"]), 4),
        "cost": {"usd": cost_usd, "usd_per_true_finding": None if cost_usd is None else rate(cost_usd, confirmed), "turns": turns},
        "failed": failed,
        "fdr_gate": "fail" if failed or not all(entry["passes"] for entry in false_rates.values()) else "pass",
    }


def score_run(predictions: dict, agent_dir: Path, sealed_dir: Path, cost_usd: float | None = None, turns: int | None = None) -> dict:
    """`predictions` maps a dataset id to {"findings": [...]} or {"error": "..."}."""
    results, failed = {}, {}
    sealed = {path.stem: json.loads(path.read_text(encoding="utf-8")) for path in sorted(sealed_dir.glob("*.json"))}
    if not sealed:
        raise SystemExit(f"no sealed answers in {sealed_dir}")
    unknown = set(predictions) - set(sealed)
    if unknown:
        raise SystemExit(f"predictions for unknown datasets: {sorted(unknown)}")
    for dataset, answer in sealed.items():
        given = predictions.get(dataset) or {"error": "no answer"}
        try:
            if "error" in given:
                raise BadAnswer(given["error"])
            results[dataset] = score_dataset(given.get("findings"), answer, Places(agent_dir / dataset))
        except BadAnswer as problem:
            failed[dataset] = str(problem)
            results[dataset] = {
                "kind": answer["kind"], "findings": 0, "true": 0, "false": 0, "planted": len(answer["truths"]),
                "pairs": len(list(combinations(answer["truths"], 2))), "error": str(problem),
            }
    return {"summary": summarize(results, failed, cost_usd, turns), "datasets": results}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--predictions", type=Path, required=True)
    parser.add_argument("--agent-dir", type=Path, required=True)
    parser.add_argument("--sealed-dir", type=Path, required=True)
    args = parser.parse_args(argv)
    report = score_run(json.loads(args.predictions.read_text(encoding="utf-8")), args.agent_dir, args.sealed_dir)
    print(json.dumps(report["summary"], indent=1))
    return 0


if __name__ == "__main__":
    sys.exit(main())
