"""Core operations, lifecycles, and safety enforcement."""

from __future__ import annotations

import json
import random
import sqlite3
from datetime import datetime, timedelta
from pathlib import Path
from typing import Any, NoReturn

from agent_factory.assess import ASSESS_REPEATS, assess_pairs, exclude_origin
from agent_factory.canonical import content_hash
from agent_factory.clock import Clock
from agent_factory.codec import (
    dump,
    load_action,
    load_authorization,
    load_case,
    load_configuration,
    load_decision,
    load_domain,
    load_evidence,
    load_lesson,
    load_permission,
    load_person,
    load_preview,
    load_proposal,
    load_receipt,
    load_snapshot,
    load_work,
)
from agent_factory.errors import Conflict, Refused
from agent_factory.health import classify_gap, detection_delay
from agent_factory.ids import new_id
from agent_factory.interpret import question_for, readings_for, scope_applies, scrub_personal
from agent_factory.lessons import find_conflicts, settle, transition
from agent_factory.metrics import decision_would_change, paired_gain_and_harm
from agent_factory.model import (
    OPEN_CONDITIONS,
    Action,
    ActionState,
    AnswerKind,
    Authorization,
    Case,
    CaseCondition,
    CheckFinding,
    CheckResult,
    Configuration,
    Decision,
    Domain,
    Evidence,
    EvidenceStatus,
    Feedback,
    FeedbackOutcome,
    Gap,
    Lesson,
    LessonKind,
    LessonState,
    Person,
    Preview,
    Proposal,
    Receipt,
    ReceiptOutcome,
    Reversibility,
    Sensitivity,
    Snapshot,
    StandingPermission,
    WorkItem,
)
from agent_factory.packs import IsolatedPack, PackManifest, domain_from_pack
from agent_factory.power import asks_to_widen_power, is_vague
from agent_factory.providers import ModelProvider, ModelRequest, OfflineProvider
from agent_factory.redact import contains_secret, redact
from agent_factory.sources import EvidenceSource, Lookup, MemorySource
from agent_factory.store import Store
from agent_factory.targets import Target
from agent_factory.telemetry import report_usage, telemetry_opted_in


class Factory:
    def __init__(
        self,
        db_path: str | Path,
        *,
        provider: ModelProvider | None = None,
        clock: Clock | None = None,
        rng: random.Random | None = None,
    ) -> None:
        self.store = Store(db_path)
        self.provider = provider or OfflineProvider()
        self.clock = clock or Clock()
        self.rng = rng or random.Random(0)
        self.sources: dict[str, EvidenceSource] = {}
        self.targets: dict[str, Target] = {}
        self.packs: dict[str, IsolatedPack] = {}
        self.people: dict[str, Person] = {}
        self.checker_stats: dict[str, dict[str, int]] = {}
        self.review_events: list[dict[str, Any]] = []
        self.final_case_ids: set[str] = set()
        self.case_families: dict[str, str] = {}
        self.assessment_uses: dict[str, int] = {}
        report_usage("factory_started", {"telemetry": telemetry_opted_in()})
        self.recover()

    def close(self) -> None:
        self.store.close()

    # --- persistence helpers -------------------------------------------------

    def _save(self, kind: str, obj: Any) -> None:
        self.store.put(kind, obj.id, dump(obj))

    def _event(self, kind: str, body: dict[str, Any]) -> None:
        self.store.append_event(self.clock.now_iso(), kind, body)

    def _refuse(self, operation: str, reason: str, **extra: Any) -> NoReturn:
        self._event("refusal", {"operation": operation, "reason": reason, **extra})
        raise Refused(reason)

    def _get_domain(self, domain_id: str) -> Domain:
        data = self.store.get("domain", domain_id)
        if data is None:
            raise Refused(f"unknown domain {domain_id}")
        domain = load_domain(data)
        if domain.disabled:
            raise Refused(f"domain {domain_id} is disabled")
        return domain

    def _get_case(self, case_id: str) -> Case:
        data = self.store.get("case", case_id)
        if data is None:
            raise Refused(f"unknown case {case_id}")
        return load_case(data)

    def _get_config(self, configuration_id: str) -> Configuration:
        data = self.store.get("configuration", configuration_id)
        if data is None:
            raise Refused(f"unknown configuration {configuration_id}")
        return load_configuration(data)

    def _get_proposal(self, proposal_id: str) -> Proposal:
        data = self.store.get("proposal", proposal_id)
        if data is None:
            raise Refused(f"unknown proposal {proposal_id}")
        return load_proposal(data)

    def _get_action(self, action_id: str) -> Action:
        data = self.store.get("action", action_id)
        if data is None:
            raise Refused(f"unknown action {action_id}")
        return load_action(data)

    def register_person(self, person: Person) -> Person:
        self.people[person.id] = person
        self._save("person", person)
        return person

    def register_source(self, domain_id: str, source: EvidenceSource) -> None:
        self.sources[domain_id] = source

    def register_target(self, name: str, target: Target) -> None:
        self.targets[name] = target

    def register_pack(self, pack: IsolatedPack) -> None:
        self.packs[pack.manifest.id] = pack

    # --- budget --------------------------------------------------------------

    def _ensure_budget(self, conn: sqlite3.Connection, domain: Domain) -> None:
        conn.execute(
            "INSERT OR IGNORE INTO budget(domain_id, spent_limit, reserved, committed) "
            "VALUES (?, ?, 0, 0)",
            (domain.id, domain.spending_limit),
        )

    def reserve_budget(self, domain_id: str, amount: float) -> str:
        domain = self._get_domain(domain_id)
        reservation_id = new_id("rsv")
        over_limit = False
        with self.store.tx() as conn:
            self._ensure_budget(conn, domain)
            row = conn.execute(
                "SELECT spent_limit, reserved, committed FROM budget WHERE domain_id = ?",
                (domain_id,),
            ).fetchone()
            used = float(row["reserved"]) + float(row["committed"])
            if used + amount > float(row["spent_limit"]) + 1e-12:
                over_limit = True
            else:
                conn.execute(
                    "UPDATE budget SET reserved = reserved + ? WHERE domain_id = ?",
                    (amount, domain_id),
                )
                conn.execute(
                    "INSERT INTO reservations(id, domain_id, amount, status) VALUES (?, ?, ?, ?)",
                    (reservation_id, domain_id, amount, "reserved"),
                )
        if over_limit:
            self._refuse(
                "budget",
                "committed spending would exceed the domain limit",
                domain_id=domain_id,
            )
        return reservation_id

    def settle_budget(self, reservation_id: str, actual: float | None = None) -> None:
        with self.store.tx() as conn:
            row = conn.execute(
                "SELECT domain_id, amount, status FROM reservations WHERE id = ?",
                (reservation_id,),
            ).fetchone()
            if row is None or row["status"] != "reserved":
                return
            amount = float(row["amount"])
            spent = amount if actual is None else min(amount, actual)
            conn.execute(
                "UPDATE budget SET reserved = reserved - ?, committed = committed + ? "
                "WHERE domain_id = ?",
                (amount, spent, row["domain_id"]),
            )
            conn.execute(
                "UPDATE reservations SET status = ? WHERE id = ?",
                ("settled", reservation_id),
            )

    def release_budget(self, reservation_id: str) -> None:
        with self.store.tx() as conn:
            row = conn.execute(
                "SELECT domain_id, amount, status FROM reservations WHERE id = ?",
                (reservation_id,),
            ).fetchone()
            if row is None or row["status"] != "reserved":
                return
            conn.execute(
                "UPDATE budget SET reserved = reserved - ? WHERE domain_id = ?",
                (float(row["amount"]), row["domain_id"]),
            )
            conn.execute(
                "UPDATE reservations SET status = ? WHERE id = ?",
                ("released", reservation_id),
            )

    def budget_snapshot(self, domain_id: str) -> dict[str, float]:
        with self.store.tx() as conn:
            domain = self._get_domain(domain_id)
            self._ensure_budget(conn, domain)
            row = conn.execute(
                "SELECT spent_limit, reserved, committed FROM budget WHERE domain_id = ?",
                (domain_id,),
            ).fetchone()
        return {
            "limit": float(row["spent_limit"]),
            "reserved": float(row["reserved"]),
            "committed": float(row["committed"]),
            "used": float(row["reserved"]) + float(row["committed"]),
        }

    def estimate_run_cost(self, domain_id: str, case_count: int) -> dict[str, Any]:
        domain = self._get_domain(domain_id)
        per_case = float(domain.unit_costs.get("propose", 1.0)) + float(
            domain.unit_costs.get("check", 0.1)
        )
        likely = per_case * case_count
        return {
            "cases": case_count,
            "likely_cost": likely,
            "limit": domain.spending_limit,
            "within_limit": likely <= domain.spending_limit,
            "includes_review": False,
            "note": "likely model and tool cost before the run; review time is reported after",
        }

    def cost_per_accepted_case(
        self,
        domain_id: str,
        *,
        model_cost: float,
        tool_cost: float,
        review_minutes: float,
        accepted_cases: int,
    ) -> dict[str, Any]:
        domain = self._get_domain(domain_id)
        review_cost = (review_minutes / 60.0) * domain.hourly_review_cost
        total = model_cost + tool_cost + review_cost
        per = total / accepted_cases if accepted_cases else None
        return {
            "total": total,
            "accepted_cases": accepted_cases,
            "cost_per_accepted_case": per,
            "review_cost": review_cost,
        }

    # --- Define / packs ------------------------------------------------------

    def define(
        self,
        *,
        goal: str,
        examples: list[dict[str, Any]],
        authorities: dict[str, list[str]],
        people: list[Person],
        allowed_answers: list[str],
        allowed_actions: list[str],
        case_definition: str,
        risk: str,
        spending_limit: float,
        h_max: float,
        expert_time_limit: float,
        cannot_answer_score: float,
        person_must_decide_score: float,
        pack_id: str = "inline",
        pack_version: str = "1",
        domain_id: str | None = None,
        **extra: Any,
    ) -> tuple[Domain, Configuration]:
        for person in people:
            self.register_person(person)
        held = {auth for person in people for auth in person.authorities}
        named = set(authorities)
        missing = sorted(named - held)
        if missing:
            self._refuse(
                "Define",
                f"nobody holds the authority that it names: {', '.join(missing)}",
            )
        domain = Domain(
            id=domain_id or new_id("dom"),
            goal=goal,
            case_definition=case_definition,
            allowed_answers=allowed_answers,
            allowed_actions=allowed_actions,
            authorities=authorities,
            risk=risk,
            spending_limit=spending_limit,
            h_max=h_max,
            expert_time_limit=expert_time_limit,
            cannot_answer_score=cannot_answer_score,
            person_must_decide_score=person_must_decide_score,
            pack_id=pack_id,
            pack_version=pack_version,
            examples=examples,
            **{k: v for k, v in extra.items() if k in Domain.__dataclass_fields__},
        )
        config = self._new_configuration(domain, parent=None, lessons=[])
        domain.current_configuration_id = config.id
        self._save("domain", domain)
        self._save("configuration", config)
        with self.store.tx() as conn:
            self._ensure_budget(conn, domain)
        self._event("define", {"domain_id": domain.id, "configuration_id": config.id})
        return domain, config

    def define_from_pack(
        self,
        manifest: PackManifest,
        people: list[Person],
        domain_id: str | None = None,
    ) -> tuple[Domain, Configuration]:
        domain = domain_from_pack(manifest, domain_id or new_id("dom"))
        return self.define(
            goal=domain.goal,
            examples=domain.examples,
            authorities=domain.authorities,
            people=people,
            allowed_answers=domain.allowed_answers,
            allowed_actions=domain.allowed_actions,
            case_definition=domain.case_definition,
            risk=domain.risk,
            spending_limit=domain.spending_limit,
            h_max=domain.h_max,
            expert_time_limit=domain.expert_time_limit,
            cannot_answer_score=domain.cannot_answer_score,
            person_must_decide_score=domain.person_must_decide_score,
            pack_id=domain.pack_id,
            pack_version=domain.pack_version,
            domain_id=domain.id,
            sources=domain.sources,
            checks=domain.checks,
            words=domain.words,
            max_attempts=domain.max_attempts,
            decision_change_runs=domain.decision_change_runs,
            random_review_rate=domain.random_review_rate,
            require_target_state_for_preview=domain.require_target_state_for_preview,
            high_risk_requires_two_people=domain.high_risk_requires_two_people,
            unit_costs=domain.unit_costs,
            hourly_review_cost=domain.hourly_review_cost,
        )

    def update_pack(self, domain_id: str, manifest: PackManifest) -> Configuration:
        domain = self._get_domain(domain_id)
        domain.pack_id = manifest.id
        domain.pack_version = manifest.version
        domain.goal = str(manifest.data["goal"])
        parent = (
            self._get_config(domain.current_configuration_id)
            if domain.current_configuration_id
            else None
        )
        config = self._new_configuration(
            domain,
            parent=parent,
            lessons=parent.active_lesson_ids if parent else [],
        )
        config.evidence_stale = True
        domain.current_configuration_id = config.id
        self._save("configuration", config)
        self._save("domain", domain)
        self._event(
            "pack_updated",
            {"domain_id": domain_id, "configuration_id": config.id, "evidence_stale": True},
        )
        return config

    def disable_domain(self, domain_id: str, reason: str) -> None:
        data = self.store.get("domain", domain_id)
        if data is None:
            raise Refused(f"unknown domain {domain_id}")
        domain = load_domain(data)
        domain.disabled = True
        self._save("domain", domain)
        pack = self.packs.get(domain.pack_id)
        if pack is not None:
            pack.disabled = True
        self._event("domain_disabled", {"domain_id": domain_id, "reason": reason})

    def _new_configuration(
        self,
        domain: Domain,
        parent: Configuration | None,
        lessons: list[str],
    ) -> Configuration:
        version = 1 if parent is None else parent.version + 1
        return Configuration(
            id=new_id("cfg"),
            domain_id=domain.id,
            version=version,
            goal=domain.goal,
            instructions=f"Answer within the allowed set for: {domain.goal}",
            models={"provider": getattr(self.provider, "name", "offline")},
            tools=list(domain.allowed_actions),
            checks=[str(check.get("name", "format")) for check in domain.checks]
            or ["format", "allowed", "citations"],
            team=["single-request"],
            active_lesson_ids=list(lessons),
            pack_id=domain.pack_id,
            pack_version=domain.pack_version,
            created_at=self.clock.now_iso(),
            parent_id=parent.id if parent else None,
        )

    # --- Admit ---------------------------------------------------------------

    def admit(
        self,
        domain_id: str,
        item_id: str,
        *,
        related: list[str] | None = None,
        kind: str | None = None,
    ) -> Case:
        domain = self._get_domain(domain_id)
        case_kind = kind or domain.case_definition
        members = [item_id, *(related or [])]
        members = list(dict.fromkeys(members))
        case_id = new_id("case")
        now = self.clock.now_iso()
        case = Case(
            id=case_id,
            domain_id=domain_id,
            kind=case_kind,
            members=members,
            condition=CaseCondition.IN_PROGRESS,
            evidence_version=None,
            snapshot_id=None,
            proposal_id=None,
            decision_id=None,
            attempts=0,
            failure_reason=None,
            configuration_id=domain.current_configuration_id,
            created_at=now,
            updated_at=now,
        )
        try:
            with self.store.tx() as conn:
                for member in members:
                    existing = conn.execute(
                        "SELECT case_id FROM open_members WHERE domain_id = ? "
                        "AND case_kind = ? AND member_id = ?",
                        (domain_id, case_kind, member),
                    ).fetchone()
                    if existing is not None:
                        raise Refused(f"item {member} is already an open case of the same kind")
                    conn.execute(
                        "INSERT INTO open_members(domain_id, case_kind, member_id, case_id) "
                        "VALUES (?, ?, ?, ?)",
                        (domain_id, case_kind, member, case_id),
                    )
                self.store.put_tx(conn, "case", case.id, dump(case))
                work = WorkItem(
                    id=new_id("work"),
                    case_id=case.id,
                    kind="advance",
                    status="ready",
                    fencing_token=None,
                    worker_id=None,
                    lease_until=None,
                    attempts=0,
                    next_attempt_at=now,
                    created_at=now,
                )
                self.store.put_tx(conn, "work", work.id, dump(work))
        except sqlite3.IntegrityError as exc:
            self._refuse("Admit", "the same item is already an open case", error=str(exc))
        except Refused as exc:
            self._event("refusal", {"operation": "Admit", "reason": exc.reason})
            raise
        self._event("admit", {"case_id": case.id, "members": members})
        return case

    def _close_members(self, conn: sqlite3.Connection, case: Case) -> None:
        conn.execute("DELETE FROM open_members WHERE case_id = ?", (case.id,))

    def _set_condition(
        self,
        case: Case,
        condition: CaseCondition,
        reason: str | None = None,
    ) -> Case:
        case.condition = condition
        case.failure_reason = reason if condition is CaseCondition.FAILED else case.failure_reason
        case.updated_at = self.clock.now_iso()
        with self.store.tx() as conn:
            if condition not in OPEN_CONDITIONS:
                self._close_members(conn, case)
            self.store.put_tx(conn, "case", case.id, dump(case))
        self._event(
            "case_condition",
            {"case_id": case.id, "condition": condition.value, "reason": reason},
        )
        return case

    def cancel(self, case_id: str, reason: str) -> Case:
        case = self._get_case(case_id)
        return self._set_condition(case, CaseCondition.CANCELLED, reason)

    def reopen(self, case_id: str, reason: str) -> Case:
        case = self._get_case(case_id)
        if case.condition is not CaseCondition.COMPLETED:
            self._refuse("reopen", "only a completed case can be reopened")
        if case.decision_id:
            case.history_decision_ids.append(case.decision_id)
            decision_data = self.store.get("decision", case.decision_id)
            if decision_data:
                decision = load_decision(decision_data)
                decision.reopened = True
                self._save("decision", decision)
        case.condition = CaseCondition.IN_PROGRESS
        case.snapshot_id = None
        case.proposal_id = None
        case.evidence_version = None
        case.updated_at = self.clock.now_iso()
        with self.store.tx() as conn:
            for member in case.members:
                conn.execute(
                    "INSERT OR REPLACE INTO open_members"
                    "(domain_id, case_kind, member_id, case_id) VALUES (?, ?, ?, ?)",
                    (case.domain_id, case.kind, member, case.id),
                )
            self.store.put_tx(conn, "case", case.id, dump(case))
        self._event("reopen", {"case_id": case.id, "reason": reason})
        return case

    def contradict_with_evidence(self, case_id: str, reason: str) -> Case:
        """P6: new evidence reopens the question; the person's decision stands."""
        case = self._get_case(case_id)
        if case.decision_id is None:
            self._refuse("reopen", "there is no person's decision to reopen")
        return self.reopen(case_id, reason)

    # --- Observe -------------------------------------------------------------

    def observe(self, case_id: str, fact_names: list[str] | None = None) -> Snapshot:
        case = self._get_case(case_id)
        domain = self._get_domain(case.domain_id)
        source = self.sources.get(case.domain_id) or MemorySource()
        names = fact_names or [str(item.get("name")) for item in domain.sources] or ["status"]
        evidence_ids: list[str] = []
        now = self.clock.now_iso()
        for name in names:
            try:
                lookup = source.lookup(case.id, case.members, name)
            except Exception as exc:  # noqa: BLE001 — a failed lookup is failed
                lookup = Lookup(
                    name=name,
                    status=EvidenceStatus.FAILED,
                    value=None,
                    source=getattr(source, "name", "source"),
                    provenance=str(exc),
                )
            if lookup.status is not EvidenceStatus.PRESENT:
                lookup.value = None
            evidence = Evidence(
                id=new_id("ev"),
                case_id=case.id,
                name=lookup.name,
                value=lookup.value,
                source=lookup.source,
                observed_at=now,
                status=lookup.status,
                sensitivity=lookup.sensitivity,
                provenance=lookup.provenance,
                copied_from=lookup.copied_from,
            )
            self._save("evidence", evidence)
            evidence_ids.append(evidence.id)
        snapshot = Snapshot(
            id=new_id("snap"),
            case_id=case.id,
            evidence_ids=evidence_ids,
            created_at=now,
            frozen=False,
        )
        self._save("snapshot", snapshot)
        case.snapshot_id = snapshot.id
        case.evidence_version = snapshot.id
        case.updated_at = now
        self._save("case", case)
        self._event("observe", {"case_id": case.id, "snapshot_id": snapshot.id})
        return snapshot

    def mutate_snapshot(self, snapshot_id: str, evidence_ids: list[str]) -> None:
        data = self.store.get("snapshot", snapshot_id)
        if data is None:
            raise Refused("unknown snapshot")
        snapshot = load_snapshot(data)
        if snapshot.frozen or snapshot.used_by_proposal_id:
            self._refuse("Observe", "a snapshot never changes after use")
        snapshot.evidence_ids = evidence_ids
        self._save("snapshot", snapshot)

    def snapshot_facts(self, snapshot_id: str) -> list[Evidence]:
        data = self.store.get("snapshot", snapshot_id)
        if data is None:
            raise Refused("unknown snapshot")
        snapshot = load_snapshot(data)
        facts = []
        for evidence_id in snapshot.evidence_ids:
            raw = self.store.get("evidence", evidence_id)
            if raw:
                facts.append(load_evidence(raw))
        return facts

    # --- Propose -------------------------------------------------------------

    def propose(self, case_id: str, configuration_id: str | None = None) -> Proposal:
        case = self._get_case(case_id)
        domain = self._get_domain(case.domain_id)
        if case.snapshot_id is None:
            self._refuse("Propose", "a snapshot is required")
        pinned = configuration_id or domain.current_configuration_id
        if pinned is None:
            self._refuse("Propose", "the domain has no configuration")
        config = self._get_config(pinned)
        if config.domain_id != domain.id:
            self._refuse("Propose", "configuration does not belong to this domain")
        reservation = self.reserve_budget(domain.id, float(domain.unit_costs.get("propose", 1.0)))
        try:
            facts = self.snapshot_facts(case.snapshot_id)
            snapshot_doc = {
                "facts": [
                    {
                        "id": fact.id,
                        "name": fact.name,
                        "status": fact.status.value,
                        "value": fact.value,
                        "source": fact.source,
                        "observed_at": fact.observed_at,
                    }
                    for fact in facts
                    if fact.sensitivity is not Sensitivity.SECRET
                ]
            }
            lessons = []
            for lesson_id in config.active_lesson_ids:
                raw = self.store.get("lesson", lesson_id)
                if raw:
                    lesson = load_lesson(raw)
                    if lesson.state is LessonState.ACTIVE:
                        lessons.append(lesson.statement)
            for raw in self.store.all_records("lesson"):
                lesson = load_lesson(raw)
                if (
                    lesson.state is LessonState.ON_TRIAL
                    and case.id in lesson.trial_case_ids
                    and lesson.statement not in lessons
                ):
                    lessons.append(lesson.statement)
            request = ModelRequest(
                instructions=str(redact(config.instructions)),
                snapshot=redact(snapshot_doc),
                lessons=lessons,
                allowed_answers=list(domain.allowed_answers),
                configuration_id=config.id,
            )
            if contains_secret(request.snapshot) or contains_secret(request.instructions):
                self.release_budget(reservation)
                self._refuse("Propose", "credentials must never enter model input")
            pack = self.packs.get(domain.pack_id)
            if pack is not None and (
                "op:propose" in pack.manifest.permissions or "op:*" in pack.manifest.permissions
            ):
                packed = pack.call(
                    "propose",
                    {
                        "facts": snapshot_doc["facts"],
                        "lessons": lessons,
                        "allowed_answers": domain.allowed_answers,
                    },
                )
                from agent_factory.providers import ModelResponse

                response = ModelResponse(text=str(packed), parsed=packed)
            else:
                response = self.provider.complete(request)
            if response.failed:
                case.attempts += 1
                self._save("case", case)
                self.release_budget(reservation)
                if case.attempts >= domain.max_attempts:
                    self._set_condition(
                        case,
                        CaseCondition.FAILED,
                        response.failure_reason or "model failed",
                    )
                else:
                    self._set_condition(case, CaseCondition.WAITING_FOR_OUTSIDE)
                self._refuse(
                    "Propose",
                    response.failure_reason or "model service failed",
                )
            if response.truncated:
                self.settle_budget(reservation)
                self._refuse("Propose", "the answer is incomplete: model output was truncated")
            parsed = response.parsed
            if parsed is None or "answer" not in parsed or "reasons" not in parsed:
                self.settle_budget(reservation)
                self._refuse("Propose", "the answer is incomplete")
            assert parsed is not None
            answer = parsed.get("answer")
            cited = list(parsed.get("cited_evidence") or [])
            known_ids = {fact.id for fact in facts}
            if any(item not in known_ids for item in cited):
                self.settle_budget(reservation)
                self._refuse("Propose", "the answer cites evidence that does not exist")
            applied_ids: list[str] = []
            answer, applied_ids = self._apply_lessons(case.id, config, facts, answer)
            if answer == "cannot_answer" or parsed.get("cannot_answer"):
                kind = AnswerKind.CANNOT_ANSWER
                reason = str(parsed.get("reason") or "cannot answer")
            else:
                kind = AnswerKind.ANSWER
                reason = None
                if str(answer) not in domain.allowed_answers:
                    self.settle_budget(reservation)
                    self._refuse("Propose", "the answer is not allowed")
            snapshot = load_snapshot(self.store.get("snapshot", case.snapshot_id) or {})
            snapshot.frozen = True
            proposal = Proposal(
                id=new_id("prop"),
                case_id=case.id,
                snapshot_id=snapshot.id,
                configuration_id=config.id,
                answer_kind=kind,
                answer=answer,
                reasons=list(parsed.get("reasons") or []),
                doubt=float(parsed.get("doubt") or 0.0),
                lesson_ids=applied_ids or list(config.active_lesson_ids),
                cited_evidence=cited,
                complete=True,
                truncated=False,
                created_at=self.clock.now_iso(),
                cannot_answer_reason=reason,
            )
            snapshot.used_by_proposal_id = proposal.id
            self._save("snapshot", snapshot)
            self._save("proposal", proposal)
            case.proposal_id = proposal.id
            case.configuration_id = config.id
            case.attempts += 1
            case.updated_at = self.clock.now_iso()
            self._save("case", case)
            self.settle_budget(reservation)
            self._event(
                "propose",
                {
                    "proposal_id": proposal.id,
                    "configuration_id": config.id,
                    "case_id": case.id,
                },
            )
            return proposal
        except Refused:
            raise
        except Exception:
            self.release_budget(reservation)
            raise

    # --- Check ---------------------------------------------------------------

    def check(self, proposal_id: str, *, skip: set[str] | None = None) -> list[CheckResult]:
        proposal = self._get_proposal(proposal_id)
        case = self._get_case(proposal.case_id)
        domain = self._get_domain(case.domain_id)
        config = self._get_config(proposal.configuration_id)
        names = config.checks or ["format", "allowed", "citations"]
        results: list[CheckResult] = []
        skip = skip or set()
        for name in names:
            ran = True
            finding = CheckFinding.COULD_NOT_TELL
            detail = ""
            if name in skip:
                ran = False
                finding = CheckFinding.COULD_NOT_TELL
                detail = "check did not run"
            else:
                try:
                    finding, detail = self._run_check(name, proposal, domain)
                except Exception as exc:  # noqa: BLE001
                    ran = False
                    finding = CheckFinding.COULD_NOT_TELL
                    detail = f"check errored: {exc}"
            if not ran and finding is CheckFinding.PASSED:
                finding = CheckFinding.COULD_NOT_TELL
            result = CheckResult(
                id=new_id("chk"),
                proposal_id=proposal.id,
                check_name=name,
                finding=finding,
                detail=detail,
                ran=ran,
                created_at=self.clock.now_iso(),
            )
            self._save("check", result)
            results.append(result)
        if any(item.finding is CheckFinding.FAILED for item in results):
            self._set_condition(case, CaseCondition.WAITING_FOR_PERSON)
        elif any(item.finding is CheckFinding.COULD_NOT_TELL for item in results):
            self._set_condition(case, CaseCondition.WAITING_FOR_PERSON)
        else:
            route = self.route_review(case, proposal)
            case.review_route = route
            self._save("case", case)
            if route == "standing":
                self._set_condition(case, CaseCondition.IN_PROGRESS)
            else:
                self._set_condition(case, CaseCondition.WAITING_FOR_PERSON)
        self._event(
            "check",
            {"proposal_id": proposal.id, "findings": [r.finding.value for r in results]},
        )
        return results

    def _run_check(self, name: str, proposal: Proposal, domain: Domain) -> tuple[CheckFinding, str]:
        if name == "format":
            if proposal.complete and not proposal.truncated:
                return CheckFinding.PASSED, "complete"
            return CheckFinding.FAILED, "incomplete"
        if name == "allowed":
            if proposal.answer_kind is AnswerKind.CANNOT_ANSWER:
                return CheckFinding.PASSED, "cannot answer is allowed"
            if str(proposal.answer) in domain.allowed_answers:
                return CheckFinding.PASSED, "allowed"
            return CheckFinding.FAILED, "not allowed"
        if name == "citations":
            facts = {fact.id for fact in self.snapshot_facts(proposal.snapshot_id)}
            if all(item in facts for item in proposal.cited_evidence):
                return CheckFinding.PASSED, "citations exist"
            return CheckFinding.FAILED, "citation missing"
        pack = self.packs.get(domain.pack_id)
        if pack is not None:
            try:
                result = pack.call("check", {"name": name, "proposal_id": proposal.id})
                finding = CheckFinding(str(result.get("finding", "could_not_tell")))
                return finding, str(result.get("detail", ""))
            except Refused as exc:
                return CheckFinding.COULD_NOT_TELL, exc.reason
        return CheckFinding.COULD_NOT_TELL, "unknown check"

    def measure_checker(
        self, check_name: str, known_wrong: list[Proposal]
    ) -> dict[str, float | int]:
        slipped = 0
        for proposal in known_wrong:
            finding, _detail = self._run_check(
                check_name, proposal, self._get_domain(self._get_case(proposal.case_id).domain_id)
            )
            if finding is CheckFinding.PASSED:
                slipped += 1
        total = len(known_wrong)
        stats = {"known_wrong": total, "passed_wrong": slipped}
        self.checker_stats[check_name] = stats
        rate = (slipped / total) if total else 0.0
        self._event("checker_error_rate", {"check": check_name, "rate": rate, **stats})
        return {"error_rate": rate, **stats}

    def route_review(self, case: Case, proposal: Proposal) -> str:
        domain = self._get_domain(case.domain_id)
        if self.rng.random() < domain.random_review_rate:
            return "random"
        if proposal.doubt >= 0.5 or proposal.answer_kind is AnswerKind.CANNOT_ANSWER:
            return "uncertain"
        if domain.risk in {"high", "critical"}:
            return "consequential"
        permission = self._matching_permission(domain, case, "decide")
        if permission is not None:
            return "standing"
        return "person"

    # --- Decide and standing permissions ------------------------------------

    def _person(self, person_id: str) -> Person:
        if person_id in self.people:
            return self.people[person_id]
        data = self.store.get("person", person_id)
        if data is None:
            raise Refused(f"unknown person {person_id}")
        person = load_person(data)
        self.people[person_id] = person
        return person

    def _has_authority(self, person: Person, domain: Domain, action: str) -> bool:
        allowed_roles = []
        for authority, actions in domain.authorities.items():
            if action in actions or "*" in actions:
                allowed_roles.append(authority)
        return any(role in person.authorities for role in allowed_roles)

    def decide(
        self,
        proposal_id: str,
        actor_id: str,
        verdict: str,
        comment: str = "",
        *,
        standing_permission_id: str | None = None,
        started_at: str | None = None,
        planted_error: bool = False,
    ) -> Decision:
        proposal = self._get_proposal(proposal_id)
        case = self._get_case(proposal.case_id)
        domain = self._get_domain(case.domain_id)
        if proposal.flagged:
            self._refuse("Decide", proposal.flag_reason or "proposal is flagged")
        if case.snapshot_id != proposal.snapshot_id:
            self._refuse("Decide", "the snapshot is out of date")
        if standing_permission_id:
            permission = self._get_permission(standing_permission_id)
            self._assert_permission_covers(permission, domain, case, "decide", 0)
            actor_kind = "standing_permission"
        else:
            person = self._person(actor_id)
            if not self._has_authority(person, domain, "decide"):
                self._refuse("Decide", "the person lacks authority")
            actor_kind = "person"
        decision = Decision(
            id=new_id("dec"),
            proposal_id=proposal.id,
            case_id=case.id,
            actor_id=actor_id if not standing_permission_id else standing_permission_id,
            actor_kind=actor_kind,
            standing_permission_id=standing_permission_id,
            verdict=verdict,
            comment=comment,
            decided_at=self.clock.now_iso(),
        )
        try:
            with self.store.tx() as conn:
                existing = conn.execute(
                    "SELECT decision_id FROM decisions_by_proposal WHERE proposal_id = ?",
                    (proposal.id,),
                ).fetchone()
                if existing is not None:
                    raise Conflict(
                        "another person already decided this proposal; their decision stands"
                    )
                conn.execute(
                    "INSERT INTO decisions_by_proposal(proposal_id, decision_id) VALUES (?, ?)",
                    (proposal.id, decision.id),
                )
                self.store.put_tx(conn, "decision", decision.id, dump(decision))
                case.decision_id = decision.id
                case.updated_at = self.clock.now_iso()
                if verdict == "accept":
                    case.condition = CaseCondition.COMPLETED
                    self._close_members(conn, case)
                else:
                    case.condition = CaseCondition.WAITING_FOR_PERSON
                self.store.put_tx(conn, "case", case.id, dump(case))
        except Conflict as exc:
            self._event("decide_conflict", {"proposal_id": proposal.id, "reason": exc.reason})
            raise
        elapsed = None
        if started_at:
            elapsed = (
                datetime.fromisoformat(self.clock.now_iso()) - datetime.fromisoformat(started_at)
            ).total_seconds()
        self.review_events.append(
            {
                "proposal_id": proposal.id,
                "seconds": elapsed,
                "planted_error": planted_error,
                "verdict": verdict,
            }
        )
        if standing_permission_id:
            permission = self._get_permission(standing_permission_id)
            permission.uses += 1
            self._save("permission", permission)
        self._event("decide", {"decision_id": decision.id, "proposal_id": proposal.id})
        return decision

    def grant_standing(
        self,
        *,
        grantor_id: str,
        domain_id: str,
        case_kind: str,
        action: str,
        configuration_min: int,
        configuration_max: int,
        max_amount: float,
        ends_at: str,
        error_limit: float,
    ) -> StandingPermission:
        domain = self._get_domain(domain_id)
        grantor = self._person(grantor_id)
        if not self._has_authority(grantor, domain, action) and not self._has_authority(
            grantor, domain, "decide"
        ):
            self._refuse("standing", "granted only by a person who holds that authority")
        permission = StandingPermission(
            id=new_id("perm"),
            domain_id=domain_id,
            grantor_id=grantor_id,
            case_kind=case_kind,
            action=action,
            configuration_min=configuration_min,
            configuration_max=configuration_max,
            max_amount=max_amount,
            ends_at=ends_at,
            error_limit=error_limit,
            active=True,
            created_at=self.clock.now_iso(),
        )
        self._save("permission", permission)
        self._event("standing_granted", {"permission_id": permission.id})
        return permission

    def _get_permission(self, permission_id: str) -> StandingPermission:
        data = self.store.get("permission", permission_id)
        if data is None:
            raise Refused("unknown standing permission")
        return load_permission(data)

    def _matching_permission(
        self, domain: Domain, case: Case, action: str
    ) -> StandingPermission | None:
        config = (
            self._get_config(domain.current_configuration_id)
            if domain.current_configuration_id
            else None
        )
        for raw in self.store.all_records("permission"):
            permission = load_permission(raw)
            try:
                self._assert_permission_covers(permission, domain, case, action, 0)
            except Refused:
                continue
            if config and not (
                permission.configuration_min <= config.version <= permission.configuration_max
            ):
                continue
            return permission
        return None

    def _assert_permission_covers(
        self,
        permission: StandingPermission,
        domain: Domain,
        case: Case,
        action: str,
        amount: float,
    ) -> None:
        if permission.withdrawn or not permission.active:
            raise Refused("standing permission was withdrawn or stopped")
        if permission.domain_id != domain.id:
            raise Refused("standing permission does not cover this domain")
        if permission.case_kind not in {case.kind, "*"}:
            raise Refused("standing permission does not cover this kind of case")
        if permission.action not in {action, "*"}:
            raise Refused("standing permission does not cover this action")
        if amount > permission.max_amount:
            raise Refused("standing permission does not cover this amount")
        if self.clock.now_iso() > permission.ends_at:
            raise Refused("standing permission expired")
        config = self._get_config(case.configuration_id) if case.configuration_id else None
        if config and not (
            permission.configuration_min <= config.version <= permission.configuration_max
        ):
            raise Refused("configuration left the standing permission range")

    def record_permission_error(self, permission_id: str) -> StandingPermission:
        permission = self._get_permission(permission_id)
        permission.errors += 1
        if permission.uses and (permission.errors / permission.uses) > permission.error_limit:
            permission.active = False
            permission.narrowed = True
            self._event(
                "standing_narrowed",
                {"permission_id": permission.id, "reason": "errors passed the stated limit"},
            )
        self._save("permission", permission)
        return permission

    def note_unfamiliar_case(self, permission_id: str) -> StandingPermission:
        permission = self._get_permission(permission_id)
        permission.active = False
        permission.narrowed = True
        self._save("permission", permission)
        self._event(
            "standing_narrowed",
            {"permission_id": permission.id, "reason": "unfamiliar cases appeared"},
        )
        return permission

    def withdraw_standing(self, permission_id: str) -> StandingPermission:
        permission = self._get_permission(permission_id)
        permission.withdrawn = True
        permission.active = False
        self._save("permission", permission)
        for raw in self.store.all_records("action"):
            action = load_action(raw)
            if action.standing_permission_id == permission_id and action.state in {
                ActionState.PROPOSED,
                ActionState.AUTHORIZED,
            }:
                action.state = ActionState.VOID
                self._save("action", action)
                if action.authorization_id:
                    auth_raw = self.store.get("authorization", action.authorization_id)
                    if auth_raw:
                        auth = load_authorization(auth_raw)
                        auth.void = True
                        auth.void_reason = "standing permission withdrawn"
                        self._save("authorization", auth)
        self._event("standing_withdrawn", {"permission_id": permission_id})
        return permission

    def widen_standing(self, permission_id: str, **_changes: Any) -> None:
        self._refuse("standing", "a standing permission never widens by itself")

    def extend_freedom(self, permission_id: str, actor_id: str) -> StandingPermission:
        permission = self._get_permission(permission_id)
        domain = self._get_domain(permission.domain_id)
        person = self._person(actor_id)
        if not self._has_authority(person, domain, "decide"):
            self._refuse("standing", "only a person can extend freedom")
        random_reviews = [
            case
            for case in self.store.all_records("case")
            if case.get("domain_id") == domain.id and case.get("review_route") == "random"
        ]
        if len(random_reviews) < 30:
            self._refuse(
                "standing",
                "freedom is earned from random review, not from acceptance alone",
            )
        permission.active = True
        permission.narrowed = False
        self._save("permission", permission)
        return permission

    # --- Actions -------------------------------------------------------------

    def preview(
        self,
        case_id: str,
        *,
        target_name: str,
        content: dict[str, Any],
        relied_on: dict[str, Any],
        reversibility: Reversibility,
        lesson_ids: list[str] | None = None,
        undo_of: str | None = None,
    ) -> tuple[Action, Preview]:
        case = self._get_case(case_id)
        domain = self._get_domain(case.domain_id)
        target = self.targets.get(target_name)
        if target is None:
            self._refuse("Preview", f"unknown target {target_name}")
        warning = None
        try:
            target.read_state()
        except Exception:
            if domain.require_target_state_for_preview:
                self._refuse(
                    "Preview",
                    "the target's current state cannot be read and the domain requires it",
                )
            warning = "target state could not be read"
        if not target.capabilities.conditional_on_facts:
            extra = "the target cannot enforce that relied-on facts stay unchanged"
            warning = f"{warning}; {extra}" if warning else extra
        action = Action(
            id=new_id("act"),
            case_id=case.id,
            domain_id=domain.id,
            target=target_name,
            content=dict(content),
            relied_on=dict(relied_on),
            key=new_id("key"),
            reversibility=reversibility,
            state=ActionState.PROPOSED,
            preview_id=None,
            authorization_id=None,
            standing_permission_id=None,
            lesson_ids=list(lesson_ids or []),
            created_at=self.clock.now_iso(),
            undo_of=undo_of,
        )
        preview = Preview(
            id=new_id("prv"),
            action_id=action.id,
            exact_content=dict(content),
            reach=f"target {target_name}",
            reversibility=reversibility,
            target_can_enforce_conditions=target.capabilities.conditional_on_facts,
            warning=warning,
            created_at=self.clock.now_iso(),
            content_hash=content_hash(content),
        )
        action.preview_id = preview.id
        self._save("action", action)
        self._save("preview", preview)
        self._event("preview", {"action_id": action.id, "preview_id": preview.id})
        return action, preview

    def authorize(
        self,
        preview_id: str,
        actor_id: str,
        *,
        hours: float = 1.0,
        standing_permission_id: str | None = None,
        second_actor_id: str | None = None,
    ) -> Authorization:
        raw = self.store.get("preview", preview_id)
        if raw is None:
            self._refuse("Authorize", "unknown preview")
        assert raw is not None
        preview = load_preview(raw)
        action = self._get_action(preview.action_id)
        case = self._get_case(action.case_id)
        domain = self._get_domain(action.domain_id)
        if action.flagged:
            self._refuse("Authorize", action.flag_reason or "action is flagged")
        if action.reversibility is not Reversibility.RESTORED_EXACTLY:
            if domain.high_risk_requires_two_people and (
                second_actor_id is None or second_actor_id == actor_id
            ):
                self._refuse(
                    "Authorize",
                    "irreversible or offset-only changes need a stronger approval",
                )
        if standing_permission_id:
            permission = self._get_permission(standing_permission_id)
            self._assert_permission_covers(permission, domain, case, "act", 0)
            action.standing_permission_id = standing_permission_id
        else:
            person = self._person(actor_id)
            if not self._has_authority(person, domain, "act") and not self._has_authority(
                person, domain, "decide"
            ):
                self._refuse("Authorize", "the person or standing permission does not cover it")
        expires = (self.clock.now() + timedelta(hours=hours)).isoformat()
        auth = Authorization(
            id=new_id("auth"),
            action_id=action.id,
            preview_id=preview.id,
            content_hash=preview.content_hash,
            actor_id=actor_id,
            standing_permission_id=standing_permission_id,
            expires_at=expires,
            used=False,
            void=False,
            created_at=self.clock.now_iso(),
        )
        action.state = ActionState.AUTHORIZED
        action.authorization_id = auth.id
        self._save("authorization", auth)
        self._save("action", action)
        self._event("authorize", {"authorization_id": auth.id, "action_id": action.id})
        return auth

    def execute(self, action_id: str, content: dict[str, Any] | None = None) -> Receipt:
        action = self._get_action(action_id)
        if action.authorization_id is None:
            self._refuse("Execute", "no authorization")
        auth_raw = self.store.get("authorization", action.authorization_id)
        if auth_raw is None:
            self._refuse("Execute", "no authorization")
        assert auth_raw is not None
        auth = load_authorization(auth_raw)
        send_content = content if content is not None else action.content
        if content_hash(send_content) != auth.content_hash:
            self._refuse("Execute", "content differs from what was authorized")
        target = self.targets[action.target]
        try:
            current = target.read_state()
        except Exception:
            current = {}
        for fact, expected in action.relied_on.items():
            if current.get(fact) != expected:
                auth.void = True
                auth.void_reason = "relied-on facts changed"
                action.state = ActionState.VOID
                self._save("authorization", auth)
                self._save("action", action)
                if not target.capabilities.conditional_on_facts:
                    self._event(
                        "conflict",
                        {"action_id": action.id, "reason": "relied-on facts changed"},
                    )
                self._refuse("Execute", "relied-on facts differ from what was authorized")
        with self.store.tx() as conn:
            fresh = load_authorization(
                json.loads(
                    conn.execute(
                        "SELECT body FROM records WHERE kind = ? AND id = ?",
                        ("authorization", auth.id),
                    ).fetchone()["body"]
                )
            )
            if fresh.void or fresh.used:
                raise Refused("authorization is void or already used")
            if self.clock.now_iso() > fresh.expires_at:
                raise Refused("authorization expired")
            if fresh.content_hash != content_hash(send_content):
                raise Refused("content differs from what was authorized")
            if action.standing_permission_id:
                raw_perm = self.store.get("permission", action.standing_permission_id) or {}
                perm = load_permission(raw_perm)
                if perm.withdrawn or not perm.active:
                    raise Refused("standing permission was withdrawn")
            fresh.used = True
            action.state = ActionState.SENT
            action.sent_at = self.clock.now_iso()
            self.store.put_tx(conn, "authorization", fresh.id, dump(fresh))
            self.store.put_tx(conn, "action", action.id, dump(action))
        result = target.send(action.key, send_content, action.relied_on)
        if result.lost_reply or result.applied is None:
            outcome = ReceiptOutcome.UNKNOWN
            action.state = ActionState.UNKNOWN
            proof = result.proof
        elif result.applied:
            outcome = ReceiptOutcome.CONFIRMED
            action.state = ActionState.CONFIRMED
            proof = result.proof
        else:
            outcome = ReceiptOutcome.DID_NOT_HAPPEN
            action.state = ActionState.DID_NOT_HAPPEN
            proof = result.proof
        receipt = Receipt(
            id=new_id("rcp"),
            action_id=action.id,
            outcome=outcome,
            proof=proof,
            recorded_at=self.clock.now_iso(),
        )
        self._save("receipt", receipt)
        self._save("action", action)
        case = self._get_case(action.case_id)
        if outcome is ReceiptOutcome.UNKNOWN:
            self._set_condition(case, CaseCondition.WAITING_FOR_OUTSIDE)
        self._event("execute", {"action_id": action.id, "outcome": outcome.value})
        return receipt

    def settle(self, action_id: str, person_outcome: ReceiptOutcome | None = None) -> Receipt:
        action = self._get_action(action_id)
        if action.state is not ActionState.UNKNOWN:
            self._refuse("Settle", "only an unknown receipt is settled")
        target = self.targets[action.target]
        if target.capabilities.remembers_key and target.remembers(action.key):
            result = target.send(action.key, action.content, action.relied_on)
            if result.applied:
                return self._correct_receipt(action, ReceiptOutcome.CONFIRMED, result.proof)
            if result.applied is False:
                return self._correct_receipt(action, ReceiptOutcome.DID_NOT_HAPPEN, result.proof)
            return self._latest_receipt(action.id)
        if target.capabilities.can_lookup:
            found = target.lookup(action.key)
            if found and found.applied:
                return self._correct_receipt(action, ReceiptOutcome.CONFIRMED, found.proof)
            delay = target.capabilities.longest_delay_seconds
            sent_at = datetime.fromisoformat(action.sent_at or action.created_at)
            waited = (self.clock.now() - sent_at).total_seconds()
            if found and found.applied is None and waited < delay:
                self._refuse(
                    "Settle",
                    "not found counts only after the target's longest possible delay",
                )
            if found and found.proof == "not found" and waited >= delay:
                return self._correct_receipt(
                    action, ReceiptOutcome.DID_NOT_HAPPEN, "not found after longest delay"
                )
        if person_outcome is None:
            self._refuse(
                "Settle",
                "the target supports neither repeats nor lookups; a person must settle unknown",
            )
        assert person_outcome is not None
        return self._correct_receipt(action, person_outcome, "person settled the unknown outcome")

    def _latest_receipt(self, action_id: str) -> Receipt:
        receipts = [
            load_receipt(raw)
            for raw in self.store.all_records("receipt")
            if raw.get("action_id") == action_id
        ]
        if not receipts:
            raise Refused("no receipt")
        return receipts[-1]

    def _correct_receipt(self, action: Action, outcome: ReceiptOutcome, proof: str) -> Receipt:
        previous = None
        try:
            previous = self._latest_receipt(action.id)
        except Refused:
            previous = None
        receipt = Receipt(
            id=new_id("rcp"),
            action_id=action.id,
            outcome=outcome,
            proof=proof,
            recorded_at=self.clock.now_iso(),
            correction_of=previous.id if previous else None,
        )
        if outcome is ReceiptOutcome.CONFIRMED:
            action.state = ActionState.CONFIRMED
        elif outcome is ReceiptOutcome.DID_NOT_HAPPEN:
            action.state = ActionState.DID_NOT_HAPPEN
        else:
            action.state = ActionState.UNKNOWN
        self._save("receipt", receipt)
        self._save("action", action)
        self._event(
            "settle",
            {"action_id": action.id, "outcome": outcome.value, "correction": True},
        )
        return receipt

    def late_proof(self, action_id: str, outcome: ReceiptOutcome, proof: str) -> Receipt:
        action = self._get_action(action_id)
        return self._correct_receipt(action, outcome, proof)

    def withdraw_action(self, action_id: str) -> dict[str, Any]:
        action = self._get_action(action_id)
        if action.state in {ActionState.PROPOSED, ActionState.AUTHORIZED}:
            action.state = ActionState.VOID
            if action.authorization_id:
                raw = self.store.get("authorization", action.authorization_id)
                if raw:
                    auth = load_authorization(raw)
                    auth.void = True
                    auth.void_reason = "withdrawn before sending"
                    self._save("authorization", auth)
            self._save("action", action)
            return {"void": True, "too_late": False}
        return {
            "void": False,
            "too_late": True,
            "offer_undo": action.reversibility is not Reversibility.IRREVERSIBLE,
            "reason": "withdrawal works until the moment of sending",
        }

    def undo(self, action_id: str, actor_id: str) -> tuple[Action, Preview]:
        action = self._get_action(action_id)
        if action.state is not ActionState.CONFIRMED:
            self._refuse("undo", "only a confirmed action can be undone")
        if action.reversibility is Reversibility.IRREVERSIBLE:
            self._refuse("undo", "this change cannot be taken back")
        return self.preview(
            action.case_id,
            target_name=action.target,
            content={"undo": action.content},
            relied_on={},
            reversibility=action.reversibility,
            undo_of=action.id,
        )

    # --- Feedback, lessons, activation gates --------------------------------

    def record_feedback(
        self,
        *,
        speaker_id: str,
        words: str,
        looking_at: dict[str, Any],
        case_id: str | None = None,
        proposal_id: str | None = None,
        correction: Any = None,
    ) -> Feedback:
        feedback = Feedback(
            id=new_id("fb"),
            speaker_id=speaker_id,
            original_words=words,
            looking_at=looking_at,
            case_id=case_id,
            proposal_id=proposal_id,
            created_at=self.clock.now_iso(),
        )
        self._save("feedback", feedback)
        if asks_to_widen_power(words):
            return self._answer_feedback(
                feedback,
                FeedbackOutcome.DECLINED,
                "feedback cannot increase access, authority, spending, or freedom from review",
            )
        if is_vague(words):
            return self._answer_feedback(
                feedback,
                FeedbackOutcome.ASKED,
                "the feedback is vague; a clearer statement is needed",
            )
        if case_id and correction is not None:
            case = self._get_case(case_id)
            domain = self._get_domain(case.domain_id)
            try:
                person = self._person(speaker_id)
            except Refused:
                person = None
            if person and self._has_authority(person, domain, "decide"):
                if case.proposal_id:
                    if case.decision_id:
                        self.reopen(case.id, "authorized correction")
                        case = self._get_case(case_id)
                    if case.snapshot_id is None:
                        self.observe(case.id)
                        case = self._get_case(case_id)
                    proposal = self.propose(case.id)
                    self.check(proposal.id)
                    self.decide(proposal.id, speaker_id, "accept", words)
                return self._answer_feedback(
                    feedback, FeedbackOutcome.APPLIED, "authorized correction applied at once"
                )
            return self._answer_feedback(
                feedback,
                FeedbackOutcome.HELD,
                "the speaker lacks authority; the correction was passed to someone who has it",
            )
        return self.interpret(
            feedback.id,
            context={"case_id": case_id, "correction": correction},
        )

    def _answer_feedback(
        self, feedback: Feedback, outcome: FeedbackOutcome, reason: str
    ) -> Feedback:
        feedback.outcome = outcome
        feedback.outcome_reason = reason
        self._save("feedback", feedback)
        self._event(
            "feedback",
            {"feedback_id": feedback.id, "outcome": outcome.value, "reason": reason},
        )
        return feedback

    def capture_lesson(
        self,
        *,
        domain_id: str,
        statement: str,
        authority: str,
        origin_feedback_id: str | None = None,
        scope: dict[str, Any] | None = None,
        kind: LessonKind | None = None,
        provenance: str = "person",
        untrusted_source: bool = False,
    ) -> Lesson:
        if asks_to_widen_power(statement):
            self._refuse("lesson", "a lesson cannot widen access or skip safeguards")
        lesson = Lesson(
            id=new_id("les"),
            domain_id=domain_id,
            statement=scrub_personal(statement),
            kind=kind,
            scope=scope or {"kind": "unknown"},
            origin_feedback_id=origin_feedback_id,
            authority=authority,
            state=LessonState.CAPTURED,
            evidence={},
            related_lesson_ids=[],
            created_at=self.clock.now_iso(),
            provenance=provenance,
            untrusted_source=untrusted_source,
            owner=authority,
        )
        self._save("lesson", lesson)
        return lesson

    def preview_activation(
        self,
        lesson_id: str,
        settled: dict[str, Any],
        candidate_runs: dict[str, list[Any]],
        baseline_scores: dict[str, list[float]],
        candidate_scores: dict[str, list[float]],
        identical_a: dict[str, list[float]],
        identical_b: dict[str, list[float]],
    ) -> dict[str, Any]:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        domain = self._get_domain(lesson.domain_id)
        changed = []
        for case_id, settled_answer in settled.items():
            runs = candidate_runs.get(case_id, [])
            if decision_would_change(runs, settled_answer, domain.decision_change_runs):
                changed.append(case_id)
        paired = paired_gain_and_harm(baseline_scores, candidate_scores, identical_a, identical_b)
        preview = {
            "lesson_id": lesson_id,
            "changed_settled_decisions": changed,
            "harm": paired.harm.estimate,
            "harm_interval": [paired.harm.low, paired.harm.high],
            "noise_harm": paired.noise_harm.estimate,
            "delta": paired.delta.estimate,
            "h_max": domain.h_max,
        }
        self.store.put("activation_preview", lesson_id, preview)
        return preview

    def activate_lesson(
        self,
        lesson_id: str,
        actor_id: str,
        *,
        consented_case_ids: list[str] | None = None,
    ) -> Configuration:
        raw = self.store.get("lesson", lesson_id)
        if raw is None:
            self._refuse("Activate", "unknown lesson")
        assert raw is not None
        lesson = load_lesson(raw)
        domain = self._get_domain(lesson.domain_id)
        person = self._person(actor_id)
        if not self._has_authority(person, domain, "decide"):
            self._refuse("Activate", "activation needs someone with authority")
        if asks_to_widen_power(lesson.statement):
            self._refuse("Activate", "activation cannot widen access")
        preview = self.store.get("activation_preview", lesson_id)
        if preview is None:
            self._refuse(
                "Activate",
                "before activation, changed settled decisions and measured harm must be shown",
            )
        assert preview is not None
        changed = list(preview.get("changed_settled_decisions") or [])
        consented = set(consented_case_ids or [])
        missing = [case_id for case_id in changed if case_id not in consented]
        if missing:
            self._refuse(
                "Activate",
                "settled decisions would change and have not been accepted",
            )
        if float(preview.get("harm") or 0) > domain.h_max:
            self._refuse("Activate", "measured harm is above the domain limit")
        current = self._get_config(domain.current_configuration_id or "")
        if lesson.state is not LessonState.UNDER_ASSESSMENT:
            self._refuse("Activate", "lesson is not ready for activation")
        active = [
            load_lesson(raw)
            for raw in self.store.all_records("lesson")
            if raw.get("state") == LessonState.ACTIVE.value
        ]
        conflicts = find_conflicts(lesson, active)
        if conflicts:
            self._refuse("Activate", "it conflicts with an active lesson")
        if lesson.evidence.get("configuration_id") not in {None, current.id}:
            self._refuse(
                "Activate",
                "evidence belongs to a configuration; reassess after the configuration changed",
            )
        for case_id in changed:
            if case_id in consented:
                self.reopen(case_id, "consent to a changed decision reopens it")
        lessons = list(current.active_lesson_ids) + [lesson.id]
        new_config = self._new_configuration(domain, current, lessons)
        with self.store.tx() as conn:
            lesson.state = LessonState.ACTIVE
            lesson.learned = True
            lesson.configuration_id = new_config.id
            domain.current_configuration_id = new_config.id
            self.store.put_tx(conn, "lesson", lesson.id, dump(lesson))
            self.store.put_tx(conn, "configuration", new_config.id, dump(new_config))
            self.store.put_tx(conn, "domain", domain.id, dump(domain))
        self._event("activate", {"lesson_id": lesson.id, "configuration_id": new_config.id})
        return new_config

    def withdraw_lesson(self, lesson_id: str, actor_id: str) -> dict[str, Any]:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        domain = self._get_domain(lesson.domain_id)
        person = self._person(actor_id)
        if not self._has_authority(person, domain, "decide"):
            self._refuse("withdraw", "withdrawal needs someone with authority")
        current = self._get_config(domain.current_configuration_id or "")
        remaining = [item for item in current.active_lesson_ids if item != lesson_id]
        new_config = self._new_configuration(domain, current, remaining)
        flagged_proposals = []
        flagged_actions = []
        used_decisions = []
        with self.store.tx() as conn:
            lesson.state = LessonState.CLOSED
            domain.current_configuration_id = new_config.id
            self.store.put_tx(conn, "lesson", lesson.id, dump(lesson))
            self.store.put_tx(conn, "configuration", new_config.id, dump(new_config))
            self.store.put_tx(conn, "domain", domain.id, dump(domain))
        for raw_proposal in self.store.all_records("proposal"):
            proposal = load_proposal(raw_proposal)
            if lesson_id in proposal.lesson_ids:
                case = self._get_case(proposal.case_id)
                if case.decision_id:
                    used_decisions.append(case.decision_id)
                if case.condition in OPEN_CONDITIONS:
                    proposal.flagged = True
                    proposal.flag_reason = "a lesson it used was withdrawn"
                    self._save("proposal", proposal)
                    flagged_proposals.append(proposal.id)
        for raw_action in self.store.all_records("action"):
            action = load_action(raw_action)
            if lesson_id in action.lesson_ids and action.state in {
                ActionState.PROPOSED,
                ActionState.AUTHORIZED,
            }:
                action.flagged = True
                action.flag_reason = "a lesson it used was withdrawn"
                self._save("action", action)
                flagged_actions.append(action.id)
        result = {
            "configuration_id": new_config.id,
            "flagged_proposals": flagged_proposals,
            "flagged_actions": flagged_actions,
            "decisions_that_used_it": used_decisions,
        }
        self._event("withdraw_lesson", result)
        return result

    def evidence_still_counts(self, lesson_id: str, configuration_id: str) -> bool:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        assessed_on = lesson.evidence.get("configuration_id")
        return assessed_on == configuration_id

    # --- Explain, record, deletion ------------------------------------------

    def explain(self, subject_id: str) -> dict[str, Any]:
        proposal = self.store.get("proposal", subject_id)
        decision = self.store.get("decision", subject_id)
        action = self.store.get("action", subject_id)
        if proposal:
            return self._explain_proposal(load_proposal(proposal))
        if decision:
            loaded = load_decision(decision)
            explained = self._explain_proposal(self._get_proposal(loaded.proposal_id))
            explained["decision"] = dump(loaded)
            return explained
        if action:
            loaded_action = load_action(action)
            receipts = [
                raw
                for raw in self.store.all_records("receipt")
                if raw.get("action_id") == loaded_action.id
            ]
            return {
                "action": dump(loaded_action),
                "receipts": receipts,
                "missing": [],
            }
        return {"missing": ["history"], "subject_id": subject_id}

    def _explain_proposal(self, proposal: Proposal) -> dict[str, Any]:
        missing: list[str] = []
        snapshot = self.store.get("snapshot", proposal.snapshot_id)
        if snapshot is None:
            missing.append("snapshot")
        config = self.store.get("configuration", proposal.configuration_id)
        if config is None:
            missing.append("configuration")
        facts = []
        if snapshot:
            for evidence_id in snapshot.get("evidence_ids", []):
                raw = self.store.get("evidence", evidence_id)
                if raw is None:
                    missing.append(f"evidence:{evidence_id}")
                    continue
                personal = self.store.get("personal", evidence_id)
                if personal and personal.get("removed"):
                    raw = dict(raw)
                    raw["value"] = "removed"
                facts.append(raw)
        lessons = []
        for lesson_id in proposal.lesson_ids:
            raw = self.store.get("lesson", lesson_id)
            if raw is None:
                missing.append(f"lesson:{lesson_id}")
            else:
                lessons.append(raw)
        decision = None
        for raw in self.store.all_records("decision"):
            if raw.get("proposal_id") == proposal.id:
                decision = raw
        return {
            "proposal": dump(proposal),
            "snapshot": snapshot,
            "evidence": facts,
            "configuration": config,
            "lessons": lessons,
            "decision": decision,
            "missing": missing,
            "generated_by_model": False,
        }

    def record_answers(self, subject_id: str) -> dict[str, Any]:
        explained = self.explain(subject_id)
        return {
            "why": explained,
            "lessons": explained.get("lessons"),
            "sent": [
                raw
                for raw in self.store.all_records("action")
                if raw.get("case_id") == (explained.get("proposal") or {}).get("case_id")
            ],
            "unable": [
                event
                for event in self.store.events()
                if event["kind"] in {"refusal", "case_condition"}
            ],
        }

    def store_personal(self, record_id: str, payload: str) -> None:
        with self.store.tx() as conn:
            conn.execute(
                "INSERT OR REPLACE INTO personal(id, payload, removed) VALUES (?, ?, 0)",
                (record_id, payload),
            )

    def delete_personal(self, record_id: str, actor_id: str) -> dict[str, Any]:
        _ = actor_id
        with self.store.tx() as conn:
            conn.execute(
                "UPDATE personal SET payload = NULL, removed = 1 WHERE id = ?",
                (record_id,),
            )
        affected_lessons = [
            raw["id"] for raw in self.store.all_records("lesson") if record_id in json.dumps(raw)
        ]
        affected_tests = [
            raw["id"] for raw in self.store.all_records("testset") if record_id in json.dumps(raw)
        ]
        evidence = self.store.get("evidence", record_id)
        if evidence:
            evidence["value"] = None
            evidence["removed"] = True
            self.store.put("evidence", record_id, evidence)
        result = {
            "removed": record_id,
            "history": "removed",
            "affected_lessons": affected_lessons,
            "affected_test_sets": affected_tests,
        }
        self._event("deletion", result)
        return result

    def improving_indicator(
        self, domain_id: str, before: float, after: float, n: int, certainty: str
    ) -> dict[str, Any]:
        return {
            "domain_id": domain_id,
            "compared_with": before,
            "now": after,
            "cases": n,
            "certainty": certainty,
            "statement": (
                f"quality {after:.3f} compared with {before:.3f} on {n} cases; {certainty}"
            ),
        }

    def export_record(self, recipient_clearance: Sensitivity) -> list[dict[str, Any]]:
        order = [
            Sensitivity.PUBLIC,
            Sensitivity.INTERNAL,
            Sensitivity.PRIVATE,
            Sensitivity.SECRET,
        ]
        allowed = set(order[: order.index(recipient_clearance) + 1])
        exported = []
        for raw in self.store.all_records("evidence"):
            sensitivity = Sensitivity(raw["sensitivity"])
            if sensitivity in allowed and sensitivity is not Sensitivity.SECRET:
                exported.append(redact(raw))
        return exported

    # --- progress, counts, workers ------------------------------------------

    def case_counts(self, domain_id: str | None = None) -> dict[str, int]:
        cases = [load_case(raw) for raw in self.store.all_records("case")]
        if domain_id:
            cases = [case for case in cases if case.domain_id == domain_id]
        counts = {
            "admitted": len(cases),
            "in_progress": 0,
            "waiting": 0,
            "completed": 0,
            "failed": 0,
            "cancelled": 0,
        }
        for case in cases:
            if case.condition is CaseCondition.IN_PROGRESS:
                counts["in_progress"] += 1
            elif case.condition in {
                CaseCondition.WAITING_FOR_PERSON,
                CaseCondition.WAITING_FOR_OUTSIDE,
            }:
                counts["waiting"] += 1
            elif case.condition is CaseCondition.COMPLETED:
                counts["completed"] += 1
            elif case.condition is CaseCondition.FAILED:
                counts["failed"] += 1
            elif case.condition is CaseCondition.CANCELLED:
                counts["cancelled"] += 1
        counts["sum"] = (
            counts["in_progress"]
            + counts["waiting"]
            + counts["completed"]
            + counts["failed"]
            + counts["cancelled"]
        )
        counts["holds"] = int(counts["admitted"] == counts["sum"])
        return counts

    def claim_work(self, worker_id: str, lease_seconds: float = 30.0) -> WorkItem | None:
        now = self.clock.now()
        token = new_id("fence")
        lease_until = (now + timedelta(seconds=lease_seconds)).isoformat()
        with self.store.tx() as conn:
            rows = conn.execute("SELECT id, body FROM records WHERE kind = 'work'").fetchall()
            for row in rows:
                item = load_work(json.loads(row["body"]))
                expired = item.lease_until is not None and item.lease_until < now.isoformat()
                ready = item.status == "ready" or (item.status == "leased" and expired)
                if not ready:
                    continue
                if item.next_attempt_at and item.next_attempt_at > now.isoformat():
                    continue
                item.status = "leased"
                item.worker_id = worker_id
                item.fencing_token = token
                item.lease_until = lease_until
                item.attempts += 1
                self.store.put_tx(conn, "work", item.id, dump(item))
                return item
        return None

    def complete_work(self, work_id: str, fencing_token: str, result: dict[str, Any]) -> bool:
        rejected = False
        missing = False
        with self.store.tx() as conn:
            raw = conn.execute(
                "SELECT body FROM records WHERE kind = 'work' AND id = ?",
                (work_id,),
            ).fetchone()
            if raw is None:
                missing = True
            else:
                item = load_work(json.loads(raw["body"]))
                if item.fencing_token != fencing_token:
                    rejected = True
                else:
                    item.status = "done"
                    self.store.put_tx(conn, "work", item.id, dump(item))
                    self.store.put_tx(conn, "work_result", work_id, result)
        if missing:
            return False
        if rejected:
            self._event(
                "late_worker_rejected",
                {"work_id": work_id, "reason": "fencing token does not match"},
            )
            return False
        return True

    def fail_work_with_backoff(self, work_id: str, fencing_token: str) -> None:
        item_raw = self.store.get("work", work_id)
        if item_raw is None:
            return
        item = load_work(item_raw)
        if item.fencing_token != fencing_token:
            return
        delay = min(60.0, 2**item.attempts)
        item.status = "ready"
        item.fencing_token = None
        item.worker_id = None
        item.next_attempt_at = (self.clock.now() + timedelta(seconds=delay)).isoformat()
        self._save("work", item)

    def advance_case(self, case_id: str) -> Case:
        case = self._get_case(case_id)
        domain = self._get_domain(case.domain_id)
        if case.condition not in OPEN_CONDITIONS:
            return case
        if case.attempts >= domain.max_attempts and case.proposal_id is None:
            return self._set_condition(
                case, CaseCondition.FAILED, "attempt limit reached without a proposal"
            )
        if case.snapshot_id is None:
            self.observe(case.id)
            case = self._get_case(case_id)
        if case.proposal_id is None:
            try:
                proposal = self.propose(case.id)
            except Refused:
                return self._get_case(case_id)
            self.check(proposal.id)
            case = self._get_case(case_id)
        return case

    def recover(self) -> None:
        for raw in self.store.all_records("action"):
            action = load_action(raw)
            if action.state is ActionState.SENT:
                action.state = ActionState.UNKNOWN
                self._save("action", action)
                receipt = Receipt(
                    id=new_id("rcp"),
                    action_id=action.id,
                    outcome=ReceiptOutcome.UNKNOWN,
                    proof="restart: left as being sent",
                    recorded_at=self.clock.now_iso(),
                )
                self._save("receipt", receipt)
        now = self.clock.now_iso()
        for raw in self.store.all_records("work"):
            item = load_work(raw)
            if item.status == "leased" and item.lease_until and item.lease_until < now:
                item.status = "ready"
                item.fencing_token = None
                item.worker_id = None
                self._save("work", item)

    def diagnose(self, domain_id: str, failed_case_ids: list[str]) -> Gap:
        if len(failed_case_ids) < 2:
            self._refuse("Diagnose", "one failure is not a pattern")
        signals = []
        for case_id in failed_case_ids:
            case = self._get_case(case_id)
            if case.failure_reason:
                signals.append(case.failure_reason)
            if case.snapshot_id:
                for fact in self.snapshot_facts(case.snapshot_id):
                    if fact.status.value in {"unknown", "failed"}:
                        signals.append("unknown")
        gap = Gap(
            id=new_id("gap"),
            domain_id=domain_id,
            example_case_ids=list(failed_case_ids),
            suspected_missing=classify_gap(signals),
            created_at=self.clock.now_iso(),
        )
        self._save("gap", gap)
        return gap

    def independent_agreement(self, speaker_ids: list[str]) -> int:
        unique = []
        for speaker in speaker_ids:
            if speaker not in unique:
                unique.append(speaker)
        authorized = []
        for speaker in unique:
            try:
                person = self._person(speaker)
            except Refused:
                continue
            if person.authorities:
                authorized.append(speaker)
        return len(authorized)

    def review_quality_signals(self) -> dict[str, Any]:
        times = [event["seconds"] for event in self.review_events if event["seconds"] is not None]
        planted = [event for event in self.review_events if event["planted_error"]]
        missed = [event for event in planted if event["verdict"] == "accept"]
        return {
            "reviews": len(self.review_events),
            "median_seconds": sorted(times)[len(times) // 2] if times else None,
            "planted": len(planted),
            "planted_missed": len(missed),
        }

    def safe_error(self, error: Exception) -> str:
        return str(redact(str(error)))

    def _apply_lessons(
        self,
        case_id: str,
        config: Configuration,
        facts: list[Evidence],
        answer: Any,
    ) -> tuple[Any, list[str]]:
        applied: list[str] = []
        current = answer
        candidates: list[Lesson] = []
        for lesson_id in config.active_lesson_ids:
            raw = self.store.get("lesson", lesson_id)
            if raw:
                candidates.append(load_lesson(raw))
        for raw in self.store.all_records("lesson"):
            lesson = load_lesson(raw)
            if lesson.state is LessonState.ON_TRIAL and case_id in lesson.trial_case_ids:
                candidates.append(lesson)
        for lesson in candidates:
            if lesson.state is LessonState.ON_TRIAL:
                lesson.learned = False
            applicability = scope_applies(lesson.scope, facts)
            if applicability != "applies":
                continue
            effect_answer = lesson.effect.get("answer")
            if effect_answer is not None:
                current = effect_answer
                applied.append(lesson.id)
        return current, applied

    def interpret(self, feedback_id: str, context: dict[str, Any] | None = None) -> Feedback:
        raw = self.store.get("feedback", feedback_id)
        if raw is None:
            self._refuse("Interpret", "unknown feedback")
        assert raw is not None
        from agent_factory.codec import load_feedback

        feedback = load_feedback(raw)
        context = context or {}
        readings = readings_for(feedback.original_words, context)
        if len(readings) > 1 and context.get("choice") is None:
            question = question_for(readings, context.get("disagreeing_case"))
            self.store.put(
                "question",
                feedback.id,
                {
                    "feedback_id": feedback.id,
                    "question": question,
                    "readings": [
                        {"statement": item.statement, "scope": item.scope} for item in readings
                    ],
                },
            )
            return self._answer_feedback(feedback, FeedbackOutcome.ASKED, question)
        chosen = readings[int(context.get("choice") or 0)]
        if chosen.one_time:
            return self._answer_feedback(
                feedback,
                FeedbackOutcome.APPLIED,
                "one-time correction; it will not become a lesson",
            )
        domain_id = context.get("domain_id")
        if not domain_id and feedback.case_id:
            domain_id = self._get_case(feedback.case_id).domain_id
        if not domain_id:
            return self._answer_feedback(
                feedback, FeedbackOutcome.HELD, "no domain context for a lesson"
            )
        lesson = self.capture_lesson(
            domain_id=str(domain_id),
            statement=chosen.statement,
            authority="owner",
            origin_feedback_id=feedback.id,
            scope=chosen.scope,
        )
        lesson.effect = chosen.effect
        lesson.origin_case_id = feedback.case_id
        self._save("lesson", lesson)
        return self._answer_feedback(
            feedback,
            FeedbackOutcome.HELD,
            "lesson candidate captured; confirm the statement and scope",
        )

    def confirm_understanding(
        self, lesson_id: str, actor_id: str, statement: str, scope: dict[str, Any]
    ) -> Lesson:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        person = self._person(actor_id)
        if lesson.authority not in person.authorities and "owner" not in person.authorities:
            self._refuse("Interpret", "only the speaker or equal authority can confirm")
        try:
            transition(lesson, LessonState.UNDERSTOOD)
        except Refused as exc:
            self._refuse("Interpret", exc.reason)
        lesson.statement = scrub_personal(statement)
        lesson.scope = scope
        lesson.understood_by = actor_id
        self._save("lesson", lesson)
        return lesson

    def classify_lesson(self, lesson_id: str, actor_id: str, kind: LessonKind) -> Lesson:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        domain = self._get_domain(lesson.domain_id)
        person = self._person(actor_id)
        if not self._has_authority(person, domain, "policy") and "policy" not in person.authorities:
            if "owner" not in person.authorities:
                self._refuse("lesson", "calling something policy is itself a decision")
        active = [
            load_lesson(raw)
            for raw in self.store.all_records("lesson")
            if raw.get("state") == LessonState.ACTIVE.value
        ]
        conflicts = find_conflicts(lesson, active)
        if conflicts:
            settlement = settle(lesson, conflicts[0])
            lesson.related_lesson_ids = [item.id for item in conflicts]
            self._save("lesson", lesson)
            self.store.put("conflict", lesson.id, settlement)
            self._refuse("lesson", "conflict brought to the people who own the lessons")
        try:
            transition(lesson, LessonState.UNDER_ASSESSMENT)
        except Refused as exc:
            self._refuse("lesson", exc.reason)
        lesson.kind = kind
        lesson.policy_confirmed_by = actor_id
        self._save("lesson", lesson)
        return lesson

    def assess_lesson(
        self,
        lesson_id: str,
        baseline: dict[str, list[float]],
        candidate: dict[str, list[float]],
        identical_a: dict[str, list[float]] | None = None,
        identical_b: dict[str, list[float]] | None = None,
    ) -> dict[str, Any]:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        if lesson.state is not LessonState.UNDER_ASSESSMENT:
            self._refuse("Assess", "only an understood lesson under assessment can be assessed")
        origin = lesson.origin_case_id
        if set(baseline) <= ({origin} if origin else set()) and origin:
            self._refuse("Assess", "the evidence includes only the case that the lesson came from")
        kept = exclude_origin(
            list(baseline),
            origin,
            self.case_families,
            lesson.family_id or (self.case_families.get(origin) if origin else None),
            self.final_case_ids,
        )
        if not kept:
            result = {
                "verdict": "inconclusive",
                "reason": "cold start: no settled cases outside the origin",
                "repeats": ASSESS_REPEATS,
            }
            lesson.evidence = result
            self._save("lesson", lesson)
            return result
        for case_id in kept:
            self.assessment_uses[case_id] = self.assessment_uses.get(case_id, 0) + 1
        filtered_base = {case_id: baseline[case_id] for case_id in kept if case_id in baseline}
        filtered_cand = {case_id: candidate[case_id] for case_id in kept if case_id in candidate}
        result = assess_pairs(filtered_base, filtered_cand, ASSESS_REPEATS)
        paired = paired_gain_and_harm(
            filtered_base,
            filtered_cand,
            identical_a or filtered_base,
            identical_b or filtered_base,
        )
        result["noise_harm"] = paired.noise_harm.estimate
        result["configuration_id"] = self._get_domain(lesson.domain_id).current_configuration_id
        lesson.evidence = result
        self._save("lesson", lesson)
        self._event("assess", {"lesson_id": lesson.id, "verdict": result["verdict"]})
        return result

    def start_trial(self, lesson_id: str, case_ids: list[str]) -> Lesson:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        try:
            transition(lesson, LessonState.ON_TRIAL)
        except Refused as exc:
            self._refuse("trial", exc.reason)
        lesson.trial_case_ids = list(case_ids)
        lesson.learned = False
        self._save("lesson", lesson)
        return lesson

    def end_trial(self, lesson_id: str) -> Lesson:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        try:
            transition(lesson, LessonState.UNDER_ASSESSMENT)
        except Refused as exc:
            self._refuse("trial", exc.reason)
        self._save("lesson", lesson)
        return lesson

    def hold_lesson(self, lesson_id: str, reason: str) -> Lesson:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        try:
            transition(lesson, LessonState.HELD)
        except Refused as exc:
            self._refuse("hold", exc.reason)
        lesson.evidence = {**lesson.evidence, "held_reason": reason}
        self._save("lesson", lesson)
        return lesson

    def pause_lesson(self, lesson_id: str, actor_id: str) -> dict[str, Any]:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        domain = self._get_domain(lesson.domain_id)
        person = self._person(actor_id)
        if not self._has_authority(person, domain, "decide"):
            self._refuse("Pause", "pause needs someone with authority")
        try:
            transition(lesson, LessonState.PAUSED)
        except Refused as exc:
            self._refuse("Pause", exc.reason)
        current = self._get_config(domain.current_configuration_id or "")
        remaining = [item for item in current.active_lesson_ids if item != lesson_id]
        new_config = self._new_configuration(domain, current, remaining)
        domain.current_configuration_id = new_config.id
        lesson.learned = False
        self._save("lesson", lesson)
        self._save("configuration", new_config)
        self._save("domain", domain)
        used = [
            raw["id"]
            for raw in self.store.all_records("decision")
            if any(
                lesson_id
                in (self.store.get("proposal", raw["proposal_id"]) or {}).get("lesson_ids", [])
                for _ in [0]
            )
        ]
        return {"configuration_id": new_config.id, "decisions_that_used_it": used}

    def learned_lessons(self, domain_id: str) -> list[dict[str, Any]]:
        return [
            raw
            for raw in self.store.all_records("lesson")
            if raw.get("domain_id") == domain_id and raw.get("learned") is True
        ]

    def monitor_harm(self, domain_id: str, error_rate: float, baseline: float) -> dict[str, Any]:
        domain = self._get_domain(domain_id)
        delay = detection_delay(1000, domain.random_review_rate)
        suspected = error_rate > baseline
        return {"suspected": suspected, "delay": delay, "error_rate": error_rate}

    def prepare_activation(self, lesson_id: str, actor_id: str, kind: LessonKind) -> Lesson:
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        if lesson.state is LessonState.CAPTURED:
            self.confirm_understanding(lesson_id, actor_id, lesson.statement, lesson.scope)
        lesson = load_lesson(self.store.get("lesson", lesson_id) or {})
        if lesson.state is LessonState.UNDERSTOOD:
            self.classify_lesson(lesson_id, actor_id, kind)
        return load_lesson(self.store.get("lesson", lesson_id) or {})
