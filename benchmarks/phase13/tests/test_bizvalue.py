"""The Python business-value scorer agrees with internal/bizvalue on analyst savings."""

from __future__ import annotations

import json
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

from harness.bizvalue import score  # noqa: E402


class AnalystSavingsTests(unittest.TestCase):
    def test_shared_cases(self) -> None:
        shared = json.loads((ROOT / "fixtures/analyst_savings.json").read_text(encoding="utf-8"))
        savings = {}
        for case in shared["cases"]:
            got = score(case, shared["costs"])
            savings[case["method"]] = got["analyst_savings_usd"]
            with self.subTest(case["method"]):
                self.assertEqual(got["analyst_hours_saved"], case["analyst_hours_saved"])
                self.assertEqual(got["analyst_savings_usd"], case["analyst_savings_usd"])
        self.assertEqual(savings["no_action"], 0)
        self.assertLess(savings["no_action"], savings["oracle"])
        self.assertLess(savings["finds_nothing"], savings["oracle"])


if __name__ == "__main__":
    unittest.main()
