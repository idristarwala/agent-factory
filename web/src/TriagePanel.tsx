import { useEffect, useState } from "react";
import { asRows, getJSON } from "./api";
import type { Row } from "./types";

export function TriagePanel() {
  const [runs, setRuns] = useState<Row[]>([]);
  const [error, setError] = useState("");

  useEffect(() => {
    void (async () => {
      try {
        setRuns(asRows(await getJSON("/api/triage")));
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      }
    })();
  }, []);

  return (
    <section aria-label="Triage cascade reports">
      <h2>Triage cascade</h2>
      {error ? <p>{error}</p> : null}
      {runs.length === 0 ? <p>No triage runs yet.</p> : null}
      {runs.map((run) => {
        const stages = Array.isArray(run.stages) ? (run.stages as Row[]) : [];
        const sample = Array.isArray(run.audit_sample) ? (run.audit_sample as Row[]) : [];
        return (
          <article key={String(run.id)} className="card">
            <h3>{String(run.id)}</h3>
            <p>
              Status {String(run.status ?? "")}: in {String(run.items_in ?? 0)}, passed {String(run.items_passed ?? 0)}, discarded{" "}
              {String(run.items_discarded ?? 0)}, cost {String(run.total_cost_usd ?? 0)} vs strong-only {String(run.strong_only_cost_usd ?? 0)}
            </p>
            <ul>
              {stages.map((stage) => (
                <li key={String(stage.stage_id)}>
                  {String(stage.stage_id)} ({String(stage.kind)}): in {String(stage.in ?? 0)}, passed {String(stage.passed ?? 0)}, discarded{" "}
                  {String(stage.discarded ?? 0)}, tokens {String(stage.tokens ?? 0)}, cost {String(stage.cost_usd ?? 0)}
                </li>
              ))}
            </ul>
            <h4>Audit sample of discarded items</h4>
            <ul>
              {sample.map((item) => (
                <li key={`${String(item.stage_id)}-${String(item.item_id)}`}>
                  {String(item.stage_id)} / {String(item.item_id)} — {String(item.reason ?? "")}
                </li>
              ))}
              {sample.length === 0 ? <li>No discarded items sampled.</li> : null}
            </ul>
          </article>
        );
      })}
    </section>
  );
}
