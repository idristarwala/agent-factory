import { FormEvent, useState } from "react";
import { displayValue } from "./format";
import type { DomainView, Row, ShadowRecord, ShadowSummary } from "./types";

type Props = {
  domains: DomainView[];
  records: ShadowRecord[];
  summary: ShadowSummary | null;
  onToggle: (domainId: string, mode: "live" | "practice") => void;
  onCompare: (shadowId: string, observed: unknown) => void;
};

export function PracticePanel({ domains, records, summary, onToggle, onCompare }: Props) {
  return (
    <section aria-label="Practice mode">
      <h2>Practice (shadow) mode</h2>
      <p>Practice mode runs the full proposal, check, and approval pipeline on real cases and records every change it would have sent. Nothing is delivered to an outside target until an owner switches the domain back to live.</p>
      {domains.length === 0 && <p>No domains are loaded.</p>}
      {domains.map((domain) => {
        const id = String(domain.id ?? "");
        const mode = String(domain.execution_mode || "live");
        return (
          <article className="card" key={id}>
            <h3>{id}</h3>
            <p>Execution mode: {mode === "practice" || mode === "shadow" ? "practice" : "live"}</p>
            <div className="actions">
              <button type="button" onClick={() => onToggle(id, "practice")} disabled={mode === "practice" || mode === "shadow"}>
                Switch to practice
              </button>
              <button type="button" onClick={() => onToggle(id, "live")} disabled={mode === "live" || mode === ""}>
                Switch to live
              </button>
            </div>
          </article>
        );
      })}
      {summary && (
        <article className="card">
          <h3>Shadow comparison summary</h3>
          <p>Compared: {displayValue(summary.compared)}</p>
          <p>Agreement rate: {displayValue(summary.agreement_rate)}</p>
          <p>Result: {summary.pass ? "pass" : summary.fail ? "fail" : "not enough comparisons"}</p>
        </article>
      )}
      {records.length === 0 && <p>No shadow proposals have been recorded yet.</p>}
      {records.map((record) => (
        <ShadowCard key={String(record.id)} record={record} onCompare={onCompare} />
      ))}
    </section>
  );
}

function ShadowCard({ record, onCompare }: { record: ShadowRecord; onCompare: (shadowId: string, observed: unknown) => void }) {
  const [observed, setObserved] = useState("");
  function submit(event: FormEvent) {
    event.preventDefault();
    const trimmed = observed.trim();
    if (trimmed.startsWith("{") || trimmed.startsWith("[")) {
      try {
        onCompare(String(record.id ?? ""), JSON.parse(trimmed));
        return;
      } catch {
        onCompare(String(record.id ?? ""), trimmed);
        return;
      }
    }
    onCompare(String(record.id ?? ""), trimmed);
  }
  return (
    <article className="card">
      <h3>{record.kind === "delivery" ? "Shadow delivery" : "Shadow proposal"}</h3>
      <p>Case: {displayValue(record.case_id)}</p>
      <p>Proposed: {displayValue(record.proposed_answer ?? record.payload)}</p>
      {record.payload && <p>Exact payload: {displayValue(record.payload)}</p>}
      {record.compared && (
        <>
          <p>Observed: {displayValue(record.observed_outcome)}</p>
          <p>Agreement: {record.agreement ? "pass" : "fail"}</p>
          <ul>
            {(record.field_diffs ?? []).map((diff) => (
              <li key={String(diff.field)}>
                {diff.field}: proposed {displayValue(diff.proposed)}, observed {displayValue(diff.observed)} ({diff.match ? "match" : "differs"})
              </li>
            ))}
          </ul>
        </>
      )}
      <form onSubmit={submit}>
        <label>
          Real observed outcome
          <input value={observed} onChange={(event) => setObserved(event.target.value)} />
        </label>
        <button type="submit">Compare with real outcome</button>
      </form>
    </article>
  );
}

export function asShadowRecords(rows: Row[]): ShadowRecord[] {
  return rows as ShadowRecord[];
}
