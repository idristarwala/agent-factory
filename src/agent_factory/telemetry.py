"""Usage reporting is off unless the operator opts in."""

from __future__ import annotations

import os

OPT_IN_ENV = "AGENT_FACTORY_TELEMETRY"


def telemetry_opted_in() -> bool:
    return os.environ.get(OPT_IN_ENV, "").strip() == "1"


def report_usage(_event: str, _payload: dict[str, object] | None = None) -> None:
    """No-op unless opted in. Phase 1 still sends nothing after opt-in."""
    if not telemetry_opted_in():
        return
    return
