from __future__ import annotations

from pathlib import Path

import pytest

from agent_factory.errors import Refused
from agent_factory.packs import IsolatedPack, load_manifest

PACK = Path(__file__).parent / "fixtures" / "packs" / "parcels" / "pack.json"
FOUNDATION = Path(__file__).resolve().parents[1] / "src" / "agent_factory"


def test_pack_adds_domain_without_changing_foundation(factory, owner):
    before = {path.name: path.read_text(encoding="utf-8") for path in FOUNDATION.glob("*.py")}
    manifest = load_manifest(PACK)
    domain, config = factory.define_from_pack(manifest, [owner])
    assert domain.pack_id == "parcels"
    assert config.pack_version == "1"
    after = {path.name: path.read_text(encoding="utf-8") for path in FOUNDATION.glob("*.py")}
    assert before == after


def test_foundation_has_no_first_domain_names():
    banned = ["shoe", "listing", "footwear", "parcel-only"]
    for path in FOUNDATION.glob("*.py"):
        text = path.read_text(encoding="utf-8").lower()
        for word in banned:
            assert word not in text, f"{path.name} contains {word}"


def test_undeclared_access_fails_and_is_visible():
    manifest = load_manifest(PACK)
    pack = IsolatedPack(manifest=manifest, code="def handle(request):\n    return {'ok': True}\n")
    with pytest.raises(Refused, match="undeclared"):
        pack.call("send_secret", {})
    assert pack.access_log[-1]["allowed"] is False


def test_pack_crash_hang_and_nonsense_are_contained():
    manifest = load_manifest(PACK)
    crash = IsolatedPack(
        manifest=manifest,
        code="def handle(request):\n    raise RuntimeError('boom')\n",
    )
    with pytest.raises(Refused, match="failed"):
        crash.call("check", {})
    hang = IsolatedPack(
        manifest=manifest,
        code="def handle(request):\n    import time\n    time.sleep(5)\n    return {}\n",
        timeout_seconds=0.2,
    )
    with pytest.raises(Refused, match="hung"):
        hang.call("check", {})
    nonsense = IsolatedPack(
        manifest=manifest,
        code="def handle(request):\n    return 'nope'\n",
    )
    with pytest.raises(Refused, match="nonsense"):
        nonsense.call("check", {})


def test_pack_update_creates_configuration_and_stale_evidence(factory, owner):
    manifest = load_manifest(PACK)
    domain, config = factory.define_from_pack(manifest, [owner])
    manifest.data["version"] = "2"
    manifest.data["goal"] = "Updated synthetic goal"
    updated = factory.update_pack(domain.id, manifest)
    assert updated.id != config.id
    assert updated.evidence_stale is True


def test_harmful_pack_can_be_disabled(factory, owner):
    manifest = load_manifest(PACK)
    domain, _ = factory.define_from_pack(manifest, [owner])
    pack = IsolatedPack(manifest=manifest)
    factory.register_pack(pack)
    factory.disable_domain(domain.id, "harmful addition")
    with pytest.raises(Refused, match="disabled"):
        factory.admit(domain.id, "parcel-1")
    assert pack.disabled is True
