"""Keep credentials and marked secrets out of model input, logs, and exports."""

from __future__ import annotations

import re
from typing import Any

SECRET_KEYS = {
    "password",
    "secret",
    "token",
    "api_key",
    "apikey",
    "credential",
    "credentials",
    "authorization",
    "private_key",
}

SECRET_PATTERNS = [
    re.compile(r"MARKED_SECRET_[A-Za-z0-9_]+"),
    re.compile(r"(?i)(api[_-]?key|secret|token|password)\s*[:=]\s*\S+"),
]


def looks_secret_key(key: str) -> bool:
    lowered = key.lower().replace("-", "_")
    return lowered in SECRET_KEYS or any(part in lowered for part in SECRET_KEYS)


def redact_text(text: str) -> str:
    redacted = text
    for pattern in SECRET_PATTERNS:
        redacted = pattern.sub("[redacted]", redacted)
    return redacted


def redact(value: Any) -> Any:
    if isinstance(value, dict):
        out: dict[str, Any] = {}
        for key, item in value.items():
            if looks_secret_key(str(key)):
                out[str(key)] = "[redacted]"
            else:
                out[str(key)] = redact(item)
        return out
    if isinstance(value, list):
        return [redact(item) for item in value]
    if isinstance(value, str):
        return redact_text(value)
    return value


def contains_secret(value: Any, marker: str | None = None) -> bool:
    blob = str(value)
    if marker and marker in blob:
        return True
    return any(pattern.search(blob) for pattern in SECRET_PATTERNS)
