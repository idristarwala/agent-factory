import type { Row } from "./types";

type Props = {
  metrics: Row[];
  breakers: Row[];
  notifications: Row[];
  gaps: Row[];
  domains: Array<{ id?: string }>;
  onMine: (domainId: string) => void;
  onDraft: (gapId: string, kind: string) => void;
};

export function DriftPanel({ metrics, breakers, notifications, gaps, domains, onMine, onDraft }: Props) {
  const domainId = String(domains[0]?.id ?? "");
  return (
    <section aria-label="Live drift and gaps">
      <article className="card">
        <h2>Live lesson drift</h2>
        <p>Ordinary code tracks rejections, field corrections, shadow mismatches, and delivery undos after a lesson is active.</p>
        {domainId && (
          <button type="button" onClick={() => onMine(domainId)}>
            Mine failure gaps
          </button>
        )}
        {metrics.length === 0 && <p>No live drift samples yet.</p>}
        {metrics.map((row) => (
          <p key={String(row.id)}>
            {String(row.lesson_id || row.standing_permission_id)}: harm {String(row.harm)} / h_max {String(row.h_max)} across{" "}
            {String(row.samples)} samples
          </p>
        ))}
      </article>
      <article className="card">
        <h2>Circuit-breaker events</h2>
        {breakers.length === 0 && <p>No circuit-breaker pauses have fired.</p>}
        {breakers.map((row) => (
          <p key={String(row.id)}>
            {String(row.reason)} — lesson {String(row.lesson_id || "none")} harm {String(row.harm)}
          </p>
        ))}
      </article>
      <article className="card">
        <h2>Owner notifications</h2>
        {notifications.length === 0 && <p>No owner notifications.</p>}
        {notifications.map((row) => (
          <p key={String(row.id)}>
            {String(row.title)}: {String(row.body)}
          </p>
        ))}
      </article>
      <article className="card">
        <h2>Mined gaps</h2>
        {gaps.length === 0 && <p>No repeated failure gaps yet.</p>}
        {gaps.map((row) => (
          <div key={String(row.id)}>
            <p>
              {String(row.kind || "gap")}: {String(row.suspected_missing)} ({Array.isArray(row.example_case_ids) ? row.example_case_ids.length : 0}{" "}
              cases)
            </p>
            <button type="button" onClick={() => onDraft(String(row.id), "lesson")}>
              Draft lesson
            </button>
            <button type="button" onClick={() => onDraft(String(row.id), "check")}>
              Draft check
            </button>
          </div>
        ))}
      </article>
    </section>
  );
}
