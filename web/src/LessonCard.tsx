import { FormEvent, useState } from "react";
import { assessmentLabel, displayValue, lessonStateLabel, scopeLines } from "./format";
import type { ActivationPreview, LessonExplain, LessonView } from "./types";

type Props = {
  lesson: LessonView;
  detail: LessonExplain | null;
  preview: ActivationPreview | null;
  busy?: boolean;
  onInspect: () => void;
  onAssess: () => void;
  onApprove: (force: boolean, overrideReason: string) => void;
  onReject: () => void;
  onPause: () => void;
  onConfirm: (statement: string, scopeText: string) => void;
  onClassify: (kind: string) => void;
};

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
  const [editStatement, setEditStatement] = useState(statement);
  const [scopeText, setScopeText] = useState(JSON.stringify(scope ?? { kind: "all" }));
  const [kind, setKind] = useState(String(lesson.kind || "judgment"));
  const [force, setForce] = useState(false);
  const [overrideReason, setOverrideReason] = useState("");

  function submitConfirm(event: FormEvent) {
    event.preventDefault();
    onConfirm(editStatement, scopeText);
  }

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
          <option value="preference">Preference</option>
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
            {shadow && (
              <>
                <li>Held-out change: {displayValue(shadow.delta)}</li>
                <li>Harm: {displayValue(shadow.harm)} (limit {displayValue(shadow.h_max)})</li>
                <li>
                  Settled decisions that would change:{" "}
                  {(shadow.changed_settled_decisions ?? []).length === 0
                    ? "none"
                    : (shadow.changed_settled_decisions ?? []).join(", ")}
                </li>
              </>
            )}
          </ul>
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
        <button type="button" className="primary" onClick={() => onApprove(force, overrideReason)} disabled={busy || (force && !overrideReason.trim())}>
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
