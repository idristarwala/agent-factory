#!/usr/bin/env python3
"""Replace Store.All call sites in internal/engine non-test files with listKind."""

from __future__ import annotations

import pathlib
import re

ROOT = pathlib.Path(__file__).resolve().parents[1] / "internal" / "engine"
PAT = re.compile(r"((?:f|fac|copy\.factory)\.Store)\.All\(")

for path in sorted(ROOT.glob("*.go")):
    if path.name.endswith("_test.go"):
        continue
    text = path.read_text(encoding="utf-8")
    new = PAT.sub(lambda m: m.group(1).replace(".Store", "") + ".listKind(", text)
    # The lambda above is wrong for copy.factory. Fix explicitly.
    new = text.replace("f.Store.All(", "f.listKind(")
    new = new.replace("fac.Store.All(", "fac.listKind(")
    new = new.replace("copy.factory.Store.All(", "copy.factory.listKind(")
    if new != text:
        path.write_text(new, encoding="utf-8")
        print(path.name)
