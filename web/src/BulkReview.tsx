import { useState } from "react";
import { displayValue } from "./format";
import type { BulkPreview, ReviewGroup } from "./types";

type Props = {
  groups: ReviewGroup[];
  preview: BulkPreview | null;
  onPreviewGroup: (group: ReviewGroup) => void;
  onPreviewSelected: (ids: string[]) => void;
  onDecide: (verdict: "accept" | "reject", reason: string) => void;
  itemErrors?: Record<string, string>;
  busy?: boolean;
};

export function BulkReview({ groups, preview, onPreviewGroup, onPreviewSelected, onDecide, itemErrors, busy }: Props) {
  const [selected, setSelected] = useState<Record<string, boolean>>({});
  const [reason, setReason] = useState("");
  const selectedIds = Object.entries(selected)
    .filter(([, on]) => on)
    .map(([id]) => id);

  return (
    <section aria-label="Bulk review">
      <h2>Bulk review of similar cases</h2>
      <p>Select a group or individual proposals, preview every change, then approve or reject them together.</p>
      {groups.length === 0 && <p>No similar pending cases are waiting for bulk review.</p>}
      {groups.map((group) => (
        <article className="card" key={String(group.key)}>
          <h3>
            {group.domain_id} · {group.kind || "case"} · {displayValue(group.answer)}
          </h3>
          <p>{group.count} pending proposals</p>
          <ul>
            {(group.proposal_ids ?? []).map((id) => (
              <li key={id}>
                <label className="inline">
                  <input
                    type="checkbox"
                    checked={Boolean(selected[id])}
                    onChange={(event) => setSelected((current) => ({ ...current, [id]: event.target.checked }))}
                  />
                  {id}
                </label>
              </li>
            ))}
          </ul>
          <button type="button" onClick={() => onPreviewGroup(group)}>
            Preview this group
          </button>
        </article>
      ))}
      <div className="actions">
        <button type="button" onClick={() => onPreviewSelected(selectedIds)} disabled={selectedIds.length === 0}>
          Preview selected changes
        </button>
      </div>
      {preview && (
        <div className="modal" role="dialog" aria-modal="true" aria-label="Per-change preview">
          <h3>Every proposed change in this group</h3>
          <ul>
            {(preview.items ?? []).map((item) => (
              <li key={String(item.proposal_id)}>
                <strong>{item.proposal_id}</strong> · {item.kind} {(item.members ?? []).join(", ")} · proposed{" "}
                {displayValue(item.answer)}
                {(item.pin_conflicts ?? []).length > 0 ? " · blocked by a pin" : ""}
                {itemErrors?.[String(item.proposal_id)] ? ` · ${itemErrors[String(item.proposal_id)]}` : ""}
              </li>
            ))}
          </ul>
          <label>
            Reason
            <input value={reason} onChange={(event) => setReason(event.target.value)} aria-label="Bulk decision reason" />
          </label>
          <div className="actions">
            <button type="button" className="primary" onClick={() => onDecide("accept", reason)} disabled={!reason.trim() || busy}>
              {busy ? "Working…" : "Approve previewed changes"}
            </button>
            <button type="button" className="danger" onClick={() => onDecide("reject", reason)} disabled={!reason.trim() || busy}>
              Reject previewed changes
            </button>
          </div>
        </div>
      )}
    </section>
  );
}
