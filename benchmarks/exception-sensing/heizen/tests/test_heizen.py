#!/usr/bin/env python3
"""Offline tests for the Heizen adapter. No network and no paid model calls."""

from __future__ import annotations

import json
import sys
import tempfile
import unittest
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parents[1]
sys.path.insert(0, str(HERE))

import prepare  # noqa: E402
import score  # noqa: E402

SAMPLE = HERE / "sample"
MANIFEST = json.loads((HERE / "manifest.json").read_text(encoding="utf-8"))


class HeizenAdapterTests(unittest.TestCase):
    def test_manifest_records_source_license_and_checksum(self) -> None:
        self.assertEqual(MANIFEST["license"], "CC BY 4.0")
        self.assertEqual(MANIFEST["checksum"], "11082f6414326b8a9b920f40a0dbb016376af3d156dda73b57e82130300d128c")
        self.assertFalse(MANIFEST["login_required"])
        self.assertIn("heizen.work", MANIFEST["source_url"])

    def test_checksum_mismatch_is_refused(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            path = Path(tmp) / "bad.zip"
            with zipfile.ZipFile(path, "w") as archive:
                archive.writestr("exceptions_synthetic.csv", "exception_id\n")
            with self.assertRaises(SystemExit):
                prepare.verify_zip(path)

    def test_committed_sample_hides_labels_and_finds_planted_suppliers(self) -> None:
        self.assertTrue((SAMPLE / "train" / "agent.jsonl").exists())
        report = score.score_dir(SAMPLE)
        self.assertEqual(report["leaks"], [])
        self.assertEqual(report["patterns"]["recall"], 1.0)
        self.assertEqual(report["patterns"]["missed"], [])
        self.assertGreater(report["dedup"]["train"]["planted"], 0)
        self.assertTrue(report["dedup"]["train"]["gold_hidden_from_agent"])
        self.assertTrue(report["dedup"]["heldout"]["gold_hidden_from_agent"])
        self.assertTrue(report["dedup"]["train"]["ids_hide_duplicates"])
        self.assertTrue(report["dedup"]["heldout"]["ids_hide_duplicates"])
        self.assertTrue(report["dedup"]["train"]["repeat_text_seen_on_originals"])
        self.assertTrue(report["dedup"]["heldout"]["repeat_text_seen_on_originals"])
        self.assertEqual(report["dedup"]["train"]["missing_original"], [])
        self.assertIn("accuracy", report["severity"]["heldout_text_majority"])
        self.assertIn("accuracy", report["resolution_kind"]["heldout_text_majority"])
        self.assertEqual(report["severity"]["heldout_text_majority"]["predictor"], "train_text_majority")
        self.assertEqual(report["severity"]["oracle_code_upper_bound"]["predictor"], "oracle_code_upper_bound")
        self.assertNotIn("heldout_per_code_majority", report["severity"])
        self.assertIn("false_supplier_flags", report["patterns"]["frequency_baseline"])

    def test_text_baseline_does_not_read_heldout_labels(self) -> None:
        train_agent = score.read_jsonl(SAMPLE / "train" / "agent.jsonl")
        train_labels = score.read_jsonl(SAMPLE / "train" / "labels.jsonl")
        held_agent = score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")
        baseline = score.text_majority(train_agent, train_labels, "severity")
        stripped = [{"id": row["id"], "description": row["description"]} for row in held_agent]
        held_labels = score.read_jsonl(SAMPLE / "heldout" / "labels.jsonl")
        report = score.score_text_field(stripped, held_labels, "severity", baseline)
        self.assertEqual(report["predictor"], "train_text_majority")
        self.assertGreater(report["total"], 0)
        for row in stripped:
            self.assertNotIn("code", row)
            self.assertNotIn("severity", row)

    def test_train_and_heldout_ids_do_not_overlap(self) -> None:
        train = {row["id"] for row in score.read_jsonl(SAMPLE / "train" / "agent.jsonl")}
        held = {row["id"] for row in score.read_jsonl(SAMPLE / "heldout" / "agent.jsonl")}
        self.assertTrue(train)
        self.assertTrue(held)
        self.assertEqual(train & held, set())

    def test_duplicate_ids_and_text_do_not_reveal_repeats(self) -> None:
        for split in ("train", "heldout"):
            agent_rows = score.read_jsonl(SAMPLE / split / "agent.jsonl")
            labels = {row["id"]: row for row in score.read_jsonl(SAMPLE / split / "labels.jsonl")}
            ids = [row["id"] for row in agent_rows]
            for index, left in enumerate(ids):
                for right in ids[index + 1 :]:
                    self.assertNotIn(left, right)
                    self.assertNotIn(right, left)
            originals = [row for row in agent_rows if not labels[row["id"]].get("duplicate_of")]
            original_texts = [row["description"] for row in originals]
            for row in agent_rows:
                self.assertFalse(row["id"].endswith("-R1"))
                self.assertNotIn("second report", row["description"].lower())
                self.assertNotIn("same operational event", row["description"].lower())
                if labels[row["id"]].get("duplicate_of"):
                    paraphrase = row["description"].split("; ")[-1].rstrip(".")
                    self.assertTrue(any(paraphrase in text for text in original_texts), row["id"])
            repeat_ids = [row["id"] for row in agent_rows if labels[row["id"]].get("duplicate_of")]
            self.assertTrue(repeat_ids)
            highest = set(sorted(ids)[-len(repeat_ids) :])
            self.assertNotEqual(set(repeat_ids), highest)
            last_ids = [row["id"] for row in agent_rows[-len(repeat_ids) :]]
            self.assertNotEqual(set(last_ids), set(repeat_ids))
            self.assertFalse(any("source_id" in row for row in agent_rows))
            for label in labels.values():
                self.assertTrue(label.get("source_id"))

    def test_descriptions_are_deterministic_and_omit_codes(self) -> None:
        first = prepare.paraphrase("B-PRC", "EX-1", 832)
        second = prepare.paraphrase("B-PRC", "EX-1", 832)
        self.assertEqual(first, second)
        self.assertNotIn("B-PRC", first)
        self.assertNotIn("Confirmed price outside tolerance", first)
        other = prepare.paraphrase("B-PRC", "EX-1", 1)
        self.assertIn(other, prepare.PARAPHRASES["B-PRC"])

    def test_agent_record_drops_label_columns(self) -> None:
        row = {
            "exception_id": "EX-9",
            "created_date": "2026-07-01",
            "family": "Procurement",
            "code": "B-NCF",
            "exception_type": "No supplier confirmation",
            "site": "DC East",
            "supplier_id": "SUP-019",
            "severity": "1",
            "owner_role": "Buyer",
            "status": "Open",
            "hours_to_resolve": "",
            "resolution_kind": "judgment",
        }
        agent = prepare.agent_record(row, 832)
        for key in MANIFEST["label_columns"]:
            self.assertNotIn(key, agent)
        self.assertNotIn("B-NCF", json.dumps(agent))
        self.assertNotIn("No supplier confirmation", json.dumps(agent))

    def test_offline_prepare_does_not_need_a_download(self) -> None:
        import subprocess

        proc = subprocess.run(
            [sys.executable, str(HERE / "prepare.py"), "--offline"],
            check=False,
            capture_output=True,
            text=True,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("sample", proc.stdout)
        self.assertTrue((SAMPLE / "ATTRIBUTION.md").read_text(encoding="utf-8").count("CC BY 4.0") >= 1)


if __name__ == "__main__":
    unittest.main()
