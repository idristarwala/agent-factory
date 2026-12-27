from __future__ import annotations

import threading

import pytest
from tests.conftest import define_domain

from agent_factory.clock import FrozenClock
from agent_factory.errors import Refused
from agent_factory.factory import Factory
from agent_factory.model import ActionState, ReceiptOutcome, Reversibility
from agent_factory.targets import FakeTarget, TargetCapabilities


def _action(factory, owner, target=None, reversibility=Reversibility.RESTORED_EXACTLY):
    domain, _ = define_domain(factory, owner)
    case = factory.admit(domain.id, "parcel-1")
    fake = target or FakeTarget()
    fake.state = {"weight": 2}
    factory.register_target("fake", fake)
    action, preview = factory.preview(
        case.id,
        target_name="fake",
        content={"mark": "complete"},
        relied_on={"weight": 2},
        reversibility=reversibility,
    )
    return domain, case, fake, action, preview


def test_preview_refuses_unreadable_target_when_required(factory, owner):
    domain, _ = define_domain(factory, owner)
    case = factory.admit(domain.id, "parcel-1")
    fake = FakeTarget()
    fake.unreadable = True
    factory.register_target("fake", fake)
    with pytest.raises(Refused, match="cannot be read"):
        factory.preview(
            case.id,
            target_name="fake",
            content={"mark": "complete"},
            relied_on={},
            reversibility=Reversibility.RESTORED_EXACTLY,
        )


def test_execute_requires_authorization_and_matching_content(factory, owner):
    _domain, _case, fake, action, preview = _action(factory, owner)
    with pytest.raises(Refused, match="no authorization"):
        factory.execute(action.id)
    factory.authorize(preview.id, owner.id)
    with pytest.raises(Refused, match="differs"):
        factory.execute(action.id, {"mark": "other"})
    receipt = factory.execute(action.id)
    assert receipt.outcome is ReceiptOutcome.CONFIRMED
    assert fake.effects == 1


def test_changed_facts_void_authorization(factory, owner):
    _domain, _case, fake, action, preview = _action(factory, owner)
    factory.authorize(preview.id, owner.id)
    fake.state["weight"] = 9
    with pytest.raises(Refused, match="relied-on"):
        factory.execute(action.id)
    assert fake.effects == 0
    assert factory._get_action(action.id).state is ActionState.VOID


def test_same_approval_used_twice_causes_one_effect(tmp_path, owner):
    db = tmp_path / "exec.db"
    setup = Factory(db, clock=FrozenClock())
    setup.register_person(owner)
    _domain, _case, fake, action, preview = _action(setup, owner)
    setup.authorize(preview.id, owner.id)
    setup.close()
    outcomes: list[str] = []

    def worker() -> None:
        local = Factory(db, clock=FrozenClock())
        local.register_target("fake", fake)
        try:
            receipt = local.execute(action.id)
            outcomes.append(receipt.outcome.value)
        except Refused as exc:
            outcomes.append(exc.reason)
        finally:
            local.close()

    threads = [threading.Thread(target=worker) for _ in range(6)]
    for thread in threads:
        thread.start()
    for thread in threads:
        thread.join()
    assert fake.effects == 1


def test_lost_reply_is_unknown_then_settled(factory, owner, clock):
    _domain, _case, fake, action, preview = _action(factory, owner)
    factory.authorize(preview.id, owner.id)
    fake.lose_next_reply = True
    receipt = factory.execute(action.id)
    assert receipt.outcome is ReceiptOutcome.UNKNOWN
    settled = factory.settle(action.id)
    assert settled.outcome is ReceiptOutcome.CONFIRMED
    assert fake.effects == 1


def test_not_found_waits_for_longest_delay(factory, owner, clock):
    fake = FakeTarget(
        capabilities=TargetCapabilities(
            remembers_key=False,
            can_lookup=True,
            conditional_on_facts=True,
            longest_delay_seconds=5,
        )
    )
    fake.delay_apply = True
    _domain, _case, fake, action, preview = _action(factory, owner, target=fake)
    factory.authorize(preview.id, owner.id)
    receipt = factory.execute(action.id)
    assert receipt.outcome is ReceiptOutcome.UNKNOWN
    with pytest.raises(Refused, match="longest"):
        factory.settle(action.id)
    clock.advance(6)
    fake.advance(6)
    settled = factory.settle(action.id)
    assert settled.outcome is ReceiptOutcome.CONFIRMED
    assert fake.effects == 1


def test_neither_repeat_nor_lookup_asks_a_person(factory, owner):
    fake = FakeTarget(
        capabilities=TargetCapabilities(
            remembers_key=False,
            can_lookup=False,
            conditional_on_facts=False,
            longest_delay_seconds=1,
        )
    )
    _domain, _case, fake, action, preview = _action(factory, owner, target=fake)
    assert preview.warning
    factory.authorize(preview.id, owner.id)
    fake.lose_next_reply = True
    receipt = factory.execute(action.id)
    assert receipt.outcome is ReceiptOutcome.UNKNOWN
    with pytest.raises(Refused, match="person must settle"):
        factory.settle(action.id)
    settled = factory.settle(action.id, ReceiptOutcome.CONFIRMED)
    assert settled.outcome is ReceiptOutcome.CONFIRMED
    assert fake.effects == 1


def test_restart_marks_being_sent_unknown(factory, owner, tmp_path):
    _domain, _case, fake, action, preview = _action(factory, owner)
    factory.authorize(preview.id, owner.id)
    action = factory._get_action(action.id)
    action.state = ActionState.SENT
    factory._save("action", action)
    factory.recover()
    assert factory._get_action(action.id).state is ActionState.UNKNOWN


def test_withdraw_before_and_after_send(factory, owner):
    _domain, _case, _fake, action, preview = _action(factory, owner)
    factory.authorize(preview.id, owner.id)
    result = factory.withdraw_action(action.id)
    assert result["void"] is True
    _domain, _case, _fake, action, preview = _action(factory, owner)
    factory.authorize(preview.id, owner.id)
    factory.execute(action.id)
    late = factory.withdraw_action(action.id)
    assert late["too_late"] is True
    assert late["offer_undo"] is True


def test_late_proof_does_not_resend(factory, owner):
    _domain, _case, fake, action, preview = _action(factory, owner)
    factory.authorize(preview.id, owner.id)
    fake.lose_next_reply = True
    factory.execute(action.id)
    factory.late_proof(action.id, ReceiptOutcome.CONFIRMED, "appeared later")
    assert fake.effects == 1
    assert factory._get_action(action.id).state is ActionState.CONFIRMED


def test_irreversible_needs_stronger_approval(factory, owner):
    domain, _ = define_domain(factory, owner, high_risk_requires_two_people=True)
    case = factory.admit(domain.id, "parcel-1")
    factory.register_target("fake", FakeTarget())
    _action_obj, preview = factory.preview(
        case.id,
        target_name="fake",
        content={"send": "notice"},
        relied_on={},
        reversibility=Reversibility.IRREVERSIBLE,
    )
    with pytest.raises(Refused, match="stronger approval"):
        factory.authorize(preview.id, owner.id)
    auth = factory.authorize(preview.id, owner.id, second_actor_id="other")
    assert auth.id
