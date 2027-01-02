#!/usr/bin/env python3
"""Make the data, run every method on it, audit the transcripts, and score from outside.

`--offline` uses the public practice seed and a scripted stand-in for the model. It
proves that the parts work and says nothing about any model. `--live` draws a secret
seed, needs a spending cap, and is the only mode whose scorecard may be published.
"""

from __future__ import annotations

import argparse
import json
import os
import shutil
import sys
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

import agent  # noqa: E402
import audit  # noqa: E402
import factory  # noqa: E402
import generate  # noqa: E402
import real_slice  # noqa: E402
import score  # noqa: E402
import statistical  # noqa: E402

CAP = "RETAIL_DISCOVERY_SPEND_CAP_USD"
NO_MODEL = "no model, no transcript"
FACTORY_LIMIT_USD = 2.0  # for one dataset; the cap holds for the whole run


def models(path: Path = HERE / "models.json") -> dict:
    config = json.loads(path.read_text(encoding="utf-8"))
    roles = [config[role] for role in ("steward", "judge", "arbiter")]
    if len(set(roles)) != 3 or len({name.split("/")[0] for name in roles}) != 3:
        raise SystemExit("steward, judge, and arbiter must be three different models from three different makers")
    if not 0 <= config["temperature"] <= 0.2 or not isinstance(config["seed"], int):
        raise SystemExit("benchmark runs need a low temperature and a fixed seed")
    return config


def cap_from_env() -> float:
    try:
        cap = float(os.environ[CAP])
    except (KeyError, ValueError):
        raise SystemExit(f"a live run needs {CAP}") from None
    if not 0 < cap < float("inf"):
        raise SystemExit(f"{CAP} must be a positive number")
    return cap


def run_agent(folders: dict[str, Path], provider: agent.Provider, max_turns: int) -> dict[str, dict]:
    return {dataset: agent.investigate(folder, provider, max_turns) for dataset, folder in folders.items()}


def totals(answers: dict[str, dict]) -> tuple[float, int]:
    return round(sum(a["cost_usd"] for a in answers.values()), 6), sum(a["turns"] for a in answers.values())


def stripped(answers: dict[str, dict]) -> dict[str, dict]:
    """Only the findings or the error go to the scorer."""
    return {dataset: {key: answer[key] for key in ("findings", "error") if key in answer} for dataset, answer in answers.items()}


def benchmark(work: Path, config: dict, provider: agent.Provider, live: bool, real_folder: Path = real_slice.SAMPLE,
              binary: Path | None = None) -> dict:
    agent_dir, sealed_dir = work / "agent", work / "sealed"
    made = generate.generate(agent_dir, sealed_dir, None if live else generate.MANIFEST["practice_seed"])
    leaks = audit.audit_inputs(agent_dir, sealed_dir)
    if leaks:
        raise SystemExit("answers leaked into the agents' data: " + "; ".join(leaks[:5]))
    folders = {dataset: agent_dir / dataset for dataset in made["datasets"]}
    with ThreadPoolExecutor(max_workers=1 if live else 4) as pool:
        statistics = dict(zip(folders, pool.map(statistical.find, folders.values())))
    asked = run_agent(folders, provider, config["max_turns"])
    checked = audit.audit_transcripts({d: answer["transcript"] for d, answer in asked.items()}, sealed_dir)
    real_slice.write_agent_folder(work / "real", real_folder)
    real = {"sql_agent": agent.investigate(work / "real", provider, config["max_turns"])} if live else {}
    spent, turns = totals(asked)
    methods = {
        "statistical": {"audit": NO_MODEL, **score.score_run(stripped(statistics), agent_dir, sealed_dir, 0.0, 0)},
        "sql_agent": {"audit": checked, **score.score_run(stripped(asked), agent_dir, sealed_dir, spent, turns)},
    }
    transcripts = {"sql_agent": {d: answer["transcript"] for d, answer in asked.items()}}
    if binary is None:
        methods.update({name: {"not_run": "no --binary was given"} for name in ("pack_detectors", "agent_factory")})
    else:
        relayed = provider if live else factory.StandIn()
        with ThreadPoolExecutor(max_workers=1 if live else 4) as pool:
            fixed = dict(zip(folders, pool.map(lambda folder: factory.pack_detectors(binary, folder), folders.values())))
            built = dict(zip(folders, pool.map(lambda folder: factory.investigate(binary, folder, relayed, config, FACTORY_LIMIT_USD), folders.values())))
        if live:
            real["agent_factory"] = factory.investigate(binary, work / "real", relayed, config, FACTORY_LIMIT_USD)
        transcripts["agent_factory"] = {d: answer["transcript"] for d, answer in built.items()}
        methods["pack_detectors"] = {"audit": NO_MODEL, **score.score_run(stripped(fixed), agent_dir, sealed_dir, 0.0, 0)}
        methods["agent_factory"] = {"audit": audit.audit_transcripts(transcripts["agent_factory"], sealed_dir), **score.score_run(stripped(built), agent_dir, sealed_dir, *totals(built))}
    with_model = [method for name, method in methods.items() if name in transcripts]
    return {
        "benchmark": generate.MANIFEST["id"], "version": generate.MANIFEST["version"],
        "mode": "live" if live else "offline practice with a scripted stand-in, not a result",
        "answers_sha256": made["commitment"],
        "models": config if live else {**config, "worker": "scripted stand-in"},
        "agents_use_pack_detectors": False, "agents_use_labels": False,
        "methods": methods,
        "real_data": real_slice.score(stripped(real), real_folder),
        "spend_usd": round(sum(m["summary"]["cost"]["usd"] for m in with_model) + sum(answer["cost_usd"] for answer in real.values()), 6),
        "publishable": live and binary is not None and all(m["audit"]["passes"] and not m["summary"]["failed"] for m in with_model),
        "transcripts": transcripts,
    }


def shown(value, percent: bool = True) -> str:
    return "n/a" if value is None else f"{100 * value:.0f}%" if percent else f"{value:.2f}"


def markdown(card: dict) -> str:
    lines = [
        f"# Retail discovery {card['version']}", "", f"Mode: {card['mode']}. Publishable: {'yes' if card['publishable'] else 'no'}.", "",
        "| Method | Problems found | With the right cause | False, planted | False, quiet | False, holiday | Impact order | Specificity | USD per true finding | Turns | Gate | Audit |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    for name, method in card["methods"].items():
        if "not_run" in method:
            lines.append(f"| {name} | not run: {method['not_run']} |" + " |" * 10)
            continue
        s, a = method["summary"], method["audit"]
        false = [shown(s["false_discoveries"][kind]["fdr"]) for kind in score.KINDS]
        checked = a if isinstance(a, str) else "pass" if a["passes"] else "FAIL"
        lines.append("| " + " | ".join([
            name, shown(s["recall"]["problems"]), shown(s["recall"]["problems_with_cause"]), *false, shown(s["impact"]["ranking_accuracy"]),
            shown(s["specificity"], False), shown(s["cost"]["usd_per_true_finding"], False), str(s["cost"]["turns"]), s["fdr_gate"], checked,
        ]) + " |")
        if s["failed"]:
            lines.append(f"| {name}: {len(s['failed'])} datasets failed and count as missed |" + " |" * 11)
    real = card["real_data"]
    lines += ["", f"## Real orders: {real['dataset']} ({real['license']})", "", f"{real['train_rows']} orders to search, {real['later_rows']} later orders to check on.", "", "| Method | Findings | Confirmed later |", "| --- | --- | --- |"]
    lines += [f"| {name} | {r.get('findings', 'failed')} | {r.get('confirmed', 'failed')} |" for name, r in real["methods"].items()]
    setup = card["models"]
    lines += ["", "## Setup", "", *(f"- {role}: {setup[role]}" for role in ("worker", "steward", "judge", "arbiter")),
              f"- Temperature {setup['temperature']}, seed {setup['seed']}", f"- Spend: ${card['spend_usd']:.4f}", f"- SHA-256 of the sealed answers: `{card['answers_sha256']}`"]
    return "\n".join(lines) + "\n"


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    mode = parser.add_mutually_exclusive_group(required=True)
    mode.add_argument("--offline", action="store_true")
    mode.add_argument("--live", action="store_true")
    parser.add_argument("--out", type=Path, help="folder for scorecard.json and SCORECARD.md")
    parser.add_argument("--keep", type=Path, help="keep the data, answers, and transcripts in this new folder outside the repository")
    parser.add_argument("--real-folder", type=Path, default=real_slice.SAMPLE, help="output of exception-sensing/dataco/prepare.py")
    parser.add_argument("--binary", type=Path, help="the agent-factory command; runs the factory and the fixed checks of its retail pack")
    args = parser.parse_args(argv)
    config = models()
    if args.live and not args.keep:
        raise SystemExit("a live run needs --keep, so that its answers and transcripts can be checked later")
    if args.live and not args.binary:
        raise SystemExit("a live run needs --binary, so that the factory is compared with the baselines")
    provider = agent.OpenRouter(config, cap_from_env()) if args.live else agent.Scripted()
    work = args.keep or Path(tempfile.mkdtemp(prefix="retail-discovery-"))
    try:
        card = benchmark(work, config, provider, args.live, args.real_folder, args.binary.resolve() if args.binary else None)
        if args.keep:
            (work / "transcripts.json").write_text(json.dumps(card["transcripts"], indent=1), encoding="utf-8")
    finally:
        if not args.keep:
            shutil.rmtree(work, ignore_errors=True)
    del card["transcripts"]
    if args.out:
        args.out.mkdir(parents=True, exist_ok=True)
        (args.out / "scorecard.json").write_text(json.dumps(card, indent=1) + "\n", encoding="utf-8")
        (args.out / "SCORECARD.md").write_text(markdown(card), encoding="utf-8")
    print(markdown(card))
    audits = [method["audit"] for method in card["methods"].values() if isinstance(method.get("audit"), dict)]
    return 0 if all(found["passes"] for found in audits) else 1


if __name__ == "__main__":
    sys.exit(main())
