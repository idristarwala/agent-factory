import { FormEvent, useState } from "react";
import type { DomainView, TriggerRunView, TriggerView } from "./types";

type Props = {
  domains: DomainView[];
  triggers: TriggerView[];
  runs: TriggerRunView[];
  memoryEnabled: Record<string, boolean>;
  onToggleMemory: (domainId: string, enabled: boolean) => void;
  onCreate: (domainId: string, kind: string, extra: Record<string, unknown>) => void;
};

export function TriggersPanel({ domains, triggers, runs, memoryEnabled, onToggleMemory, onCreate }: Props) {
  const [domainId, setDomainId] = useState(domains[0]?.id ?? "");
  const [kind, setKind] = useState("schedule");
  const [intervalSeconds, setIntervalSeconds] = useState("3600");
  const [secret, setSecret] = useState("");

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!domainId) {
      return;
    }
    if (kind === "schedule") {
      onCreate(domainId, kind, { interval_seconds: Number(intervalSeconds) || 3600, enabled: true });
      return;
    }
    onCreate(domainId, kind, { secret, enabled: true });
  }

  return (
    <section aria-label="Automatic triggers">
      <h2>Automatic triggers</h2>
      <p>Start cases on a schedule or from a signed webhook. Repeated idempotency keys reuse the existing case.</p>
      {domains.map((domain) => (
        <label className="inline" key={String(domain.id)}>
          <input
            type="checkbox"
            checked={Boolean(memoryEnabled[String(domain.id)])}
            onChange={(event) => onToggleMemory(String(domain.id), event.target.checked)}
          />
          Decision memory for {String(domain.id)}
        </label>
      ))}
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
          Kind
          <select value={kind} onChange={(event) => setKind(event.target.value)}>
            <option value="schedule">Schedule</option>
            <option value="webhook">Signed webhook</option>
          </select>
        </label>
        {kind === "schedule" ? (
          <label>
            Interval seconds
            <input value={intervalSeconds} onChange={(event) => setIntervalSeconds(event.target.value)} />
          </label>
        ) : (
          <label>
            Webhook secret
            <input value={secret} onChange={(event) => setSecret(event.target.value)} />
          </label>
        )}
        <button type="submit">Save trigger</button>
      </form>
      {triggers.length === 0 && <p>No triggers configured.</p>}
      {triggers.map((trigger) => (
        <article className="card" key={String(trigger.id)}>
          <h3>
            {String(trigger.kind)} {String(trigger.id)}
          </h3>
          <p>Domain: {String(trigger.domain_id)}</p>
          <p>Enabled: {trigger.enabled ? "yes" : "no"}</p>
          {trigger.kind === "webhook" && (
            <p>
              Webhook URL: /api/domains/{String(trigger.domain_id)}/triggers/webhook/{String(trigger.id)}
              {trigger.has_secret ? " (secret stored)" : ""}
            </p>
          )}
          {trigger.next_run_at && <p>Next run: {String(trigger.next_run_at)}</p>}
        </article>
      ))}
      <h3>Recent trigger runs</h3>
      {runs.length === 0 && <p>No trigger runs yet.</p>}
      {runs.map((run) => (
        <article className="card" key={String(run.id)}>
          <p>
            {String(run.trigger_id)} → {String(run.status)} {run.case_id ? `case ${String(run.case_id)}` : ""}
          </p>
          <p>Idempotency key: {String(run.idempotency_key)}</p>
        </article>
      ))}
    </section>
  );
}
