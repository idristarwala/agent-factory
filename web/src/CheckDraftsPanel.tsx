import { useEffect, useState } from "react";
import { getJSON, postJSON } from "./api";
import type { CheckDraftView } from "./types";

export function CheckDraftsPanel() {
  const [drafts, setDrafts] = useState<CheckDraftView[]>([]);
  const [detail, setDetail] = useState<Record<string, unknown> | null>(null);
  const [backtest, setBacktest] = useState<Record<string, unknown> | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  async function refresh() {
    setError("");
    try {
      const listed = (await getJSON("/api/check-drafts")) as CheckDraftView[];
      setDrafts(Array.isArray(listed) ? listed : []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  return (
    <section aria-label="Check drafts">
      <h2>Steward check drafts</h2>
      <p>A policy actor reviews a drafted exact check and confirms it into a new configuration.</p>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}
      {drafts.length === 0 && <p>No check drafts are waiting.</p>}
      {drafts.map((draft) => (
        <article className="card" key={String(draft.id)}>
          <h3>
            {draft.domain_id} · {draft.state || "draft"}
          </h3>
          <p>Gap {draft.gap_id || "none"} · provenance {draft.provenance || "steward"}</p>
          <pre className="draft-check">{JSON.stringify(draft.check ?? {}, null, 2)}</pre>
          <div className="actions">
            <button
              type="button"
              onClick={() => {
                void (async () => {
                  try {
                    setDetail((await getJSON(`/api/check-drafts/${draft.id}`)) as Record<string, unknown>);
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Inspect draft
            </button>
            <button
              type="button"
              onClick={() => {
                void (async () => {
                  try {
                    const report = (await postJSON(`/api/check-drafts/${draft.id}/backtest`, {})) as Record<string, unknown>;
                    setBacktest(report);
                    setNotice("Check draft backtest recorded.");
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Backtest draft
            </button>
            {draft.state !== "confirmed" && (
              <button
                type="button"
                className="primary"
                onClick={() => {
                  void (async () => {
                    try {
                      await postJSON(`/api/check-drafts/${draft.id}/confirm`, {});
                      setNotice("Check draft confirmed into a new configuration.");
                      await refresh();
                    } catch (err) {
                      setError(err instanceof Error ? err.message : String(err));
                    }
                  })();
                }}
              >
                Confirm check draft
              </button>
            )}
          </div>
        </article>
      ))}
      {detail && (
        <article className="card" aria-label="Check draft detail">
          <h3>Draft record</h3>
          <pre className="draft-check">{JSON.stringify(detail, null, 2)}</pre>
        </article>
      )}
      {backtest && (
        <article className="card" aria-label="Check draft backtest">
          <h3>Backtest scorecard</h3>
          <table>
            <thead>
              <tr>
                <th>Metric</th>
                <th>Value</th>
              </tr>
            </thead>
            <tbody>
              {["precision", "recall", "false_positive_rate", "false_negative_rate", "flips", "historical_cutoff_enforced"].map((key) => (
                <tr key={key}>
                  <td>{key}</td>
                  <td>{String(backtest[key] ?? "n/a")}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </article>
      )}
    </section>
  );
}
