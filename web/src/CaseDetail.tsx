import { FormEvent, useEffect, useState } from "react";
import { getJSON, postJSON } from "./api";
import { DeferredPanel } from "./DeferredPanel";
import { displayValue, evidenceLabel } from "./format";
import { ImageGallery } from "./ImageGallery";
import { LineagePanel } from "./LineagePanel";
import { QuestionsPanel } from "./QuestionsPanel";
import { subscribeStream, type StreamEvent } from "./streams";
import { IntakePanel } from "./IntakePanel";
import { SwarmPanel } from "./SwarmPanel";
import type { ImageEvidence, LineageView, Row } from "./types";

type Props = {
  detail: Row;
  onClose: () => void;
  onTurn: (message: string) => void;
  onObserve: () => void;
  onOpenCase?: (id: string) => void;
  questions?: Row[];
  onAnswerQuestion?: (id: string, choice: number) => void;
};

export function CaseDetail({ detail, onClose, onTurn, onObserve, onOpenCase, questions = [], onAnswerQuestion }: Props) {
  const [message, setMessage] = useState("");
  const [live, setLive] = useState<StreamEvent[]>([]);
  const [deferred, setDeferred] = useState<Row[]>(detail.deferred ? [detail.deferred as Row] : []);
  const evidence = Array.isArray(detail.evidence) ? (detail.evidence as Row[]) : [];
  const messages = Array.isArray(detail.messages) ? (detail.messages as Row[]) : [];
  const traces = Array.isArray(detail.tool_traces) ? (detail.tool_traces as Row[]) : [];
  const turns = Array.isArray(detail.turns) ? (detail.turns as Row[]) : [];
  const caseId = String(detail.id ?? "");

  useEffect(() => {
    if (!caseId) {
      return;
    }
    return subscribeStream(`/api/v1/streams/cases/${caseId}`, (events) => {
      setLive((current) => [...current, ...events]);
    });
  }, [caseId]);

  useEffect(() => {
    if (!caseId) {
      return;
    }
    void (async () => {
      try {
        const rows = (await getJSON(`/api/deferred?case_id=${encodeURIComponent(caseId)}`)) as Row[];
        if (Array.isArray(rows)) {
          setDeferred(rows);
        }
      } catch {
        // Case detail still works without the deferred queue.
      }
    })();
  }, [caseId, live.length]);

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!message.trim()) {
      return;
    }
    onTurn(message.trim());
    setMessage("");
  }

  return (
    <aside className="drawer split-detail" role="dialog" aria-modal="true" aria-label="Case detail">
      <header className="card-header">
        <h2>Case {caseId}</h2>
        <button type="button" onClick={onClose}>
          Close
        </button>
      </header>
      <p>Status: {String(detail.condition ?? "")}</p>
      <p>Domain: {String(detail.domain_id ?? "")}</p>
      {detail.intake ? <IntakePanel intake={detail.intake as Row} /> : null}
      {Array.isArray(detail.critic_reviews) && (detail.critic_reviews as Row[]).length > 0 ? (
        <section aria-label="Fresh-context critic reviews">
          <h3>Critic reviews</h3>
          <ul>
            {(detail.critic_reviews as Row[]).map((review) => (
              <li key={String(review.id)}>
                {String(review.trigger ?? "review")}: {String(review.decision ?? "")}
                {review.standing_objection ? " — standing objection" : ""}
              </li>
            ))}
          </ul>
        </section>
      ) : null}
      {detail.done_evaluation ? (
        <section aria-label="Done-criteria checks">
          <h3>Done criteria</h3>
          <p>
            {String((detail.done_evaluation as Row).status ?? "")}
            {(detail.done_evaluation as Row).unchecked ? " (unchecked)" : ""}
          </p>
          <ul>
            {(Array.isArray((detail.done_evaluation as Row).results) ? ((detail.done_evaluation as Row).results as Row[]) : []).map((result) => (
              <li key={String(result.check_id)}>
                {String(result.check_id)}: {result.passed ? "pass" : "fail"} — expected {String(result.expected ?? "")}, observed {String(result.observed ?? "")}
              </li>
            ))}
          </ul>
        </section>
      ) : detail.done_unchecked ? (
        <p>Done criteria: unchecked</p>
      ) : null}
      <p>
        Deep link: <a href={`/cases/${encodeURIComponent(caseId)}`}>{`/cases/${caseId}`}</a>
      </p>
      {detail.trace_id ? (
        <p>
          Trace: <code>{String(detail.trace_id)}</code>
          {detail.trace_url ? (
            <>
              {" "}
              <a href={String(detail.trace_url)} target="_blank" rel="noreferrer">
                Open trace
              </a>
            </>
          ) : null}
        </p>
      ) : null}
      <ImageGallery images={detail.images as ImageEvidence[] | undefined} />
      <LineagePanel lineage={detail.lineage as LineageView | undefined} onOpenCase={onOpenCase} />
      {(detail.team_mode === "specialists" || (Array.isArray(detail.board) && detail.board.length > 0) || (Array.isArray(detail.roster) && detail.roster.length > 0)) && (
        <SwarmPanel caseId={caseId} detail={detail} />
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
      {onAnswerQuestion && <QuestionsPanel questions={questions.filter((item) => String(item.case_id ?? caseId) === caseId || !item.case_id)} onAnswer={onAnswerQuestion} />}
      <DeferredPanel
        items={deferred}
        onResolve={(id, approved) => {
          void (async () => {
            await postJSON(`/api/deferred/${id}/resolve`, { approved, output: { approved } });
            const rows = (await getJSON(`/api/deferred?case_id=${encodeURIComponent(caseId)}`)) as Row[];
            setDeferred(Array.isArray(rows) ? rows : []);
          })();
        }}
      />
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
      <section aria-label="MCP tool-trace timeline">
        <h3>Tool-trace timeline</h3>
        {traces.length === 0 && live.length === 0 && <p>No tool traces recorded.</p>}
        <ol className="trace-timeline">
          {traces.map((trace, index) => (
            <li key={`trace-${index}`}>
              <strong>{String(trace.tool_name ?? trace.name ?? "tool")}</strong>
              <pre>{displayValue(trace)}</pre>
            </li>
          ))}
          {live.map((event, index) => (
            <li key={`live-${index}`}>
              <strong>{String(event.kind ?? "event")}</strong>
              <pre>{displayValue(event)}</pre>
            </li>
          ))}
        </ol>
      </section>
    </aside>
  );
}
