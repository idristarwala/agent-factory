"""Range-based anomaly metrics."""

from __future__ import annotations

import sys
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from proveit.metrics import vus_pr_roc


class VUSTies(unittest.TestCase):
    def test_tied_scores_ignore_input_order(self) -> None:
        for labels in ([0, 0, 1, 1], [1, 1, 0, 0]):
            self.assertEqual(vus_pr_roc([0.0] * 4, labels)["vus_roc"], 0.5)
        self.assertEqual(vus_pr_roc([0.0] * 4, [0, 0, 1, 1]), vus_pr_roc([0.0] * 4, [1, 1, 0, 0]))

    def test_perfect_scores(self) -> None:
        got = vus_pr_roc([0.0] * 10 + [1.0] * 2, [0] * 10 + [1] * 2, 0)
        self.assertGreater(got["vus_pr"], 0.6)


if __name__ == "__main__":
    unittest.main()
