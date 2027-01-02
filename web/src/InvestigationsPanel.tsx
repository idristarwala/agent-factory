import { useEffect, useState } from "react";
import { asRows, getJSON } from "./api";
import { findingsPath, navigateTo } from "./route";
import type { Row } from "./types";

export function InvestigationsPanel() {
  const [runs, setRuns] = useState<Row[]>([]);
  const [selected, setSelected] = useState("");
  const [detail, setDetail] = useState<Row | null>(null);
  const [findings, setFindings] = useState<Row[]>([]);
  const [hypotheses, setHypotheses] = useState<Row[]>([]);
  const [rounds, setRounds] = useState<Row[]>([]);
  const [error, setError] = useState("");

  async function refresh() {
    setError("");
    try {
      setRuns(asRows(await getJSON("/api/investigations")));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function inspect(id: string) {
    setSelected(id);
    setError("");
    try {
      setDetail((await getJSON(`/api/investigations/${id}`)) as Row);
      setFindings(asRows(await getJSON(`/api/investigations/${id}/findings`)));
      setHypotheses(asRows(await getJSON(`/api/investigations/${id}/hypotheses`)));
      setRounds(asRows(await getJSON(`/api/investigations/${id}/rounds`)));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  return (
    <section aria-label="Dataset investigations">
      <h2>Dataset investigations</h2>
      <p>Inspect hypothesis ledgers, blackboard findings, iterative rounds, critic wakes, and the cost guard.</p>
      {error && <p role="alert">{error}</p>}
      {runs.length === 0 && <p>No investigations have been recorded.</p>}
      {runs.map((run) => (
        <article className="card" key={String(run.id)}>
          <h3>
            {String(run.id)} · {String(run.status ?? "unknown")}
          </h3>
          <p>{String(run.question ?? "")}</p>
          <button type="button" onClick={() => void inspect(String(run.id))}>
            Inspect investigation
          </button>{" "}
          <button type="button" onClick={() => navigateTo(findingsPath({ section: "search", id: String(run.id) }))}>
            Open in Findings
          </button>
        </article>
      ))}
      {detail && (
        <article className="card" aria-label="Investigation detail">
          <h3>Run {selected}</h3>
          <p>
            Status {String(detail.status ?? "")} · budget {String(detail.budget_usd ?? detail.cost_usd ?? "n/a")} · critic{" "}
            {String(detail.critic_wakes ?? detail.critic ?? "idle")}
          </p>
          <h4>Hypothesis ledger</h4>
          {hypotheses.length === 0 && <p>No hypotheses recorded.</p>}
          <ul>
            {hypotheses.map((item, index) => (
              <li key={String(item.id ?? index)}>
                {String(item.statement ?? item.hypothesis ?? item.id)} · {String(item.status ?? item.verdict ?? "")}
              </li>
            ))}
          </ul>
          <h4>Patterns</h4>
          {asRows(detail.patterns).length === 0 && <p>{detail.no_pattern ? "No pattern found." : "No patterns recorded."}</p>}
          <ul>
            {asRows(detail.patterns).map((item, index) => (
              <li key={String(item.id ?? index)}>
                {String(item.statement ?? item.id ?? "finding")}
                {(item.verified === false || item.status === "unverified") && <span className="badge">Unverified</span>}
              </li>
            ))}
          </ul>
          <h4>Blackboard findings</h4>
          {findings.length === 0 && <p>No findings recorded.</p>}
          <ul>
            {findings.map((item, index) => (
              <li key={String(item.id ?? index)}>
                {String(item.slice ?? item.summary ?? item.id)} · {String(item.execution_status ?? item.status ?? "")}
              </li>
            ))}
          </ul>
          <h4>Rounds</h4>
          {rounds.length === 0 && <p>No rounds recorded.</p>}
          <ul>
            {rounds.map((item, index) => (
              <li key={String(item.id ?? index)}>
                Round {String(item.round ?? index + 1)} · {String(item.status ?? "")}
              </li>
            ))}
          </ul>
        </article>
      )}
    </section>
  );
}
