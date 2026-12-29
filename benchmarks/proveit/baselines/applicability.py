"""Map each baseline onto applicable tasks. Inapplicable pairs are marked, not scored."""

from __future__ import annotations

from ..catalog import catalog

METHODS = {
    "seasonal_naive": {"forecasting"},
    "ets": {"forecasting"},
    "prophet": {"forecasting"},
    "lightgbm": {"forecasting"},
    "isolation_forest": {"anomaly"},
    "stl_residuals": {"anomaly"},
    "sql_group_by": {"slice_search"},
    "single_llm": {"classification", "single_llm", "multi_turn", "tools", "forecasting", "anomaly", "slice_search"},
}


def applicability() -> list[dict[str, str]]:
    rows = []
    for domain in catalog():
        tasks = set(domain.get("tasks") or [])
        for method, needed in METHODS.items():
            applicable = bool(tasks & needed) or (method == "single_llm")
            rows.append(
                {
                    "domain_id": domain["id"],
                    "method": method,
                    "status": "applicable" if applicable else "not_applicable",
                }
            )
    return rows


def is_applicable(domain_id: str, method: str) -> bool:
    for row in applicability():
        if row["domain_id"] == domain_id and row["method"] == method:
            return row["status"] == "applicable"
    return False
