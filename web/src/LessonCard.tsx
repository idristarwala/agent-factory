import { FormEvent, useMemo, useState } from "react";
import { assessmentLabel, displayValue, lessonStateLabel, scopeLines } from "./format";
import type { ActivationPreview, ChangedDecision, LessonExplain, LessonView } from "./types";

type Props = {
  lesson: LessonView;
  detail: LessonExplain | null;
  preview: ActivationPreview | null;
  busy?: boolean;
  onInspect: () => void;
  onAssess: () => void;
  onApprove: (force: boolean, overrideReason: string, acceptedCaseIds: string[]) => void;
  onReject: () => void;
  onPause: () => void;
  onConfirm: (statement: string, scopeText: string) => void;
  onClassify: (kind: string) => void;
};

function changedDecisions(preview: ActivationPreview | null): ChangedDecision[] {
  if (!preview) {
    return [];
  }
  if (preview.changed_decisions && preview.changed_decisions.length > 0) {
    return preview.changed_decisions;
  }
  return (preview.changed_settled_decisions ?? []).map((caseId) => ({ case_id: caseId }));
}

export function LessonCard({
  lesson,
  detail,
  preview,
  busy,
  onInspect,
  onAssess,
  onApprove,
  onReject,
  onPause,
  onConfirm,
  onClassify,
}: Props) {
  const statement = String(detail?.statement ?? lesson.statement ?? "No statement recorded");
  const state = detail?.state ?? lesson.display_state ?? lesson.state;
  const scope = (detail?.scope ?? lesson.scope) as Record<string, unknown> | undefined;
  const assessment = detail?.assessment ?? lesson.evidence ?? {};
  const shadow = preview ?? (detail?.activation_preview as ActivationPreview | null);
  const decisions = useMemo(() => changedDecisions(shadow), [shadow]);
  const [editStatement, setEditStatement] = useState(statement);
  const [scopeText, setScopeText] = useState(JSON.stringify(scope ?? { kind: "all" }));
  const [kind, setKind] = useState(String(lesson.kind || "judgment"));
  const [force, setForce] = useState(false);
  const [overrideReason, setOverrideReason] = useState("");
  const [accepted, setAccepted] = useState<Record<string, boolean>>({});

  function submitConfirm(event: FormEvent) {
    event.preventDefault();
    onConfirm(editStatement, scopeText);
  }

  const acceptedIds = decisions.map((item) => String(item.case_id ?? "")).filter((id) => id && accepted[id]);
  const reviewReady = Boolean(shadow) && decisions.every((item) => accepted[String(item.case_id ?? "")]);
  const approveDisabled = Boolean(busy) || (force && !overrideReason.trim()) || !reviewReady;

  return (
    <article className="card" aria-label={`Lesson ${statement}`}>
      <header className="card-header">
        <div>
          <p className="eyebrow">{lessonStateLabel(state)}</p>
          <h2>{statement}</h2>
        </div>
        <button type="button" onClick={onInspect}>
          Inspect lesson
        </button>
      </header>
      <section>
        <h3>Where it would apply</h3>
        <ul>
          {scopeLines(scope).map((line) => (
            <li key={line}>{line}</li>
          ))}
        </ul>
      </section>
      <form onSubmit={submitConfirm}>
        <label>
          Lesson statement
          <textarea value={editStatement} onChange={(event) => setEditStatement(event.target.value)} rows={3} />
        </label>
        <label>
          Scope JSON
          <textarea value={scopeText} onChange={(event) => setScopeText(event.target.value)} rows={3} />
        </label>
        <button type="submit" disabled={busy}>
          Confirm understanding
        </button>
      </form>
      <label>
        Lesson kind
        <select value={kind} onChange={(event) => setKind(event.target.value)}>
          <option value="judgment">Judgment</option>
          <option value="policy">Policy</option>
        </select>
      </label>
      <button type="button" onClick={() => onClassify(kind)} disabled={busy}>
        Classify lesson
      </button>
      {(detail || preview) && (
        <section>
          <h3>Held-out assessment and shadow gate</h3>
          <ul>
            <li>Assessment: {assessmentLabel(assessment.assessment ?? assessment.verdict ?? assessment.held_out ?? "not run yet")}</li>
            {assessment.field_harm && typeof assessment.field_harm === "object" ? (
              <li>
                Harm by field:{" "}
                {Object.entries(assessment.field_harm as Record<string, { broken?: number; fixed?: number }>)
                  .map(([field, row]) => `${field} fixed ${row.fixed ?? 0}, broken ${row.broken ?? 0}`)
                  .join("; ")}
              </li>
            ) : null}
            {shadow && (
              <>
                <li>Held-out change: {displayValue(shadow.delta)}</li>
                <li>Harm: {displayValue(shadow.harm)} (limit {displayValue(shadow.h_max)})</li>
                <li>
                  Settled decisions that would change: {decisions.length === 0 ? "none" : `${decisions.length} case${decisions.length === 1 ? "" : "s"}`}
                </li>
              </>
            )}
          </ul>
          {shadow && decisions.length > 0 && (
            <div className="changed-decisions">
              <h4>Review each changed decision</h4>
              <p>Accept a change only after you have seen the answer before and after this lesson.</p>
              <ul>
                {decisions.map((item) => {
                  const caseId = String(item.case_id ?? "");
                  return (
                    <li key={caseId} className="changed-decision">
                      <p>
                        Case {caseId}
                        {item.outcome ? ` · ${item.outcome}` : ""}
                      </p>
                      <p>Before: {displayValue(item.before)}</p>
                      <p>After: {displayValue(item.after)}</p>
                      <label className="inline">
                        <input
                          type="checkbox"
                          checked={Boolean(accepted[caseId])}
                          onChange={(event) => setAccepted((current) => ({ ...current, [caseId]: event.target.checked }))}
                        />
                        Accept this change
                      </label>
                    </li>
                  );
                })}
              </ul>
            </div>
          )}
          {!shadow && <p>Check what this would change before approving. Nothing is accepted until that list is shown.</p>}
        </section>
      )}
      <label className="inline">
        <input type="checkbox" checked={force} onChange={(event) => setForce(event.target.checked)} />
        Force activation with an owner override
      </label>
      {force && (
        <label>
          Override reason
          <input value={overrideReason} onChange={(event) => setOverrideReason(event.target.value)} />
        </label>
      )}
      <div className="actions">
        <button type="button" onClick={onAssess} disabled={busy}>
          {busy ? "Working…" : "Check what this would change"}
        </button>
        <button
          type="button"
          className="primary"
          onClick={() => onApprove(force, overrideReason, acceptedIds)}
          disabled={approveDisabled}
        >
          Approve and activate
        </button>
        <button type="button" onClick={onPause} disabled={busy}>
          Pause lesson
        </button>
        <button type="button" className="danger" onClick={onReject} disabled={busy}>
          Reject lesson
        </button>
      </div>
    </article>
  );
}
