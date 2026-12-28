import { useState } from "react";
import type { Row } from "./types";

export function ConflictsPanel({
  conflicts,
  onSettle,
}: {
  conflicts: Row[];
  onSettle: (id: string, winner: string, reason: string) => void;
}) {
  return (
    <section aria-label="Lesson conflicts">
      <h2>Lesson conflicts</h2>
      {conflicts.length === 0 && <p>No lesson conflicts are waiting.</p>}
      {conflicts.map((conflict) => (
        <ConflictCard key={String(conflict.id ?? conflict.winner ?? Math.random())} conflict={conflict} onSettle={onSettle} />
      ))}
    </section>
  );
}

function ConflictCard({
  conflict,
  onSettle,
}: {
  conflict: Row;
  onSettle: (id: string, winner: string, reason: string) => void;
}) {
  const [winner, setWinner] = useState(String(conflict.winner ?? ""));
  const [reason, setReason] = useState("");
  const id = String(conflict.id ?? "");
  return (
    <article className="card">
      <h3>Conflict {id || "unnumbered"}</h3>
      <p>{String(conflict.rule ?? conflict.reason ?? "People must settle this conflict.")}</p>
      <p>Status: {String(conflict.status ?? (conflict.ask_people ? "needs a person" : "recorded"))}</p>
      <label>
        Winning lesson id
        <input value={winner} onChange={(event) => setWinner(event.target.value)} />
      </label>
      <label>
        Reason
        <input value={reason} onChange={(event) => setReason(event.target.value)} />
      </label>
      <button type="button" className="primary" disabled={!winner.trim() || !id} onClick={() => onSettle(id, winner.trim(), reason.trim() || "settled in review")}>
        Settle conflict
      </button>
    </article>
  );
}
