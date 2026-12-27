"""Domain packs. Adding a field must not change the foundation."""

from __future__ import annotations

import json
import multiprocessing as mp
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any

from agent_factory.errors import Refused
from agent_factory.model import Domain

REQUIRED_PACK_FIELDS = [
    "id",
    "version",
    "goal",
    "case_definition",
    "allowed_answers",
    "allowed_actions",
    "authorities",
    "risk",
    "spending_limit",
    "h_max",
    "expert_time_limit",
    "cannot_answer_score",
    "person_must_decide_score",
    "sources",
    "checks",
    "examples",
    "words",
    "permissions",
]


@dataclass
class PackManifest:
    data: dict[str, Any]
    path: Path | None = None
    permissions: list[str] = field(default_factory=list)

    @property
    def id(self) -> str:
        return str(self.data["id"])

    @property
    def version(self) -> str:
        return str(self.data["version"])


def shipped_pack_path(name: str) -> Path:
    here = Path(__file__).resolve()
    candidates = [
        Path.cwd() / "packs" / name,
        here.parents[2] / "packs" / name,
        here.parent / "shipped_packs" / name,
    ]
    for path in candidates:
        if (path / "pack.json").exists():
            return path
    raise Refused(f"shipped pack {name} was not found")


def load_pack_directory(path: Path, *, in_process: bool = True) -> IsolatedPack:
    manifest = load_manifest(path / "pack.json")
    code_path = path / "pack.py"
    code = code_path.read_text(encoding="utf-8") if code_path.exists() else None
    return IsolatedPack(manifest=manifest, code=code, in_process=in_process)


def load_manifest(path: Path) -> PackManifest:
    raw = json.loads(path.read_text(encoding="utf-8"))
    missing = [name for name in REQUIRED_PACK_FIELDS if name not in raw]
    if missing:
        raise Refused(f"domain pack is missing {', '.join(missing)}")
    return PackManifest(data=raw, path=path, permissions=list(raw["permissions"]))


def domain_from_pack(manifest: PackManifest, domain_id: str) -> Domain:
    data = manifest.data
    return Domain(
        id=domain_id,
        goal=str(data["goal"]),
        case_definition=str(data["case_definition"]),
        allowed_answers=list(data["allowed_answers"]),
        allowed_actions=list(data["allowed_actions"]),
        authorities={str(k): list(v) for k, v in data["authorities"].items()},
        risk=str(data["risk"]),
        spending_limit=float(data["spending_limit"]),
        h_max=float(data["h_max"]),
        expert_time_limit=float(data["expert_time_limit"]),
        cannot_answer_score=float(data["cannot_answer_score"]),
        person_must_decide_score=float(data["person_must_decide_score"]),
        pack_id=manifest.id,
        pack_version=manifest.version,
        max_attempts=int(data.get("max_attempts", 3)),
        decision_change_runs=int(data.get("decision_change_runs", 5)),
        random_review_rate=float(data.get("random_review_rate", 0.2)),
        require_target_state_for_preview=bool(data.get("require_target_state_for_preview", True)),
        high_risk_requires_two_people=bool(data.get("high_risk_requires_two_people", False)),
        words=dict(data.get("words", {})),
        examples=list(data.get("examples", [])),
        sources=list(data.get("sources", [])),
        checks=list(data.get("checks", [])),
        unit_costs=dict(data.get("unit_costs", {"propose": 1.0, "check": 0.1})),
        hourly_review_cost=float(data.get("hourly_review_cost", 60.0)),
    )


def _pack_worker(code: str, request: dict[str, Any], queue: mp.Queue[Any]) -> None:
    namespace: dict[str, Any] = {}
    try:
        exec(code, namespace, namespace)  # noqa: S102 — isolated pack process
        handler = namespace.get("handle")
        if handler is None:
            queue.put({"ok": False, "error": "pack has no handle()"})
            return
        queue.put({"ok": True, "result": handler(request)})
    except Exception as exc:  # noqa: BLE001 — pack faults stay in the pack
        queue.put({"ok": False, "error": str(exc)})


@dataclass
class IsolatedPack:
    manifest: PackManifest
    code: str | None = None
    timeout_seconds: float = 1.0
    disabled: bool = False
    in_process: bool = False
    access_log: list[dict[str, Any]] = field(default_factory=list)

    def call(self, operation: str, payload: dict[str, Any]) -> Any:
        if self.disabled:
            raise Refused(f"domain pack {self.manifest.id} is disabled")
        declared = set(self.manifest.permissions)
        needed = f"op:{operation}"
        if needed not in declared and "op:*" not in declared:
            self.access_log.append(
                {"operation": operation, "allowed": False, "reason": "undeclared"}
            )
            raise Refused(f"pack {self.manifest.id} attempted undeclared access {needed}")
        self.access_log.append({"operation": operation, "allowed": True})
        if not self.code:
            return {"operation": operation, "payload": payload, "handled": False}
        if self.in_process:
            namespace: dict[str, Any] = {}
            exec(self.code, namespace, namespace)  # noqa: S102 — shipped pack, still declared
            handler = namespace.get("handle")
            if handler is None:
                raise Refused(f"pack {self.manifest.id} has no handle()")
            result = handler({"operation": operation, "payload": payload})
            if not isinstance(result, dict):
                raise Refused(f"pack {self.manifest.id} returned nonsense")
            return result
        queue: mp.Queue[Any] = mp.Queue()
        process = mp.Process(
            target=_pack_worker,
            args=(self.code, {"operation": operation, "payload": payload}, queue),
        )
        process.start()
        process.join(self.timeout_seconds)
        if process.is_alive():
            process.terminate()
            process.join(0.2)
            raise Refused(f"pack {self.manifest.id} hung during {operation}")
        if queue.empty():
            raise Refused(f"pack {self.manifest.id} crashed during {operation}")
        message = queue.get()
        if not message.get("ok"):
            raise Refused(f"pack {self.manifest.id} failed: {message.get('error')}")
        result = message.get("result")
        if not isinstance(result, dict):
            raise Refused(f"pack {self.manifest.id} returned nonsense")
        return result
