import { FormEvent, useEffect, useMemo, useState } from "react";
import { checkLabel, confidenceLabel, displayValue, evidenceLabel } from "./format";
import { ImageGallery } from "./ImageGallery";
import { LineagePanel } from "./LineagePanel";
import type { ExplainView, FieldDecision, FieldProposal, Proposal, Row } from "./types";
import { displayValue as displayPinValue } from "./format";
import { WebSources } from "./WebSources";

type FieldDraft = {
  verdict: "accepted" | "corrected" | "rejected";
  corrected: string;
  rationale: string;
};

type Props = {
  proposal: Row;
  detail: ExplainView | null;
  onOpen: () => void;
  onAccept: () => void;
  onReject: () => void;
  onCorrect: (answer: string, words: string) => void;
  onFieldDecide: (decisions: FieldDecision[], comment: string) => void;
  onFeedback: (words: string) => void;
  pinOnDecide?: boolean;
  onPinChange?: (pin: boolean) => void;
  onReleasePin?: (id: string) => void;
  onOpenCase?: (id: string) => void;
  busy?: boolean;
};

export function proposalFields(view: Proposal): FieldProposal[] {
  if (Array.isArray(view.fields) && view.fields.length > 0) {
    return view.fields;
  }
  if (view.answer && typeof view.answer === "object" && !Array.isArray(view.answer)) {
    return Object.entries(view.answer as Record<string, unknown>).map(([name, value]) => ({ name, value }));
  }
  return [];
}

export function ReviewCard({
  proposal,
  detail,
  onOpen,
  onAccept,
  onReject,
  onCorrect,
  onFieldDecide,
  onFeedback,
  pinOnDecide,
  onPinChange,
  onReleasePin,
  onOpenCase,
  busy,
}: Props) {
  const [correction, setCorrection] = useState("");
  const [correctionWords, setCorrectionWords] = useState("");
  const [feedback, setFeedback] = useState("");
  const [fieldComment, setFieldComment] = useState("");
  const [pin, setPin] = useState(Boolean(pinOnDecide));
  const view = detail?.proposal ?? (proposal as Proposal);
  const decided = Boolean(detail?.decision);
  const fields = proposalFields(view);
  const multi = fields.length > 0;
  const answer = displayValue(view.answer);
  const reasons = Array.isArray(view.reasons) ? view.reasons : [];
  const members = detail?.case?.members ?? [];
  const checks = detail?.checks?.length ? detail.checks : view.check_results ?? [];
  const fieldKey = fields.map((field) => String(field.name ?? "")).join("|");
  const initialDrafts = useMemo(() => {
    const next: Record<string, FieldDraft> = {};
    for (const field of fields) {
      const name = String(field.name ?? "");
      if (!name) {
        continue;
      }
      next[name] = { verdict: "accepted", corrected: displayValue(field.value), rationale: "" };
    }
    return next;
    // fieldKey captures the declared names; values are copied when the proposal identity changes.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [fieldKey, view.id]);
  const [drafts, setDrafts] = useState<Record<string, FieldDraft>>(initialDrafts);

  useEffect(() => {
    setDrafts(initialDrafts);
  }, [initialDrafts]);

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

  function submitFieldDecisions(event: FormEvent) {
    event.preventDefault();
    const decisions: FieldDecision[] = fields.map((field) => {
      const name = String(field.name ?? "");
      const draft = drafts[name] ?? { verdict: "accepted", corrected: displayValue(field.value), rationale: "" };
      const decision: FieldDecision = { field: name, verdict: draft.verdict, rationale: draft.rationale };
      if (draft.verdict === "corrected") {
        decision.corrected_value = coerceValue(draft.corrected, field.value);
      }
      return decision;
    });
    onFieldDecide(decisions, fieldComment.trim() || "Reviewed each field");
  }

  return (
    <article className="card" aria-label={multi ? "Proposed field values" : `Proposed answer ${answer}`}>
      <header className="card-header">
        <div>
          <p className="eyebrow">
            {detail?.case?.kind || "Proposed answer"} {members.length ? members.join(", ") : ""}
          </p>
          <h2>{multi ? "Proposed field values" : `Proposed answer: ${answer}`}</h2>
          <p>{confidenceLabel(view.doubt)}</p>
        </div>
        <button type="button" onClick={onOpen}>
          {detail ? "Refresh details" : "Show details"}
        </button>
      </header>
      {detail?.case?.domain_id && <p>Domain: {detail.case.domain_id}</p>}
      <ImageGallery images={detail?.images} />
      <LineagePanel lineage={detail?.lineage} onOpenCase={onOpenCase} />
      {(detail?.pins ?? []).length > 0 && (
        <section>
          <h3>Pinned values</h3>
          <ul>
            {(detail?.pins ?? []).map((pin) => (
              <li key={String(pin.id)}>
                {pin.subject_id} {pin.field}: {displayPinValue(pin.value)}
                {pin.id && onReleasePin && (
                  <button type="button" onClick={() => onReleasePin(String(pin.id))}>
                    Release pin
                  </button>
                )}
              </li>
            ))}
          </ul>
        </section>
      )}
      {(detail?.pin_conflicts ?? view.pin_conflicts ?? []).length > 0 && (
        <p role="status">This proposal is held because it would overwrite a pinned human decision.</p>
      )}
      {(view.memory_citations ?? []).length > 0 && (
        <section>
          <h3>Similar past decisions</h3>
          <ul>
            {(view.memory_citations ?? []).map((cite) => (
              <li key={String(cite.case_id)}>
                Case {String(cite.case_id)}: {String(cite.decision_summary ?? cite.verdict ?? "")} (similarity{" "}
                {String(cite.similarity ?? "")})
              </li>
            ))}
          </ul>
        </section>
      )}
      <label className="inline">
        <input
          type="checkbox"
          checked={pin}
          onChange={(event) => {
            setPin(event.target.checked);
            onPinChange?.(event.target.checked);
          }}
        />
        Pin this decision until I release it
      </label>
      {multi && (
        <section>
          <h3>Fields</h3>
          <ul className="field-list">
            {fields.map((field) => (
              <li key={String(field.name)}>
                <strong>{String(field.name)}</strong>: {displayValue(field.value)}
                {field.reason ? ` — ${field.reason}` : ""}
                {Array.isArray(field.cited_evidence) && field.cited_evidence.length > 0
                  ? ` (evidence: ${field.cited_evidence.join(", ")})`
                  : ""}
              </li>
            ))}
          </ul>
        </section>
      )}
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
      <WebSources proposal={view} />
      {detail && (
        <>
          <section>
            <h3>Checks</h3>
            <ul>
              {checks.map((check) => (
                <li key={String(check.id ?? check.check_name)} className={`check check-${String(check.finding)}`}>
                  {String(check.check_name)}: {checkLabel(check.finding)}
                  {check.detail && check.detail !== check.check_name && check.detail !== check.finding ? ` — ${check.detail}` : ""}
                </li>
              ))}
              {checks.length === 0 && <li>No checks have been recorded yet.</li>}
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
      ) : multi ? (
        <form onSubmit={submitFieldDecisions}>
          {fields.map((field) => {
            const name = String(field.name ?? "");
            const draft = drafts[name] ?? { verdict: "accepted" as const, corrected: displayValue(field.value), rationale: "" };
            return (
              <fieldset key={name} className="field-review">
                <legend>{name}</legend>
                <label>
                  Decision
                  <select
                    aria-label={`${name} decision`}
                    value={draft.verdict}
                    onChange={(e) =>
                      setDrafts((current) => ({
                        ...current,
                        [name]: { ...draft, verdict: e.target.value as FieldDraft["verdict"] },
                      }))
                    }
                  >
                    <option value="accepted">Accept</option>
                    <option value="corrected">Correct</option>
                    <option value="rejected">Reject</option>
                  </select>
                </label>
                {draft.verdict === "corrected" && (
                  <label>
                    Corrected value
                    <input
                      aria-label={`${name} corrected value`}
                      value={draft.corrected}
                      onChange={(e) => setDrafts((current) => ({ ...current, [name]: { ...draft, corrected: e.target.value } }))}
                    />
                  </label>
                )}
                <label>
                  Reason
                  <input
                    aria-label={`${name} review reason`}
                    value={draft.rationale}
                    onChange={(e) => setDrafts((current) => ({ ...current, [name]: { ...draft, rationale: e.target.value } }))}
                  />
                </label>
              </fieldset>
            );
          })}
          <label>
            Review comment
            <input value={fieldComment} onChange={(e) => setFieldComment(e.target.value)} aria-label="Review comment" />
          </label>
          <button type="submit">Submit field decisions</button>
        </form>
      ) : (
        <div className="actions">
          <button type="button" className="primary" onClick={onAccept} disabled={busy}>
            {busy ? "Working…" : "Accept this answer"}
          </button>
          <button type="button" className="danger" onClick={onReject} disabled={busy}>
            Reject this answer
          </button>
        </div>
      )}
      {!multi && (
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
      )}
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

export function coerceValue(raw: string, original: unknown): unknown {
  if (typeof original === "number") {
    const n = Number(raw);
    return Number.isFinite(n) ? n : raw;
  }
  if (typeof original === "boolean") {
    return raw === "true";
  }
  return raw;
}
