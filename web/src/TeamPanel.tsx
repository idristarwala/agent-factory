import { displayValue } from "./format";
import type { BaselineGate, DomainView, SpecialistTrace } from "./types";

type Props = {
  domains: DomainView[];
  traces: SpecialistTrace[];
  onEvaluate: (domainId: string) => void;
  onPromote: (domainId: string) => void;
  onOverride: (domainId: string, reason: string) => void;
  onDisable: (domainId: string) => void;
};

export function TeamPanel({ domains, traces, onEvaluate, onPromote, onOverride, onDisable }: Props) {
  return (
    <section aria-label="Specialist teams">
      <h2>Specialist teams</h2>
      <p>Specialist-team mode can split a case across cost-capped specialists. It stays off until a head-to-head comparison beats the single-agent baseline, unless an owner records an override.</p>
      {domains.map((domain) => {
        const id = String(domain.id ?? "");
        const gate = (domain.baseline_gate ?? null) as BaselineGate | null;
        return (
          <article className="card" key={id}>
            <h3>{id}</h3>
            <p>Team mode: {displayValue(domain.team_mode || "single")}</p>
            <p>Requested team: {displayValue(domain.requested_team_mode || "single")}</p>
            {gate && (
              <>
                <p>Baseline gate: {displayValue(gate.status)}</p>
                {gate.status === "failed" && <p>Specialist-team mode stays off until accuracy improves on the single-agent baseline.</p>}
                {gate.status === "inconclusive" && <p>The gate needs more recorded cases with confirmed answers.</p>}
                <p>Single-agent accuracy: {displayValue(gate.single_accuracy)}</p>
                <p>Specialist accuracy: {displayValue(gate.specialist_accuracy)}</p>
                <p>Accuracy change: {displayValue(gate.accuracy_delta)}</p>
                <p>Cost single / specialists: {displayValue(gate.single_cost)} / {displayValue(gate.specialist_cost)}</p>
                <p>Latency ms single / specialists: {displayValue(gate.single_latency_ms)} / {displayValue(gate.specialist_latency_ms)}</p>
              </>
            )}
            <div className="actions">
              <button type="button" onClick={() => onEvaluate(id)}>
                Run baseline gate
              </button>
              <button type="button" onClick={() => onPromote(id)}>
                Promote specialists
              </button>
              <button type="button" onClick={() => onOverride(id, "Owner override from the operator UI")}>
                Override gate
              </button>
              <button type="button" onClick={() => onDisable(id)}>
                Use single agent
              </button>
            </div>
          </article>
        );
      })}
      <h3>Specialist traces</h3>
      {traces.length === 0 && <p>No specialist-team traces have been recorded yet.</p>}
      {traces.map((trace) => (
        <article className="card" key={String(trace.id)}>
          <h3>Case {displayValue(trace.case_id)}</h3>
          <p>Spawned: {displayValue(trace.spawned)}</p>
          <p>Tokens: {displayValue(trace.total_tokens)}</p>
          <p>Cost: {displayValue(trace.total_cost)}</p>
          <p>Wall time ms: {displayValue(trace.wall_time_ms)}</p>
          {trace.budget_exhausted && <p>Budget exhausted: {displayValue(trace.exhausted_reason)}</p>}
          <p>Synthesized answer: {displayValue(trace.synthesized_answer)}</p>
          <ul>
            {(trace.runs ?? []).map((run) => (
              <li key={String(run.id)}>
                {displayValue(run.role)} — {displayValue(run.status)} — {displayValue(run.answer)}
              </li>
            ))}
          </ul>
        </article>
      ))}
    </section>
  );
}
