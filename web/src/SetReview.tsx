import { displayValue } from "./format";
import type { ExplainView, ProposalSetView } from "./types";

type Props = {
  sets: ProposalSetView[];
  detail: { set?: ProposalSetView; members?: ExplainView[] } | null;
  onOpen: (id: string) => void;
  onDecide: (id: string, verdict: "accept" | "reject" | "hold", version?: number) => void;
};

export function SetReview({ sets, detail, onOpen, onDecide }: Props) {
  return (
    <section aria-label="Proposal sets">
      <h2>Related records reviewed together</h2>
      <p>A proposal set is approved, rejected, or held as one unit. Every member change is shown before you decide.</p>
      {sets.length === 0 && <p>No proposal sets are waiting.</p>}
      {sets.map((set) => (
        <article className="card" key={String(set.id)}>
          <h3>{set.title || set.id}</h3>
          <p>
            {set.domain_id} · {set.state} · {set.proposal_ids?.length ?? 0} members
          </p>
          {set.hold_reason && <p>Held: {set.hold_reason}</p>}
          <button type="button" onClick={() => onOpen(String(set.id))}>
            Show every member change
          </button>
        </article>
      ))}
      {detail?.set && (
        <div className="modal" role="dialog" aria-label="Set member diffs">
          <h3>{detail.set.title || detail.set.id}</h3>
          <ul>
            {(detail.members ?? []).map((member, index) => (
              <li key={String(member.proposal?.id ?? index)}>
                {member.case?.kind} {(member.case?.members ?? []).join(", ")} · proposed {displayValue(member.proposal?.answer)}
                {(member.pin_conflicts ?? []).length > 0 ? " · pin conflict" : ""}
              </li>
            ))}
          </ul>
          {detail.set.state !== "accepted" && detail.set.state !== "rejected" && (
            <div className="actions">
              <button type="button" onClick={() => onDecide(String(detail.set?.id), "accept", detail.set?.version)}>
                Approve the whole set
              </button>
              <button type="button" onClick={() => onDecide(String(detail.set?.id), "hold", detail.set?.version)}>
                Hold the whole set
              </button>
              <button type="button" onClick={() => onDecide(String(detail.set?.id), "reject", detail.set?.version)}>
                Reject the whole set
              </button>
            </div>
          )}
        </div>
      )}
    </section>
  );
}
