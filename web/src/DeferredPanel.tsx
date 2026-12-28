import type { Row } from "./types";

export function DeferredPanel({
  items,
  onResolve,
}: {
  items: Row[];
  onResolve: (id: string, approved: boolean) => void;
}) {
  const pending = items.filter((item) => String(item.status ?? "pending") === "pending");
  return (
    <section aria-label="Deferred tool approvals">
      <h2>Deferred tool approvals</h2>
      {pending.length === 0 && <p>No deferred tool calls are waiting.</p>}
      {pending.map((item) => (
        <article className="card" key={String(item.id)}>
          <h3>{String(item.tool_name ?? "tool")}</h3>
          <p>Kind: {String(item.kind ?? "human_approval")}</p>
          <p>Case: {String(item.case_id ?? "")}</p>
          <p>{String((item.request as Row | undefined)?.reason ?? (item.request as Row | undefined)?.prompt ?? "A person must resume this tool call.")}</p>
          <div className="actions">
            <button type="button" className="primary" onClick={() => onResolve(String(item.id), true)}>
              Approve and resume
            </button>
            <button type="button" className="danger" onClick={() => onResolve(String(item.id), false)}>
              Reject and resume
            </button>
          </div>
        </article>
      ))}
    </section>
  );
}
