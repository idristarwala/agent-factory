#!/usr/bin/env python3
"""Fail unless a binary serves the operator UI built from the current web/dist."""

from __future__ import annotations

import argparse
import os
import pathlib
import socket
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request

ROOT = pathlib.Path(__file__).resolve().parents[1]


def free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def fetch(url: str) -> bytes:
    with urllib.request.urlopen(url, timeout=5) as response:
        return response.read()


def dist_files(dist: pathlib.Path) -> list[pathlib.Path]:
    files = [path for path in dist.rglob("*") if path.is_file()]
    if not files:
        raise SystemExit(f"{dist} has no built UI files")
    return sorted(files)


def main() -> int:
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", required=True)
    parser.add_argument("--dist", default=str(ROOT / "web" / "dist"))
    args = parser.parse_args()

    binary = pathlib.Path(args.binary).resolve()
    dist = pathlib.Path(args.dist).resolve()
    index = dist / "index.html"
    if not binary.is_file():
        print(f"missing binary {binary}", file=sys.stderr)
        return 1
    if not index.is_file():
        print(f"missing built UI {index}; run the web build first", file=sys.stderr)
        return 1
    index_text = index.read_text(encoding="utf-8")
    if "UI_PLACEHOLDER" in index_text:
        print("web/dist/index.html is still the placeholder", file=sys.stderr)
        return 1
    if "/assets/" not in index_text:
        print("built UI index.html does not reference hashed assets", file=sys.stderr)
        return 1

    port = free_port()
    with tempfile.TemporaryDirectory(prefix="embedded-ui-") as tmp:
        work = pathlib.Path(tmp)
        env = os.environ.copy()
        env.pop("DATABASE_URL", None)
        env["AGENT_FACTORY_DB"] = str(work / "factory.db")
        env.setdefault("AGENT_FACTORY_BOOTSTRAP_TOKEN", "embedded-ui-check")
        proc = subprocess.Popen(
            [str(binary), "serve", "--addr", f"127.0.0.1:{port}", "--no-workers"],
            cwd=work,
            env=env,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.PIPE,
            text=True,
        )
        try:
            url = f"http://127.0.0.1:{port}"
            last_error = ""
            for _ in range(40):
                if proc.poll() is not None:
                    err = proc.stderr.read() if proc.stderr else ""
                    print(f"serve exited before becoming ready: {err}", file=sys.stderr)
                    return 1
                try:
                    fetch(f"{url}/healthz")
                    break
                except (urllib.error.URLError, TimeoutError) as exc:
                    last_error = str(exc)
                    time.sleep(0.25)
            else:
                print(f"serve did not become ready: {last_error}", file=sys.stderr)
                return 1

            served_index = fetch(f"{url}/")
            expected_index = index.read_bytes()
            if served_index != expected_index:
                print("served / does not match web/dist/index.html", file=sys.stderr)
                return 1

            for path in dist_files(dist):
                rel = path.relative_to(dist).as_posix()
                served = fetch(f"{url}/{rel}")
                expected = path.read_bytes()
                if served != expected:
                    print(f"served /{rel} does not match {path}", file=sys.stderr)
                    return 1
            print(f"embedded UI matches {dist}")
            return 0
        finally:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)


if __name__ == "__main__":
    raise SystemExit(main())
