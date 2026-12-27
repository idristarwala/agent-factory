from __future__ import annotations

from pathlib import Path

from agent_factory.eval.experiment import REPEATS, run_experiment
from agent_factory.eval.generate import generate
from agent_factory.eval.planted import run_planted
from agent_factory.factory import Factory
from agent_factory.model import EvidenceStatus, Person, Sensitivity
from agent_factory.packs import load_pack_directory
from agent_factory.sources import Lookup, MemorySource

ROOT = Path(__file__).resolve().parents[1]


def test_three_domains_load_without_foundation_names():
    foundation = ROOT / "src" / "agent_factory"
    before = {path.name: path.read_text(encoding="utf-8") for path in foundation.glob("*.py")}
    for name in ("grouping", "support", "claims"):
        pack = load_pack_directory(ROOT / "packs" / name)
        assert pack.manifest.id == name
        assert "op:propose" in pack.manifest.permissions
    after = {path.name: path.read_text(encoding="utf-8") for path in foundation.glob("*.py")}
    assert before == after


def test_grouping_pack_proposes(tmp_path):
    factory = Factory(tmp_path / "g.db")
    owner = Person(id="owner-1", name="Owner", authorities=["owner", "expert"])
    pack = load_pack_directory(ROOT / "packs" / "grouping")
    factory.register_pack(pack)
    domain, _ = factory.define_from_pack(pack.manifest, [owner])
    source = MemorySource()
    source.put(
        "set-1",
        Lookup(
            name="listings",
            status=EvidenceStatus.PRESENT,
            value=[{"id": "a", "model": "M1", "width": "regular"}],
            sensitivity=Sensitivity.INTERNAL,
        ),
    )
    factory.register_source(domain.id, source)
    case = factory.admit(domain.id, "set-1")
    factory.observe(case.id, ["listings"])
    proposal = factory.propose(case.id)
    assert proposal.answer in domain.allowed_answers
    factory.close()


def test_claims_domain_has_no_outside_action():
    pack = load_pack_directory(ROOT / "packs" / "claims")
    assert pack.manifest.data["allowed_actions"] == []


def test_generator_keeps_families_and_hides_rules(tmp_path):
    payload = generate(3, tmp_path)
    assert (tmp_path / "hidden" / "rules.json").exists()
    public = (tmp_path / "public" / "cases.json").read_text(encoding="utf-8")
    assert "same model and same width" not in public
    families = {}
    for case in payload["datasets"]["grouping"]:
        families.setdefault(case["family"], set()).add(case["split"])
    assert all(len(splits) == 1 for splits in families.values())
    styles = {item["style"] for item in payload["comments"]["grouping"]}
    assert styles == {"precise", "vague", "emotional", "partly_wrong", "contradictory"}


def test_experiment_and_planted_gate(tmp_path):
    assert REPEATS >= 5
    report = run_experiment(5, tmp_path)
    assert set(report["domains"]) == {"grouping", "support", "claims"}
    for domain in report["domains"].values():
        assert "learning_E_minus_D" in domain
        assert domain["gain_interval"]["families"] >= 1
    planted = run_planted(3, tmp_path)
    assert set(planted) == {
        "useful",
        "useless",
        "harmful",
        "too_wide",
        "conflicting",
        "overreaching",
    }
    assert planted["useful"]["last_outcome"] == "active"
    assert planted["overreaching"]["last_outcome"] == "declined"
    assert planted["harmful"]["last_outcome"] == "held_harm_shown"
