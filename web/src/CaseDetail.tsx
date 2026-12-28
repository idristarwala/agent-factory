import { FormEvent, useState } from "react";
import { displayValue, evidenceLabel } from "./format";
import { ImageGallery } from "./ImageGallery";
import { LineagePanel } from "./LineagePanel";
import { SwarmPanel } from "./SwarmPanel";
import type { ImageEvidence, LineageView, Row } from "./types";

type Props = {
  detail: Row;
  onClose: () => void;
  onTurn: (message: string) => void;
  onObserve: () => void;
  onOpenCase?: (id: string) => void;
};

export function CaseDetail({ detail, onClose, onTurn, onObserve, onOpenCase }: Props) {
  const [message, setMessage] = useState("");
  const evidence = Array.isArray(detail.evidence) ? (detail.evidence as Row[]) : [];
  const messages = Array.isArray(detail.messages) ? (detail.messages as Row[]) : [];
  const traces = Array.isArray(detail.tool_traces) ? (detail.tool_traces as Row[]) : [];
  const turns = Array.isArray(detail.turns) ? (detail.turns as Row[]) : [];

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!message.trim()) {
      return;
    }
    onTurn(message.trim());
    setMessage("");
  }

  return (
    <aside className="drawer" role="dialog" aria-modal="true" aria-label="Case detail">
      <header className="card-header">
        <h2>Case {String(detail.id ?? "")}</h2>
        <button type="button" onClick={onClose}>
          Close
        </button>
      </header>
      <p>Status: {String(detail.condition ?? "")}</p>
      <p>Domain: {String(detail.domain_id ?? "")}</p>
      <ImageGallery images={detail.images as ImageEvidence[] | undefined} />
      <LineagePanel lineage={detail.lineage as LineageView | undefined} onOpenCase={onOpenCase} />
      {(detail.team_mode === "specialists" || (Array.isArray(detail.board) && detail.board.length > 0) || (Array.isArray(detail.roster) && detail.roster.length > 0)) && (
        <SwarmPanel caseId={String(detail.id ?? "")} detail={detail} />
      )}
      <section>
        <h3>Evidence</h3>
        <ul>
          {evidence.map((fact) => (
            <li key={String(fact.id ?? fact.name)} className={`evidence evidence-${String(fact.status)}`}>
              {String(fact.name)}: {evidenceLabel(fact.status)}
              {fact.status === "present" ? ` = ${displayValue(fact.value)}` : ""}
            </li>
          ))}
          {evidence.length === 0 && <li>No evidence loaded yet.</li>}
        </ul>
        <button type="button" onClick={onObserve}>
          Observe sources
        </button>
      </section>
      <section>
        <h3>Conversation</h3>
        {messages.map((item, index) => (
          <p key={index}>
            <strong>{String(item.role ?? "message")}:</strong> {String(item.content ?? "")}
          </p>
        ))}
        {turns.map((turn, index) => (
          <p key={`turn-${index}`}>{displayValue(turn)}</p>
        ))}
        <form onSubmit={submit}>
          <label>
            Next turn
            <input value={message} onChange={(event) => setMessage(event.target.value)} />
          </label>
          <button type="submit">Send turn</button>
        </form>
      </section>
      <section>
        <h3>Tool traces</h3>
        {traces.length === 0 && <p>No tool traces recorded.</p>}
        {traces.map((trace, index) => (
          <pre key={index}>{displayValue(trace)}</pre>
        ))}
      </section>
    </aside>
  );
}
