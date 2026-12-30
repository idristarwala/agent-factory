import { useEffect, useState } from "react";
import { asRows, getJSON, postJSON } from "./api";
import type { Row } from "./types";

export function ForecastingPanel({ mode }: { mode: "forecasting" | "backtests" }) {
  const [predictions, setPredictions] = useState<Row[]>([]);
  const [outcomes, setOutcomes] = useState<Row[]>([]);
  const [calibration, setCalibration] = useState<Row | null>(null);
  const [backtests, setBacktests] = useState<Row[]>([]);
  const [lessons, setLessons] = useState<Row[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [domainId, setDomainId] = useState("");
  const [asOf, setAsOf] = useState("");

  async function refresh() {
    setError("");
    try {
      setPredictions(asRows(await getJSON("/api/predictions")));
      setOutcomes(asRows(await getJSON("/api/outcomes")));
      setCalibration((await getJSON("/api/calibration")) as Row);
      setBacktests(asRows(await getJSON("/api/backtests")));
      setLessons(asRows(await getJSON("/api/lessons")));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  const previewLessons = lessons.filter((lesson) => String(lesson.state ?? "") !== "active");

  return (
    <section aria-label={mode === "backtests" ? "Point-in-time backtests" : "Live outcomes and forecasting"}>
      <h2>{mode === "backtests" ? "Point-in-time backtests" : "Live outcomes and forecast calibration"}</h2>
      {error && <p role="alert">{error}</p>}
      {notice && <p role="status">{notice}</p>}
      {mode === "forecasting" && (
        <>
          <h3>Calibration</h3>
          {calibration ? (
            <table>
              <thead>
                <tr>
                  <th>Metric</th>
                  <th>Value</th>
                </tr>
              </thead>
              <tbody>
                {Object.entries(calibration).map(([key, value]) => (
                  <tr key={key}>
                    <td>{key}</td>
                    <td>{typeof value === "object" ? JSON.stringify(value) : String(value)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          ) : (
            <p>No calibration report is available yet.</p>
          )}
          <h3>Predictions</h3>
          {predictions.length === 0 && <p>No live predictions recorded.</p>}
          <ul>
            {predictions.slice(0, 20).map((item, index) => (
              <li key={String(item.id ?? index)}>
                {String(item.case_id ?? item.id)} · {String(item.value ?? item.answer ?? "")}
              </li>
            ))}
          </ul>
          <h3>Outcomes</h3>
          {outcomes.length === 0 && <p>No live outcomes recorded.</p>}
          <ul>
            {outcomes.slice(0, 20).map((item, index) => (
              <li key={String(item.id ?? index)}>
                {String(item.case_id ?? item.id)} · actual {String(item.actual ?? item.value ?? "")}
              </li>
            ))}
          </ul>
          <h3>Outcome-derived lesson previews</h3>
          {previewLessons.length === 0 && <p>No candidate lessons from live outcomes.</p>}
          <ul>
            {previewLessons.slice(0, 10).map((lesson) => (
              <li key={String(lesson.id)}>
                {String(lesson.statement ?? lesson.id)} · {String(lesson.state ?? "")}
              </li>
            ))}
          </ul>
        </>
      )}
      {mode === "backtests" && (
        <>
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void (async () => {
                try {
                  await postJSON("/api/backtests", { domain_id: domainId, as_of: asOf });
                  setNotice("Point-in-time backtest recorded.");
                  await refresh();
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                }
              })();
            }}
          >
            <label>
              Domain
              <input value={domainId} onChange={(event) => setDomainId(event.target.value)} />
            </label>
            <label>
              As of
              <input value={asOf} onChange={(event) => setAsOf(event.target.value)} placeholder="2026-01-01T00:00:00Z" />
            </label>
            <button type="submit">Run backtest</button>
          </form>
          {backtests.length === 0 && <p>No point-in-time backtests recorded.</p>}
          <table>
            <thead>
              <tr>
                <th>ID</th>
                <th>Domain</th>
                <th>As of</th>
                <th>Score</th>
              </tr>
            </thead>
            <tbody>
              {backtests.map((item) => (
                <tr key={String(item.id)}>
                  <td>{String(item.id)}</td>
                  <td>{String(item.domain_id ?? "")}</td>
                  <td>{String(item.as_of ?? "")}</td>
                  <td>{String(item.score ?? item.mae ?? "")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </>
      )}
    </section>
  );
}
