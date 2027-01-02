#!/usr/bin/env python3
"""Fail if aligned agent instruction files drift from AGENTS.md or docs name missing commands."""

from __future__ import annotations

import json
import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[1]
CANONICAL = (ROOT / "AGENTS.md").read_text(encoding="utf-8")

ALIGNED = [
    ROOT / "CLAUDE.md",
    ROOT / "GEMINI.md",
    ROOT / ".github" / "copilot-instructions.md",
    ROOT / ".cursor" / "rules" / "agent-factory.mdc",
    ROOT / ".agent" / "AGENTS.md",
    ROOT / ".agents" / "AGENTS.md",
]

REQUIRED_COMMANDS = [
    "go test -race ./...",
    "go vet ./...",
    "agent-factory quickstart",
    "npm ci && npm run typecheck && npm run build",
    "python3 scripts/check_agent_docs.py",
    "make release-prep VERSION=",
    "make precheck",
]

REQUIRED_INVARIANTS = [
    "present",
    "absent",
    "unknown",
    "failed",
    "Unknown",
    "FOR UPDATE SKIP LOCKED",
]

# Antigravity cuts files at 24,000 bytes and Codex stops at 32 KiB by default.
MAX_CANONICAL_BYTES = 16_000
MAX_ALIGNED_BYTES = 4_000
MAX_TOPIC_BYTES = 20_000

SHARED_RULES = re.compile(r"<!-- shared-agent-rules:start -->\n.*?<!-- shared-agent-rules:end -->", re.DOTALL)


def shared_rules_errors(texts: dict[str, str]) -> list[str]:
    """Report files whose shared rules block is missing or differs from the first one."""
    errors: list[str] = []
    expected: tuple[str, str] | None = None
    for name, text in texts.items():
        blocks = SHARED_RULES.findall(text)
        if len(blocks) != 1:
            errors.append(f"{name} needs exactly one shared-agent-rules block, found {len(blocks)}")
        elif expected is None:
            expected = (name, blocks[0])
        elif blocks[0] != expected[1]:
            errors.append(f"{name} shared-agent-rules block differs from {expected[0]}")
    return errors


def size_error(name: str, size: int, limit: int) -> list[str]:
    if size <= limit:
        return []
    return [f"{name} is {size} bytes, over its {limit}-byte limit; move detail to docs/agents/ or CHANGELOG.md"]


def topic_errors(canonical: str, topics: dict[str, int]) -> list[str]:
    """Report topic files that are too large, unlisted in AGENTS.md, or listed but missing."""
    errors: list[str] = []
    for name, size in topics.items():
        errors.extend(size_error(name, size, MAX_TOPIC_BYTES))
        if f"`{name}`" not in canonical:
            errors.append(f"AGENTS.md does not list {name}")
    for name in sorted(set(re.findall(r"docs/agents/[^`\s)]+\.md", canonical)) - set(topics)):
        errors.append(f"AGENTS.md lists missing file {name}")
    return errors


# Go files must be named after the topic they implement, not a build wave or product version.
# Wave labels are wave plus a number or a short suffix such as wave_c or waveb.
# Version labels are a leading v plus digits, or _v plus at least two digits.
WAVE_OR_VERSION_GO = re.compile(
    r"(?:^|[_-])wave(?:\d|[_-]|[bc](?:[_-]|$))|^v\d+|[_-]v\d{2,}",
    re.IGNORECASE,
)


def wave_or_version_go_files(root: pathlib.Path) -> list[str]:
    """Return Go files whose names still use a wave or version label."""
    found: list[str] = []
    skip = {"node_modules", "vendor", ".git"}
    for path in root.rglob("*.go"):
        if skip.intersection(path.parts):
            continue
        if WAVE_OR_VERSION_GO.search(path.name):
            found.append(path.relative_to(root).as_posix())
    return found


def hook_errors(path: pathlib.Path) -> list[str]:
    """The Claude Code Stop hook has to ask for a precheck."""
    name = ".claude/settings.json"
    try:
        groups = json.loads(path.read_text(encoding="utf-8"))["hooks"]["Stop"]
        commands = [hook["command"] for group in groups for hook in group["hooks"] if hook["type"] == "command"]
    except FileNotFoundError:
        return [f"missing {name}"]
    except (ValueError, KeyError, TypeError) as err:
        return [f"{name} has no valid Stop hook: {err!r}"]
    if not any("scripts/attest.py" in command and command.split()[-1] == "stop-hook" for command in commands):
        return [f"{name} has no Stop hook that runs scripts/attest.py stop-hook"]
    return []


def main() -> int:
    errors: list[str] = []
    errors.extend(
        shared_rules_errors(
            {p.relative_to(ROOT).as_posix(): p.read_text(encoding="utf-8") for p in ALIGNED if p.exists()}
        )
    )
    errors.extend(size_error("AGENTS.md", (ROOT / "AGENTS.md").stat().st_size, MAX_CANONICAL_BYTES))
    topics = {p.relative_to(ROOT).as_posix(): p.stat().st_size for p in sorted((ROOT / "docs" / "agents").rglob("*.md"))}
    errors.extend(topic_errors(CANONICAL, topics))
    for path in ALIGNED:
        if not path.exists():
            errors.append(f"missing aligned file {path.relative_to(ROOT).as_posix()}")
            continue
        errors.extend(size_error(path.relative_to(ROOT).as_posix(), path.stat().st_size, MAX_ALIGNED_BYTES))
        text = path.read_text(encoding="utf-8")
        if "AGENTS.md" not in text and text.strip() != CANONICAL.strip():
            errors.append(f"{path.relative_to(ROOT).as_posix()} neither points to nor mirrors AGENTS.md")
        for command in REQUIRED_COMMANDS:
            if command not in CANONICAL:
                errors.append(f"AGENTS.md missing command {command}")
            if command not in text and "AGENTS.md" not in text:
                errors.append(f"{path.relative_to(ROOT).as_posix()} missing command {command}")
        for invariant in REQUIRED_INVARIANTS:
            if invariant not in CANONICAL:
                errors.append(f"AGENTS.md missing invariant {invariant}")
    for command in REQUIRED_COMMANDS:
        if command.startswith("python3 "):
            script = ROOT / command.split()[1]
            if not script.exists():
                errors.append(f"documented command path missing: {script}")
        if command.startswith("agent-factory "):
            if not (ROOT / "cmd" / "agent-factory" / "main.go").exists():
                errors.append("cmd/agent-factory/main.go missing")
    for doc in [
        "README.md",
        "CONTRIBUTING.md",
        "docs/ARCHITECTURE.md",
        "docs/DOMAIN_AUTHORING.md",
        "docs/CUSTOMIZING.md",
        "docs/RELEASING.md",
        "docs/README.md",
        "docs/getting-started.md",
        "docs/configuration.md",
        "docs/cli.md",
        "docs/api.md",
        "docs/security.md",
        "docs/evaluation.md",
        "llms.txt",
        "llms-full.txt",
    ]:
        if not (ROOT / doc).exists():
            errors.append(f"missing {doc}")
    for skill in ["onboarding", "authoring-a-domain", "running-evals", "debugging", "benchmark-integrity", "self-review"]:
        skill_path = ROOT / ".agents" / "skills" / skill / "SKILL.md"
        if not skill_path.exists():
            errors.append(f"missing {skill_path.relative_to(ROOT).as_posix()}")
    template = (ROOT / ".github" / "PULL_REQUEST_TEMPLATE.md").read_text(encoding="utf-8")
    for name, text in {"AGENTS.md": CANONICAL, ".github/PULL_REQUEST_TEMPLATE.md": template}.items():
        for skill in ["benchmark-integrity", "self-review"]:
            if f".agents/skills/{skill}/SKILL.md" not in text:
                errors.append(f"{name} does not link .agents/skills/{skill}/SKILL.md")
    errors.extend(hook_errors(ROOT / ".claude" / "settings.json"))
    if "scripts/guard_files.txt" not in CANONICAL:
        errors.append("AGENTS.md does not link scripts/guard_files.txt")
    sys.path.insert(0, str(ROOT / "scripts"))
    from check_prepared_scorecard import missing_prepared_scorecard

    errors.extend(missing_prepared_scorecard())
    banned = re.compile(r"python -m agent_factory|packs/.*/pack\.py|src/agent_factory")
    for path in ROOT.rglob("*"):
        if path.is_file() and path.suffix in {".md", ".txt"} and "node_modules" not in path.parts:
            text = path.read_text(encoding="utf-8", errors="ignore")
            if banned.search(text):
                errors.append(f"{path.relative_to(ROOT).as_posix()} still documents the removed Python workflow")
    for name in wave_or_version_go_files(ROOT):
        errors.append(
            f"{name} is named after a wave or version; rename it after the topic it implements. "
            "Names such as wavelet.go are fine; wave17.go and v090.go are not."
        )
    if errors:
        print("\n".join(errors))
        return 1
    print("agent docs aligned")
    return 0


if __name__ == "__main__":
    sys.exit(main())
