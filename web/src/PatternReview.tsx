import { useMemo, useState } from "react";
import type { Row } from "./types";

type PatternView = Row & {
  id?: string;
  domain_id?: string;
  statement?: string;
  slice?: string;
  mechanism?: string;
  status?: string;
  validation_status?: string;
  verdict?: string;
  external?: boolean;
  untrusted?: boolean;
  confidence?: number;
  raw_p?: number;
  adjusted_p?: number;
  holdout?: Row;
  event_over?: boolean;
  reason?: string;
  match?: Row;
  claimed_statistics?: Row;
  verified_statistics?: Row;
  verified?: boolean;
  supporting?: Row[];
  contradicting?: Row[];
  hypotheses?: Row[];
  monitor?: Row;
  alerts?: Row[];
  audit?: Row[];
  created_at?: string;
};

export function PatternReview({
  patterns,
  alerts,
  loading,
  error,
  canReview,
  onOpen,
  onReview,
  onAck,
  selected,
}: {
  patterns: PatternView[];
  alerts: Row[];
  loading: boolean;
  error: string;
  canReview: boolean;
  onOpen: (id: string) => void;
  onReview: (id: string, action: string, reason: string, note: string) => void;
  onAck: (id: string) => void;
  selected: PatternView | null;
}) {
  const [domain, setDomain] = useState("");
  const [status, setStatus] = useState("");
  const [query, setQuery] = useState("");
  const [reason, setReason] = useState("");
  const [note, setNote] = useState("");
  const filtered = useMemo(() => {
    return patterns.filter((item) => {
      if (domain && String(item.domain_id ?? "") !== domain) {
        return false;
      }
      if (status && String(item.status ?? item.validation_status ?? "") !== status) {
        return false;
      }
      const hay = `${item.statement ?? ""} ${item.slice ?? ""} ${item.id ?? ""}`.toLowerCase();
      return hay.includes(query.toLowerCase());
    });
  }, [patterns, domain, status, query]);

  if (loading) {
    return <p role="status">Loading discovered patterns…</p>;
  }

  return (
    <section aria-labelledby="patterns-heading">
      <h2 id="patterns-heading">Discovered patterns</h2>
      {error ? (
        <p role="alert" className="error">
          {error}
        </p>
      ) : null}
      {alerts.some((alert) => !alert.acknowledged) && (
        <p className="badge" role="status">
          Pattern alerts: {alerts.filter((alert) => !alert.acknowledged).length} unacknowledged
        </p>
      )}
      <div className="filter-bar">
        <label>
          Domain
          <input value={domain} onChange={(event) => setDomain(event.target.value)} aria-label="Filter patterns by domain" />
        </label>
        <label>
          Status
          <input value={status} onChange={(event) => setStatus(event.target.value)} aria-label="Filter patterns by status" />
        </label>
        <label>
          Search
          <input value={query} onChange={(event) => setQuery(event.target.value)} aria-label="Search patterns" />
        </label>
      </div>
      {filtered.length === 0 ? (
        <p>No discovered patterns match these filters.</p>
      ) : (
        <ul className="workbench-list">
          {filtered.map((item) => (
            <li key={String(item.id)}>
              <button type="button" onClick={() => onOpen(String(item.id))} aria-current={selected?.id === item.id}>
                {String(item.statement ?? item.id)}
              </button>
              {(item.external || item.untrusted) && <span className="badge">Externally submitted</span>}
              {item.validation_status !== "supports" && item.verdict !== "supports" && <span className="badge">Unvalidated</span>}
              {(item.verified === false || item.status === "unverified") && <span className="badge">Unverified</span>}
              {String((item.monitor as Row | undefined)?.state ?? "") === "expired" && <span className="badge">Expired</span>}
              {item.event_over && <span className="badge">Past event</span>}
            </li>
          ))}
        </ul>
      )}
      {selected && (
        <article aria-labelledby="pattern-detail-heading">
          <h3 id="pattern-detail-heading">{String(selected.statement ?? selected.id)}</h3>
          {(selected.external || selected.untrusted) && <p className="badge">Externally submitted, untrusted until validated</p>}
          {selected.validation_status !== "supports" && selected.verdict !== "supports" && <p className="badge">Unvalidated</p>}
          {(selected.verified === false || selected.status === "unverified") && <p className="badge">Unverified</p>}
          {selected.event_over && <p className="badge">Past event, already over</p>}
          {selected.reason && <p>Why: {selected.reason}</p>}
          <p>Slice: {String(selected.slice || "none")}</p>
          <p>Mechanism: {String(selected.mechanism || "not recorded")}</p>
          <p>
            Raw p {String(selected.raw_p ?? selected.verified_statistics?.raw_p ?? "n/a")} · FDR-adjusted p{" "}
            {String(selected.adjusted_p ?? selected.verified_statistics?.adjusted_p ?? "n/a")}
          </p>
          <p>Holdout: {JSON.stringify(selected.holdout ?? selected.verified_statistics?.holdout ?? {})}</p>
          <p>Matched controls: {JSON.stringify(selected.match ?? selected.verified_statistics?.match ?? {})}</p>
          <p>Claimed statistics are unverified: {JSON.stringify(selected.claimed_statistics ?? {})}</p>
          <p>
            <a href={`/api/patterns/${encodeURIComponent(String(selected.id))}/report`} target="_blank" rel="noreferrer">
              Open HTML report
            </a>
          </p>
          <h4>Supporting evidence</h4>
          {(selected.supporting ?? []).length === 0 ? <p>No supporting evidence recorded.</p> : null}
          <ul>
            {(selected.supporting ?? []).map((item, index) => (
              <li key={index}>{redactText(JSON.stringify(item))}</li>
            ))}
          </ul>
          <h4>Contradicting evidence</h4>
          <ul>
            {(selected.contradicting ?? []).map((item, index) => (
              <li key={index}>{redactText(JSON.stringify(item))}</li>
            ))}
          </ul>
          <h4>Hypotheses tried</h4>
          {(selected.hypotheses ?? []).length === 0 ? <p>No hypothesis family recorded.</p> : null}
          <ul>
            {(selected.hypotheses ?? []).map((item, index) => (
              <li key={index}>
                {String(item.statement ?? "")} · raw {String(item.raw_p ?? "")} · adjusted {String(item.adjusted_p ?? "")} ·{" "}
                {String(item.status ?? "")}
              </li>
            ))}
          </ul>
          <h4>Live monitoring</h4>
          <p>State: {String((selected.monitor as Row | undefined)?.state ?? "not monitored")}</p>
          <ul>
            {(((selected.monitor as Row | undefined)?.history as Row[]) ?? []).map((item, index) => (
              <li key={index}>
                {String(item.at ?? "")}: {String(item.state ?? "")} support {String(item.support ?? "")} effect {String(item.effect_size ?? "")}
              </li>
            ))}
          </ul>
          <h4>Audit trail</h4>
          <ol>
            {(selected.audit ?? []).map((item, index) => (
              <li key={index}>
                {String(item.created_at ?? "")} {String(item.actor_id ?? "")} {String(item.action ?? "")} {String(item.reason ?? item.note ?? "")}
              </li>
            ))}
          </ol>
          <label>
            Reason
            <input value={reason} onChange={(event) => setReason(event.target.value)} aria-label="Review reason" />
          </label>
          <label>
            Note
            <input value={note} onChange={(event) => setNote(event.target.value)} aria-label="Review note" />
          </label>
          <div>
            <button type="button" disabled={!canReview} onClick={() => onReview(String(selected.id), "approve", reason, note)}>
              Approve
            </button>
            <button type="button" disabled={!canReview} onClick={() => onReview(String(selected.id), "reject", reason || "rejected", note)}>
              Reject
            </button>
            <button type="button" disabled={!canReview} onClick={() => onReview(String(selected.id), "annotate", reason, note || "annotation")}>
              Annotate
            </button>
            <button type="button" disabled={!canReview} onClick={() => onReview(String(selected.id), "investigate", reason, note)}>
              Request investigation
            </button>
            <button type="button" disabled={!canReview} onClick={() => onReview(String(selected.id), "pause", reason, note)}>
              Pause
            </button>
            <button type="button" disabled={!canReview} onClick={() => onReview(String(selected.id), "withdraw", reason || "withdrawn", note)}>
              Withdraw
            </button>
          </div>
        </article>
      )}
      <h3>Pattern alerts</h3>
      {alerts.length === 0 ? <p>No pattern alerts.</p> : null}
      <ul>
        {alerts.map((alert) => (
          <li key={String(alert.id)}>
            {String(alert.title ?? alert.id)} — {String(alert.body ?? "")}
            {!alert.acknowledged && (
              <button type="button" onClick={() => onAck(String(alert.id))}>
                Acknowledge
              </button>
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

function redactText(value: string): string {
  return value.replace(/(token|secret|password|api[_-]?key)[^,}]*/gi, "$1 [redacted]");
}
