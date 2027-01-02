#!/usr/bin/env python3
from __future__ import annotations

import json
import os
import subprocess
import sys
import unittest
from pathlib import Path
from unittest.mock import patch

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "tools"))

from forecast_mcp.backends import (  # noqa: E402
    MissingBackend,
    _planned_rows,
    _choose_statsforecast_model,
    choose_auto_model,
    forecast_series,
    forecast_tsfm,
    impute_stockouts,
)
from forecast_mcp.server import handle_rpc  # noqa: E402


class SidecarTests(unittest.TestCase):
    def test_initialize_and_list(self) -> None:
        init = handle_rpc({"jsonrpc": "2.0", "id": 1, "method": "initialize", "params": {}})
        self.assertEqual(init["result"]["protocolVersion"], "2024-11-05")
        listed = handle_rpc({"jsonrpc": "2.0", "id": 2, "method": "tools/list"})
        names = {tool["name"] for tool in listed["result"]["tools"]}
        self.assertIn("forecast_series", names)
        self.assertIn("forecast_tsfm", names)

    def test_planned_rows_hold_no_outcomes(self) -> None:
        got = _planned_rows([{"t": 11, "promo": 1}, {"series_id": "a", "t": 11, "price": 2.5, "promo": None}], 10)
        self.assertEqual(got, {("", 11): {"promo": 1.0}, ("a", 11): {"price": 2.5}})
        for bad in ({"t": 11, "promo": 1, "y": 4}, {"t": 10, "promo": 1}):
            with self.assertRaises(ValueError):
                _planned_rows([bad], 10)

    def test_fallback_is_labeled(self) -> None:
        got = forecast_series({"values": [1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14], "horizon": 3, "backend": "python-stdlib"})
        self.assertTrue(got["fallback"])
        self.assertNotEqual(got["engine"], "statsforecast")
        self.assertEqual(got["requested_model"], "auto")
        self.assertTrue(got["selection_reason"])
        self.assertNotEqual(got["selected"], "")

    def test_auto_does_not_default_to_holt_winters_on_short_stock(self) -> None:
        series = [42, 41.5, 41, 40.2, 39.8, 39.5, 39.4, 39.3, 39.25, 39.2, 39.18, 39.15]
        history, actual = series[:-2], series[-2:]
        got = forecast_series({"values": history, "horizon": 2, "backend": "python-stdlib"})
        hw = forecast_series({"values": history, "horizon": 2, "backend": "python-stdlib", "model": "holt_winters"})
        self.assertEqual(got["requested_model"], "auto")
        self.assertNotEqual(got["selected"], "holt_winters")
        auto_mae = sum(abs(a - b) for a, b in zip(got["point"], actual)) / 2
        hw_mae = sum(abs(a - b) for a, b in zip(hw["point"], actual)) / 2
        self.assertLess(auto_mae, hw_mae)

    def test_auto_scores_negative_series_without_clipping(self) -> None:
        history = [-10, -12, -14, -16, -18, -20, -22, -24, -26, -28, -30, -32]
        got = forecast_series({"values": history, "horizon": 2, "backend": "python-stdlib"})
        scores = got["scores"]
        self.assertGreater(len(set(scores.values())), 1)
        self.assertLess(scores["naive"], 10)
        self.assertTrue(all(v < 0 for v in got["point"]))

    def test_auto_period_is_not_taken_from_held_out_history(self) -> None:
        history = [10.0] * 12 + [20.0, 4.0, 20.0, 4.0]
        leaked = choose_auto_model(history, 2, 2)
        honest = choose_auto_model(history, 2, 0)
        self.assertNotEqual(leaked["scores"], honest["scores"])

    def test_statsforecast_short_series_falls_back_to_naive(self) -> None:
        choice = _choose_statsforecast_model([1, 2, 3, 4, 5], 2, 0)
        self.assertEqual(choice["model"], "naive")
        self.assertIn("last value", choice["reason"])
        self.assertLess(choice["folds"], 2)
        # 11 points at horizon 3 cannot support two library folds.
        choice = _choose_statsforecast_model(list(range(11)), 3, 0)
        self.assertEqual(choice["model"], "naive")
        self.assertLess(choice["folds"], 2)
        stdlib = choose_auto_model(list(range(11)), 3, 0)
        self.assertEqual(stdlib["model"], "naive")
        self.assertLess(stdlib["folds"], 2)

    def test_auto_imputes_each_training_fold_separately(self) -> None:
        observed = [10.0] * 9 + [0.0, 100.0, 100.0]
        inventory = [5.0] * 9 + [0.0, 5.0, 5.0]
        full = impute_stockouts(observed, inventory)
        self.assertEqual(full[9], 40.0)
        self.assertEqual(impute_stockouts(observed[:10], inventory[:10])[9], 10.0)
        honest = choose_auto_model(observed, 2, 0, inventory)
        leaked = choose_auto_model(full, 2, 0)
        self.assertNotEqual(honest["scores"]["naive"], leaked["scores"]["naive"])
        got = forecast_series(
            {"values": observed, "inventory": inventory, "horizon": 2, "backend": "python-stdlib"}
        )
        self.assertEqual(got["scores"]["naive"], honest["scores"]["naive"])
        self.assertNotEqual(got["scores"]["naive"], leaked["scores"]["naive"])

        seen: list[list[float]] = []

        def fake_point(history, horizon, period, model):
            seen.append(list(history))
            return [history[-1]] * horizon, model

        with patch("forecast_mcp.backends._statsforecast_point", side_effect=fake_point):
            _choose_statsforecast_model(observed, 2, 0, inventory)
        self.assertTrue(seen)
        self.assertTrue(any(len(train) == 10 and train[-1] == 10.0 for train in seen))
        self.assertFalse(any(len(train) == 10 and train[-1] == 40.0 for train in seen))

    def test_auto_leaves_sold_out_holdout_weeks_out_of_the_score(self) -> None:
        values = [100.0 + 4 * i for i in range(24)]
        stock = [50.0] * 24
        full = choose_auto_model(values, 4, 0, stock)
        censored = list(values)
        censored_stock = list(stock)
        for i in range(20, 24):
            censored[i] = 0.0
            censored_stock[i] = 0.0
        scored_as_zero = choose_auto_model(censored, 4, 0)
        honest = choose_auto_model(censored, 4, 0, censored_stock)
        self.assertNotEqual(scored_as_zero["model"], honest["model"])
        self.assertEqual(honest["model"], full["model"])
        got = forecast_series(
            {"values": censored, "inventory": censored_stock, "horizon": 4, "backend": "python-stdlib"}
        )
        self.assertEqual(got["selected"], full["model"])

        seen = []

        def fake_point(history, horizon, period, model):
            seen.append(list(history))
            return [history[-1]] * horizon, model

        with patch("forecast_mcp.backends._statsforecast_point", side_effect=fake_point):
            library = _choose_statsforecast_model(censored, 4, 0, censored_stock)
        self.assertGreaterEqual(library["folds"], 2)
        self.assertTrue(seen)

    def test_sidecar_accepts_eight_flows_with_nine_levels(self) -> None:
        flows = [12.0, 9.0, 11.0, 8.0, 10.0, 7.0, 9.0, 6.0]
        levels = [40.0, 28.0, 19.0, 30.0, 22.0, 12.0, 25.0, 16.0, 10.0]
        got = forecast_series({"values": flows, "inventory": levels, "horizon": 2, "backend": "python-stdlib"})
        self.assertEqual(len(got["point"]), 2)

    def test_statsforecast_auto_uses_rolling_origin_folds(self) -> None:
        series = [float(i) for i in range(20)]

        def fake_point(history, horizon, period, model):
            start = history[-1] + 1
            if model == "autoarima":
                return [start + i for i in range(horizon)], "AutoARIMA"
            return [history[-1]] * horizon, model

        with patch("forecast_mcp.backends._statsforecast_point", side_effect=fake_point):
            choice = _choose_statsforecast_model(series, 3, 0)
        self.assertGreaterEqual(choice["folds"], 2)
        self.assertEqual(choice["model"], "autoarima")
        self.assertIn("rolling-origin", choice["reason"])
        self.assertIn("autoarima", choice["scores"])
        self.assertEqual(choice["scores"]["autoarima"], 0.0)

    def test_statsforecast_backend_fails_when_missing(self) -> None:
        try:
            import statsforecast  # noqa: F401
        except Exception:
            with self.assertRaises(MissingBackend):
                forecast_series({"values": [1, 2, 3, 4, 5, 6, 7, 8], "horizon": 2, "backend": "statsforecast"})
        else:
            got = forecast_series({"values": list(range(24)), "horizon": 3, "backend": "statsforecast", "period": 7})
            self.assertEqual(got["engine"], "statsforecast")
            self.assertFalse(got["fallback"])

    def test_tsfm_fails_without_weights(self) -> None:
        env_dir = os.environ.pop("AGENT_FACTORY_TSFM_MODEL_DIR", None)
        env_url = os.environ.pop("AGENT_FACTORY_TSFM_HTTP_URL", None)
        try:
            with self.assertRaises(MissingBackend):
                forecast_tsfm({"values": [1, 2, 3, 4], "horizon": 2})
        finally:
            if env_dir is not None:
                os.environ["AGENT_FACTORY_TSFM_MODEL_DIR"] = env_dir
            if env_url is not None:
                os.environ["AGENT_FACTORY_TSFM_HTTP_URL"] = env_url

    def test_stdio_roundtrip(self) -> None:
        proc = subprocess.run(
            [sys.executable, "-m", "forecast_mcp"],
            cwd=str(ROOT / "tools"),
            input='{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}\n{"jsonrpc":"2.0","id":2,"method":"tools/list"}\n',
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        lines = [json.loads(line) for line in proc.stdout.splitlines() if line.strip()]
        self.assertEqual(lines[0]["result"]["serverInfo"]["name"], "agent-factory-forecast")
        self.assertGreaterEqual(len(lines[1]["result"]["tools"]), 3)


if __name__ == "__main__":
    unittest.main()
