import { FormEvent, useEffect, useState } from "react";
import type { DomainView, EvalRunView } from "./types";

type Props = {
  domains: DomainView[];
  runs: EvalRunView[];
  onRun: (domainId: string, casesText: string) => void;
};

export function EvalPanel({ domains, runs, onRun }: Props) {
  const [domainId, setDomainId] = useState(domains[0]?.id ?? "");
  useEffect(() => {
    if (!domainId && domains[0]?.id) {
      setDomainId(String(domains[0].id));
    }
  }, [domainId, domains]);
  const [casesText, setCasesText] = useState(
    '{"id":"sample-1","item_id":"sample-1","expected":"cannot_answer","clean_control":true,"evidence":[{"name":"title","status":"present","value":"sample","source":"feed","sensitivity":"internal"}]}',
  );

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!domainId || !casesText.trim()) {
      return;
    }
    onRun(domainId, casesText);
  }

  return (
    <section aria-label="Pre-launch evaluation">
      <h2>Pre-launch evaluation</h2>
      <p>Score a domain against labeled past cases before going live.</p>
      <p>
        <a href="/api/proveit/scorecard/report" target="_blank" rel="noreferrer">
          Open Prove It HTML scorecard
        </a>
      </p>
      <form onSubmit={submit}>
        <label>
          Domain
          <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
            {domains.map((domain) => (
              <option key={String(domain.id)} value={String(domain.id)}>
                {String(domain.id)}
              </option>
            ))}
          </select>
        </label>
        <label>
          Labeled cases JSON or JSONL
          <textarea value={casesText} onChange={(event) => setCasesText(event.target.value)} rows={6} />
        </label>
        <button type="submit">Run evaluation</button>
      </form>
      {runs.length === 0 && <p>No evaluation runs yet.</p>}
      {runs.map((run) => {
        const card = run.scorecard ?? {};
        return (
          <article className="card" key={String(run.id)}>
            <h3>Run {String(run.id)}</h3>
            <p>Domain: {String(run.domain_id)}</p>
            <p>Cases: {String(card.total_cases ?? 0)}</p>
            <p>Exact-match rate: {String(card.exact_match_rate ?? 0)}</p>
            {card.design_rate != null && <p>Design score: {String(card.design_rate)}</p>}
            {card.baseline_rate != null && <p>Same as today: {String(card.baseline_rate)}</p>}
            {card.skill != null && <p>Skill over baseline: {String(card.skill)}</p>}
            <p>Field-level accuracy: {String(card.field_level_accuracy ?? 0)}</p>
            <p>Intervention precision: {String(card.precision_intervention ?? 0)}</p>
            <p>Intervention recall: {String(card.recall_intervention ?? 0)}</p>
            <p>False-positive rate: {String(card.false_positive_rate ?? 0)}</p>
            <p>Check pass rate: {String(card.check_pass_rate ?? 0)}</p>
            <p>
              <a href={`/api/evaluations/${encodeURIComponent(String(run.id))}/report`} target="_blank" rel="noreferrer">
                Open HTML run report
              </a>
            </p>
          </article>
        );
      })}
    </section>
  );
}
