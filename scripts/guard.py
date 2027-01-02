#!/usr/bin/env python3
"""Keep a pull request from weakening the checks that judge it.

    python3 scripts/guard.py apply            # CI: put main's guard files in place
    python3 scripts/guard.py verify --pr 123  # the guard-files-changed check
    python3 scripts/guard.py check            # the same check on your branch
    python3 scripts/guard.py list

Guard files are listed in scripts/guard_files.txt. CI runs the version on main
against the code of the pull request. A pull request that changes only guard
files is judged by its own version, needs the guard-change label, and is reviewed
like any other.
"""

from __future__ import annotations

import argparse
import fnmatch
import pathlib
import subprocess
import sys

LIST = "scripts/guard_files.txt"
FLOORS = "tools/coverage_package_floors.txt"
LABEL = "guard-change"


def git(root: pathlib.Path, *args: str) -> str:
    return subprocess.run(["git", *args], cwd=root, check=True, capture_output=True, text=True).stdout


def patterns(text: str) -> list[str]:
    lines = (line.split("#", 1)[0].strip() for line in text.splitlines())
    return [line for line in lines if line]


def is_guard(path: str, rules: list[str]) -> bool:
    """The last rule that fits decides, so a later "!" rule makes an exception."""
    found = False
    for rule in rules:
        name = rule.removeprefix("!")
        if path == name or fnmatch.fnmatchcase(path, name) or name.endswith("/") and path.startswith(name):
            found = not rule.startswith("!")
    return found


def floors(text: str) -> dict[str, float]:
    return {name: float(value) for name, value in (line.split() for line in patterns(text))}


def lowered(before: str, after: str) -> list[str]:
    """Packages whose floor was lowered or removed. New and higher ones are fine."""
    now = floors(after)
    return [name for name, value in floors(before).items() if now.get(name, -1.0) < value]


def merged_floors(main: str, branch: str, exists) -> str:
    """The stricter floor for each package. A deleted package needs none."""
    out = floors(branch)
    for name, value in floors(main).items():
        out[name] = max(value, out.get(name, value))
    return "".join(f"{name} {value}\n" for name, value in sorted(out.items()) if exists(name))


def judge(changed: list[str], labels: list[str], rules: list[str], floor_drops: list[str] | None) -> tuple[bool, str]:
    """changed holds every path the pull request touches, old names included.

    floor_drops is None when the package floors could not be compared."""
    guards = [path for path in changed if is_guard(path, rules)]
    if floor_drops == []:
        guards = [path for path in guards if path != FLOORS]
    if not guards:
        return True, "No guard file was loosened or changed"
    others = [path for path in changed if not is_guard(path, rules)]
    names = ", ".join(guards[:3]) + (f" and {len(guards) - 3} more" if len(guards) > 3 else "")
    if others:
        return False, f"Move guard files to their own pull request: {names}"
    if LABEL not in labels:
        return False, f"Add the {LABEL} label: {names}"
    return True, f"A separate {LABEL} pull request: {names}"


def apply(root: pathlib.Path, base: str) -> list[str]:
    """Put main's guard files in the working tree. Returns the files that changed."""
    try:
        rules = patterns(git(root, "show", f"{base}:{LIST}"))
    except subprocess.CalledProcessError:
        print(f"{base} has no {LIST} yet")
        return []
    changed = [line for line in git(root, "diff", "--name-only", "--no-renames", base, "--").splitlines() if line]
    guards = [path for path in changed if is_guard(path, rules)]
    if guards and len(guards) == len(changed):
        print("only guard files changed, so this pull request is judged by its own version")
        return []
    on_base = set(git(root, "ls-tree", "-r", "--name-only", base).splitlines())
    done = []
    for path in guards:
        target = root / path
        if path == FLOORS:
            branch = target.read_text(encoding="utf-8") if target.exists() else ""
            target.write_text(merged_floors(git(root, "show", f"{base}:{path}"), branch, lambda name: (root / name).is_dir()), encoding="utf-8")
        elif path in on_base:
            git(root, "checkout", base, "--", path)
        else:
            target.unlink()
        done.append(path)
    # main may list a package that this branch deletes.
    if FLOORS not in guards and (root / FLOORS).exists():
        text = (root / FLOORS).read_text(encoding="utf-8")
        gone = [name for name in floors(text) if not (root / name).is_dir()]
        if gone:
            (root / FLOORS).write_text(merged_floors(text, text, lambda name: name not in gone), encoding="utf-8")
            done.append(FLOORS)
    return done


def cmd_verify(repo: str, pr: int, status: bool) -> int:
    sys.path.insert(0, str(pathlib.Path(__file__).resolve().parent))
    import attest

    repo = repo or attest.repo_name()
    pull = attest.api(f"repos/{repo}/pulls/{pr}")
    files = attest.paged(f"repos/{repo}/pulls/{pr}/files")
    changed = sorted({name for file in files for name in (file["filename"], file.get("previous_filename")) if name})
    rules = patterns((attest.ROOT / LIST).read_text(encoding="utf-8"))
    drops = None
    if FLOORS in changed:
        before = attest.file_at(repo, FLOORS, pull["base"]["sha"])
        after = attest.file_at(pull["head"]["repo"]["full_name"], FLOORS, pull["head"]["sha"])
        # The branch may be older than main, so compare with where it started.
        start = attest.api(f"repos/{repo}/compare/{pull['base']['sha']}...{pull['head']['sha']}")["merge_base_commit"]["sha"]
        before = attest.file_at(repo, FLOORS, start) or before
        drops = lowered(before or "", after or "")
    ok, text = judge(changed, [label["name"] for label in pull["labels"]], rules, drops)
    # GitHub lists at most 3,000 files, so a longer list cannot be judged.
    if len(files) != pull["changed_files"]:
        ok, text = False, "GitHub did not list every changed file; split the pull request"
    print(f"guard-files-changed: {'ok' if ok else 'failed'}: {text}")
    if status:
        attest.set_status(repo, pull["head"]["sha"], "guard-files-changed", ok, text)
    return 0 if ok or status else 1


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    commands = parser.add_subparsers(dest="command", required=True)
    one = commands.add_parser("apply")
    one.add_argument("--base", default="origin/main")
    commands.add_parser("check")
    commands.add_parser("list")
    two = commands.add_parser("verify")
    two.add_argument("--pr", type=int, required=True)
    two.add_argument("--repo", default="")
    two.add_argument("--status", action="store_true", help="report the result as a commit status")
    args = parser.parse_args()
    if args.command == "verify":
        return cmd_verify(args.repo, args.pr, args.status)
    root = pathlib.Path(git(pathlib.Path.cwd(), "rev-parse", "--show-toplevel").strip())
    if args.command == "list":
        rules = patterns((root / LIST).read_text(encoding="utf-8"))
        print("\n".join(path for path in git(root, "ls-files").splitlines() if is_guard(path, rules)))
        return 0
    if args.command == "check":
        start = git(root, "merge-base", "origin/main", "HEAD").strip()
        changed = git(root, "diff", "--name-only", "--no-renames", start, "--").splitlines()
        try:
            rules = patterns(git(root, "show", f"{start}:{LIST}"))
        except subprocess.CalledProcessError:
            print(f"main has no {LIST} yet")
            return 0
        before = git(root, "show", f"{start}:{FLOORS}")
        ok, text = judge(changed, [LABEL], rules, lowered(before, (root / FLOORS).read_text(encoding="utf-8")))
        print(text)
        return 0 if ok else 1
    for path in apply(root, args.base):
        print(f"using main's {path}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
