import { displayValue } from "./format";
import type { PinView } from "./types";

type Props = {
  pins: PinView[];
  onRelease: (id: string) => void;
};

export function PinsPanel({ pins, onRelease }: Props) {
  return (
    <section aria-label="Pinned decisions">
      <h2>Pinned human decisions</h2>
      <p>A pinned value stays in force until a person releases it. Later automated work cannot overwrite it.</p>
      {pins.length === 0 && <p>No decisions are pinned.</p>}
      {pins.map((pin) => (
        <article className="card" key={String(pin.id)}>
          <h3>
            {pin.domain_id} · {pin.subject_id} · {pin.field}
          </h3>
          <p>Pinned value: {displayValue(pin.value)}</p>
          {pin.reason && <p>Reason: {pin.reason}</p>}
          <p>
            Pinned by {pin.actor_id} at {pin.created_at}
          </p>
          {pin.active !== false && (
            <button type="button" onClick={() => onRelease(String(pin.id))}>
              Release pin
            </button>
          )}
        </article>
      ))}
    </section>
  );
}
