import { FormEvent, useState } from "react";
import { checkLabel, confidenceLabel, displayValue, evidenceLabel } from "./format";
import type { ExplainView, Proposal, Row } from "./types";

type Props = {
  proposal: Row;
  detail: ExplainView | null;
  onOpen: () => void;
  onAccept: () => void;
  onReject: () => void;
  onCorrect: (answer: string, words: string) => void;
  onFeedback: (words: string) => void;
};

export function ReviewCard({ proposal, detail, onOpen, onAccept, onReject, onCorrect, onFeedback }: Props) {
  const [correction, setCorrection] = useState("");
  const [correctionWords, setCorrectionWords] = useState("");
  const [feedback, setFeedback] = useState("");
  const view = detail?.proposal ?? (proposal as Proposal);
  const decided = Boolean(detail?.decision);
  const answer = displayValue(view.answer);
  const reasons = Array.isArray(view.reasons) ? view.reasons : [];
  const members = detail?.case?.members ?? [];

  function submitCorrection(event: FormEvent) {
    event.preventDefault();
    if (!correction.trim()) {
      return;
    }
    onCorrect(correction.trim(), correctionWords.trim() || `Corrected answer: ${correction.trim()}`);
    setCorrection("");
    setCorrectionWords("");
  }

  function submitFeedback(event: FormEvent) {
    event.preventDefault();
    if (!feedback.trim()) {
      return;
    }
    onFeedback(feedback.trim());
    setFeedback("");
  }

  return (
    <article className="card" aria-label={`Proposed answer ${answer}`}>
      <header className="card-header">
        <div>
          <p className="eyebrow">
            {detail?.case?.kind || "Proposed answer"} {members.length ? members.join(", ") : ""}
          </p>
          <h2>Proposed answer: {answer}</h2>
          <p>{confidenceLabel(view.doubt)}</p>
        </div>
        <button type="button" onClick={onOpen}>
          {detail ? "Refresh details" : "Show details"}
        </button>
      </header>
      {detail?.case?.domain_id && <p>Domain: {detail.case.domain_id}</p>}
      {reasons.length > 0 && (
        <section>
          <h3>Why this answer</h3>
          <ul>
            {reasons.map((reason) => (
              <li key={reason}>{reason}</li>
            ))}
          </ul>
        </section>
      )}
      {detail && (
        <>
          <section>
            <h3>Checks</h3>
            <ul>
              {(detail.checks ?? []).map((check) => (
                <li key={String(check.id ?? check.check_name)} className={`check check-${String(check.finding)}`}>
                  {String(check.check_name)}: {checkLabel(check.finding)}
                  {check.detail && check.detail !== check.check_name && check.detail !== check.finding ? ` — ${check.detail}` : ""}
                </li>
              ))}
              {(detail.checks ?? []).length === 0 && <li>No checks have been recorded yet.</li>}
            </ul>
          </section>
          <section>
            <h3>Evidence</h3>
            <ul>
              {(detail.evidence ?? []).map((fact) => (
                <li key={String(fact.id ?? fact.name)} className={`evidence evidence-${String(fact.status)}`}>
                  {String(fact.name)}: {evidenceLabel(fact.status)}
                  {fact.status === "present" ? ` = ${displayValue(fact.value)}` : ""}
                </li>
              ))}
              {(detail.evidence ?? []).length === 0 && <li>No evidence is attached to this proposal.</li>}
            </ul>
          </section>
        </>
      )}
      {decided ? (
        <p>This proposal already has a decision.</p>
      ) : (
        <div className="actions">
          <button type="button" onClick={onAccept}>
            Accept this answer
          </button>
          <button type="button" onClick={onReject}>
            Reject this answer
          </button>
        </div>
      )}
      <form onSubmit={submitCorrection}>
        <label>
          Corrected answer
          <input value={correction} onChange={(e) => setCorrection(e.target.value)} aria-label="Corrected answer" />
        </label>
        <label>
          Why this correction
          <input value={correctionWords} onChange={(e) => setCorrectionWords(e.target.value)} aria-label="Why this correction" />
        </label>
        <button type="submit">Submit corrected answer</button>
      </form>
      <form onSubmit={submitFeedback}>
        <label>
          Stakeholder feedback
          <textarea value={feedback} onChange={(e) => setFeedback(e.target.value)} aria-label="Stakeholder feedback" rows={3} />
        </label>
        <button type="submit">Send feedback</button>
      </form>
    </article>
  );
}
