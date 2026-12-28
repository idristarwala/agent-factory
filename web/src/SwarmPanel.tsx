import { FormEvent, useEffect, useMemo, useState } from "react";
import { getJSON, postJSON } from "./api";
import { displayValue } from "./format";
import type { Row } from "./types";

type BoardMessage = {
  id?: string;
  seq?: number;
  author_role?: string;
  kind?: string;
  body?: string;
  mentions?: string[];
};

type RosterEntry = {
  id?: string;
  role?: string;
  model?: string;
  owns?: string[];
  must_not_touch?: string[];
  status?: string;
  parked?: boolean;
  tool_status?: string;
  token_usage?: { total_tokens?: number };
};

type TrajectoryStep = {
  seq?: number;
  kind?: string;
  actor?: string;
  label?: string;
};

type BoardView = {
  messages?: BoardMessage[];
  roster?: RosterEntry[];
  trajectory?: TrajectoryStep[];
};

type Props = {
  caseId: string;
  detail: Row;
};

const tabs = [
  { id: "board", label: "Board" },
  { id: "roster", label: "Roster" },
  { id: "graph", label: "Graph" },
] as const;

export function SwarmPanel({ caseId, detail }: Props) {
  const [tab, setTab] = useState<(typeof tabs)[number]["id"]>("board");
  const [view, setView] = useState<BoardView>({
    messages: Array.isArray(detail.board) ? (detail.board as BoardMessage[]) : [],
    roster: Array.isArray(detail.roster) ? (detail.roster as RosterEntry[]) : [],
    trajectory: Array.isArray(detail.trajectory) ? (detail.trajectory as TrajectoryStep[]) : [],
  });
  const [steer, setSteer] = useState("");
  const [replay, setReplay] = useState<number | null>(null);
  const [error, setError] = useState("");

  async function refresh() {
    const next = (await getJSON(`/api/cases/${caseId}/board`)) as BoardView;
    setView({
      messages: Array.isArray(next.messages) ? next.messages : [],
      roster: Array.isArray(next.roster) ? next.roster : [],
      trajectory: Array.isArray(next.trajectory) ? next.trajectory : [],
    });
  }

  useEffect(() => {
    void refresh().catch((err: unknown) => setError(err instanceof Error ? err.message : String(err)));
    if (typeof EventSource === "undefined") {
      return;
    }
    const source = new EventSource(`/api/cases/${caseId}/board/stream`);
    source.addEventListener("board", () => {
      void refresh().catch(() => undefined);
    });
    source.onerror = () => {
      source.close();
    };
    return () => source.close();
  }, [caseId]);

  const lastStep = Math.max((view.trajectory ?? []).length - 1, 0);
  const replayIndex = replay ?? lastStep;
  const visibleSteps = useMemo(() => (view.trajectory ?? []).slice(0, Math.max(replayIndex + 1, 1)), [replayIndex, view.trajectory]);

  async function submit(event: FormEvent) {
    event.preventDefault();
    if (!steer.trim()) {
      return;
    }
    setError("");
    try {
      await postJSON(`/api/cases/${caseId}/board`, { kind: "steer", body: steer.trim() });
      setSteer("");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <section className="swarm-panel" aria-label="Swarm Case Board">
      <h3>Swarm / Case Board</h3>
      <nav>
        {tabs.map((item) => (
          <button key={item.id} type="button" aria-pressed={tab === item.id} onClick={() => setTab(item.id)}>
            {item.label}
          </button>
        ))}
      </nav>
      {error && <p className="banner">{error}</p>}
      {tab === "board" && (
        <div>
          <ol className="board-feed">
            {(view.messages ?? []).map((msg) => (
              <li key={String(msg.id ?? msg.seq)} className={`board-kind-${String(msg.kind ?? "finding")}`}>
                <strong>
                  #{String(msg.seq ?? "")} {String(msg.author_role ?? "specialist")} · {String(msg.kind ?? "")}
                </strong>
                <p>{String(msg.body ?? "")}</p>
                <p>
                  {(msg.mentions ?? []).map((mention) => (
                    <span key={mention} className="mention-badge">
                      @{mention}
                    </span>
                  ))}
                </p>
                {msg.kind === "challenge" && <p className="banner">Verifier challenge</p>}
              </li>
            ))}
            {(view.messages ?? []).length === 0 && <li>No board messages yet.</li>}
          </ol>
          <form onSubmit={submit}>
            <label>
              Operator steer
              <input value={steer} onChange={(event) => setSteer(event.target.value)} placeholder="@matcher please re-check destination" />
            </label>
            <button type="submit">Post steer</button>
          </form>
        </div>
      )}
      {tab === "roster" && (
        <ul>
          {(view.roster ?? []).map((entry) => (
            <li key={String(entry.id ?? entry.role)}>
              <strong>{String(entry.role ?? entry.id)}</strong> · model {displayValue(entry.model)} · {entry.parked ? "parked" : String(entry.status ?? "idle")}
              <p>Owns: {displayValue(entry.owns ?? [])}</p>
              <p>Must not touch: {displayValue(entry.must_not_touch ?? [])}</p>
              <p>
                Tool status: {displayValue(entry.tool_status)} · tokens {displayValue(entry.token_usage?.total_tokens ?? 0)}
              </p>
            </li>
          ))}
          {(view.roster ?? []).length === 0 && <li>No specialists on this case yet.</li>}
        </ul>
      )}
      {tab === "graph" && (
        <div>
          <label>
            Replay step
            <input
              type="range"
              min={0}
              max={lastStep}
              value={replayIndex}
              onChange={(event) => setReplay(Number(event.target.value))}
            />
          </label>
          <ol className="trajectory">
            {visibleSteps.map((step) => (
              <li key={`${step.seq}-${step.kind}`}>
                {String(step.kind)} · {String(step.actor)} · {String(step.label)}
              </li>
            ))}
          </ol>
        </div>
      )}
    </section>
  );
}
