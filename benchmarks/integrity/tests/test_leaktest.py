"""The leak test must fail on each kind of leak, and pass on honest data."""

from __future__ import annotations

import random
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(ROOT))

import fixtures  # noqa: E402
from leaktest import MIN_RANKED, Fixture, check_fixture, check_tables, errors_removed, rank_score  # noqa: E402

CODES = ("late_truck", "price_gap", "none")


def honest(seed: int = 5, rows: int = 120, **options) -> Fixture:
    """Labels depend on two columns together, so no single column gives them away."""
    rng = random.Random(seed)
    agent, labels = [], []
    for index in rng.sample(range(10_000, 99_999), rows * 2):
        a, b = rng.randrange(3), rng.randrange(3)
        agent.append({"id": f"R-{index}", "site": "ABC"[a], "lane": "XYZ"[b], "qty": rng.randrange(50), "note": rng.choice(["checked", "waiting"])})
        labels.append({"id": f"R-{index}", "code": CODES[(a + b) % 3], "duplicate_of": "", "units": rng.randrange(100, 900)})
    for split in (0, rows):
        for offset in rng.sample(range(rows), 12):
            labels[split + offset]["duplicate_of"] = labels[split + (offset + 1) % rows]["id"]
    return Fixture("t", agent[:rows], labels[:rows], agent[rows:], labels[rows:], answers=("code", "duplicate_of", "units"), **options)


def pairs(fx: Fixture):
    labels = {row["id"]: row for row in fx.train_labels + fx.heldout_labels}
    for row in fx.train_agent + fx.heldout_agent:
        yield row, labels[row["id"]]


class LeakTest(unittest.TestCase):
    def assert_leak(self, fx: Fixture, expected: str) -> None:
        problems = check_fixture(fx)
        self.assertTrue(any(expected in p for p in problems), f"{expected!r} not in {problems}")

    def test_honest_data_passes(self) -> None:
        for seed in range(5):
            self.assertEqual(check_fixture(honest(seed)), [])

    def test_label_column(self) -> None:
        fx = honest()
        for row, label in pairs(fx):
            row["units"] = 0
        self.assert_leak(fx, "label column units is in the agent input")

    def test_label_value_in_free_text(self) -> None:
        fx = honest()
        row, label = next((r, l) for r, l in pairs(fx) if l["code"] == "late_truck")
        row["note"] = "Driver says: late truck again."
        self.assert_leak(fx, "note contains the label value 'late truck'")

    def test_label_value_in_id(self) -> None:
        fx = honest()
        row, label = next((r, l) for r, l in pairs(fx) if l["code"] == "price_gap")
        row["id"] = label["id"] = "R-price_gap-1"
        self.assert_leak(fx, "id contains the label value 'price gap'")

    def test_planted_marker(self) -> None:
        fx = honest()
        fx.heldout_agent[3]["note"] = "near-miss row"
        self.assert_leak(fx, "planted-case marker 'near miss'")

    def test_row_names_the_row_it_repeats(self) -> None:
        fx = honest()
        row, label = next((r, l) for r, l in pairs(fx) if l["duplicate_of"])
        row["note"] = f"see {label['duplicate_of']}"
        self.assert_leak(fx, "names the row that this row repeats")

    def test_different_id_format(self) -> None:
        fx = honest()
        ids = {l["id"] for l in fx.train_labels + fx.heldout_labels if l["duplicate_of"]}
        rename = {i: i + "B" for i in ids}
        for row in fx.train_agent + fx.heldout_agent + fx.train_labels + fx.heldout_labels:
            row["id"] = rename.get(row["id"], row["id"])
        self.assert_leak(fx, "format of id alone predicts duplicate_of")

    def test_planted_rows_appended_last(self) -> None:
        fx = honest()
        repeats = {l["id"] for l in fx.heldout_labels if l["duplicate_of"]}
        fx.heldout_agent.sort(key=lambda row: row["id"] in repeats)
        self.assert_leak(fx, "row position separates duplicate_of=True")

    def test_planted_rows_have_highest_ids(self) -> None:
        fx = honest()
        number = 100_000
        rename = {}
        for label in fx.heldout_labels:
            if label["duplicate_of"]:
                number += 1
                rename[label["id"]] = f"R-{number}"
        for row in fx.heldout_agent + fx.heldout_labels:
            row["id"] = rename.get(row["id"], row["id"])
        self.assert_leak(fx, "id order separates duplicate_of=True")

    def test_one_column_gives_the_answer(self) -> None:
        fx = honest()
        for row, label in pairs(fx):
            row["queue"] = {"late_truck": "q7", "price_gap": "q2", "none": "q4"}[label["code"]]
        self.assert_leak(fx, "value of queue alone predicts code")

    def test_one_number_gives_the_answer(self) -> None:
        fx = honest()
        rng = random.Random(1)
        for row, label in pairs(fx):
            row["score"] = rng.random() + (5 if label["duplicate_of"] else 0)
        self.assert_leak(fx, "value of score alone predicts duplicate_of")

    def test_fixed_wording_gives_the_answer(self) -> None:
        fx = honest()
        words = {"late_truck": "driver missed slot", "price_gap": "invoice does not match", "none": "all fine"}
        for row, label in pairs(fx):
            row["note"] = f"Site {row['site']} {row['qty']}: {words[label['code']]}"
        self.assert_leak(fx, "wording of note alone predicts code")

    def test_row_counts_give_the_answer(self) -> None:
        fx = honest()
        for index, (row, label) in enumerate(pairs(fx)):
            row["batch"] = "shared" if label["duplicate_of"] else f"b{index}"
        self.assert_leak(fx, "rows sharing batch alone predicts duplicate_of")

    def test_numeric_answer_copied(self) -> None:
        fx = honest()
        for row, label in pairs(fx):
            row["history"] = [3, 4, label["units"]]
        self.assert_leak(fx, "history repeats the numeric answer units")

    def test_ids_shared_by_both_splits(self) -> None:
        fx = honest()
        fx.heldout_agent[0]["id"] = fx.heldout_labels[0]["id"] = fx.train_agent[0]["id"]
        self.assert_leak(fx, "are in both train and heldout")

    def test_empty_split_is_not_a_pass(self) -> None:
        fx = honest()
        fx.heldout_agent = []
        self.assert_leak(fx, "nothing was checked")

    def test_exception_works_and_expires(self) -> None:
        fx = honest(easy={("value of queue", "code"): "test"})
        self.assert_leak(fx, "names no baseline")
        for row, label in pairs(fx):
            row["queue"] = "q"
        self.assert_leak(fx, "no longer needed")
        for row, label in pairs(fx):
            row["queue"] = "q" + label["code"][0]
        fx.easy[("wording of queue", "code")] = "test"
        self.assertEqual(check_fixture(fx), [])
        self.assert_leak(honest(plain_words={"late truck": "test"}), "no longer needed")

    def test_scores_by_hand(self) -> None:
        # Three rows are not the majority answer. One of them is still missed.
        self.assertAlmostEqual(errors_removed(list("aabba"), list("aabbb"), "a"), 2 / 3)
        self.assertEqual(errors_removed(list("aa"), list("aa"), "a"), 0.0)
        # Positives at 1 and 3, negatives at 0 and 2: three of four pairs are in order.
        self.assertEqual(rank_score([0, 1, 2, 3], [False, True, False, True]), 0.75)
        self.assertGreater(MIN_RANKED, 1)


class TableTest(unittest.TestCase):
    truth = {"scenario_id": "case-7", "patterns": [{"id": "P1", "mechanism": "lead_time_drift"}]}

    def problems(self, text: str) -> list[str]:
        with tempfile.TemporaryDirectory() as tmp:
            (Path(tmp) / "t.csv").write_text(text, encoding="utf-8")
            return check_tables("t", [Path(tmp)], self.truth)

    def test_tables(self) -> None:
        self.assertEqual(self.problems("sku,lead_time\nA,3\n"), [])
        self.assertIn("lead time drift", self.problems("sku,note\nA,Lead-time drift\n")[0])
        self.assertIn("pattern id", self.problems("sku,ref\nA,P1\n")[0])
        self.assertIn("injected", self.problems("sku,injected\nA,0\n")[0])

    def test_no_tables_is_not_a_pass(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            self.assertIn("nothing was checked", check_tables("t", [Path(tmp)], self.truth)[0])


class CommittedFixtures(unittest.TestCase):
    def test_committed_fixtures_pass(self) -> None:
        self.assertEqual(fixtures.main(), 0)

    def test_unlisted_fixture_is_reported(self) -> None:
        listed = {k: v for k, v in fixtures.EXCEPTIONS.items() if k != "heizen"}
        found = fixtures.missing_from_list(fixtures.EXCEPTION_SENSING, "sample/manifest.json", listed, "x")
        self.assertEqual(found, ["x/heizen is not listed in integrity/fixtures.py"])


if __name__ == "__main__":
    unittest.main()
