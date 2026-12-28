import { assessmentLabel, displayValue, lessonStateLabel, scopeLines } from "./format";
import type { ActivationPreview, LessonExplain, LessonView } from "./types";

type Props = {
  lesson: LessonView;
  detail: LessonExplain | null;
  preview: ActivationPreview | null;
  onInspect: () => void;
  onAssess: () => void;
  onApprove: () => void;
  onReject: () => void;
};

export function LessonCard({ lesson, detail, preview, onInspect, onAssess, onApprove, onReject }: Props) {
  const statement = String(detail?.statement ?? lesson.statement ?? "No statement recorded");
  const state = detail?.state ?? lesson.display_state ?? lesson.state;
  const scope = (detail?.scope ?? lesson.scope) as Record<string, unknown> | undefined;
  const assessment = detail?.assessment ?? lesson.evidence ?? {};
  const shadow = preview ?? (detail?.activation_preview as ActivationPreview | null);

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
      <div className="actions">
        <button type="button" onClick={onAssess}>
          Check what this would change
        </button>
        <button type="button" onClick={onApprove}>
          Approve and activate
        </button>
        <button type="button" onClick={onReject}>
          Reject lesson
        </button>
      </div>
    </article>
  );
}
