import { useEffect, useState } from "react";
import { getJSON } from "./api";
import {
  argumentWords,
  findingState,
  ideaGroup,
  ideaGroups,
  impactWords,
  isLooking,
  searchState,
  sentence,
  spent,
  stopWords,
  titleOf,
  whoDecides,
  type DataRequest,
  type Finding,
  type Idea,
  type Search,
  type Tree,
} from "./findings";
import { DataWanted, Facts, Line } from "./FindingsPage";
import { countOf } from "./plain";
import type { FindingsPlace } from "./route";

type Props = {
  search: Search;
  known: Finding[];
  requests: DataRequest[];
  canChange: boolean;
  busy: boolean;
  version: number;
  onOpen: (place: FindingsPlace) => void;
  onStop: () => void;
};

export function SearchDetail({ search, known, requests, canChange, busy, version, onOpen, onStop }: Props) {
  const id = String(search.id);
  /** Undefined until it is read, and null when it could not be. */
  const [tree, setTree] = useState<Tree | null | undefined>(undefined);
  useEffect(() => {
    let current = true;
    getJSON(`/api/investigations/${encodeURIComponent(id)}/tree`).then(
      (data) => current && setTree(data as Tree),
      () => current && setTree(null),
    );
    return () => {
      current = false;
    };
  }, [id, version]);

  const found = search.confirmed_patterns ?? search.patterns ?? [];
  const ideas = tree?.ideas ?? [];
  const spending = tree?.spending;
  const cost = spending?.cost_usd ?? search.cost_usd;

  return (
    <>
      <header className="page-heading">
        <h1>{search.question || "A search"}</h1>
        <p>
          {searchState(search)}. {!isLooking(search) && stopWords(search.stop_reason)}
        </p>
      </header>
      {search.error && (
        <p role="alert" className="notice notice-warning">
          What went wrong: {sentence(search.error)}
        </p>
      )}
      {search.warning && <p className="notice">Keep in mind: {sentence(search.warning)}</p>}

      {found.length > 0 && (
        <section aria-label="What it found">
          <h2 className="list-label">What it found</h2>
          <ul className="list">
            {found.map((item, index) => {
              const stored = known.find((row) => row.id && row.id === item.id);
              return (
                <Line
                  key={String(item.id ?? index)}
                  title={titleOf(item)}
                  detail={item.verified === false ? "An agent said this. It has not been checked." : findingState(item)}
                  value={impactWords(item.impact)}
                  onClick={stored ? () => onOpen({ section: "finding", id: String(stored.id) }) : undefined}
                />
              );
            })}
          </ul>
        </section>
      )}

      <Facts
        facts={[
          [isLooking(search) ? "Spent so far" : "Spent", `${spent(cost)}${spending?.max_cost_usd ? ` of ${spent(spending.max_cost_usd)}` : ""}`],
          ["AI tokens used", spending ? `${(spending.tokens ?? 0).toLocaleString("en-US")}${spending.max_tokens ? ` of ${spending.max_tokens.toLocaleString("en-US")}` : ""}` : ""],
          ["Comparisons made", search.hypotheses_tested ? search.hypotheses_tested.toLocaleString("en-US") : ""],
          ["Who decides", tree ? whoDecides(tree.governance_mode) : ""],
        ]}
      />

      {tree === null && (
        <p role="alert" className="notice notice-warning">
          The ideas your agents had could not be loaded.
        </p>
      )}
      {tree && ideas.length === 0 && <p className="footnote">{isLooking(search) ? "No ideas yet. They show up here as your agents work." : "No ideas were recorded for this search."}</p>}
      {ideaGroups.map(({ label }) => {
        const here = ideas.filter((idea) => ideaGroup(idea) === label && !parentOf(idea, ideas));
        return here.length === 0 ? null : (
          <section key={label} aria-label={label}>
            <h2 className="list-label">{label}</h2>
            <ul className="list">
              {here.map((idea) => (
                <IdeaRow key={idea.id} idea={idea} all={ideas} above={[]} />
              ))}
            </ul>
          </section>
        );
      })}

      <DataWanted requests={requests} />

      {canChange && isLooking(search) && (
        <div>
          <button type="button" disabled={busy} onClick={onStop}>
            Stop looking
          </button>
        </div>
      )}
    </>
  );
}

/** An idea is shown once, under the first idea it came from. One that loops back to itself stands alone. */
function parentOf(idea: Idea, all: Idea[]): Idea | undefined {
  const up = (item: Idea) => all.find((other) => other.id !== item.id && other.id === item.parent_ids?.[0]);
  const seen = new Set([idea.id]);
  for (let at = up(idea); at; at = up(at)) {
    if (seen.has(at.id)) {
      return undefined;
    }
    seen.add(at.id);
  }
  return up(idea);
}

function IdeaRow({ idea, all, above }: { idea: Idea; all: Idea[]; above: string[] }) {
  const debate = idea.debate ?? [];
  const parts = all.filter((other) => parentOf(other, all) === idea && !above.includes(String(other.id)));
  const detail = [
    above.length > 0 && ideaGroup(idea),
    idea.joined && "One cause behind several findings",
    debate.length > 0 && countOf(debate.length, "argument"),
    idea.cost_usd != null && `Cost ${spent(idea.cost_usd)}`,
    Boolean(idea.repeats) && `Came up ${countOf(idea.repeats ?? 0, "more time")}`,
  ]
    .filter(Boolean)
    .join(" · ");
  const text = (
    <span className="row-text">
      <span className="row-title">{titleOf(idea)}</span> {detail && <span className="row-detail">{detail}</span>}
    </span>
  );
  return (
    <li>
      {debate.length > 0 ? (
        <details className="idea">
          <summary className="row">
            {text}
            <span className="row-arrow" aria-hidden="true" />
          </summary>
          <ul className="debate">
            {debate.map((item, index) => (
              <li key={index}>
                <strong>{argumentWords(item)}:</strong> {sentence(item.error || item.body)}
              </li>
            ))}
          </ul>
        </details>
      ) : (
        <div className="row">{text}</div>
      )}
      {parts.length > 0 && (
        <ul className="idea-parts">
          {parts.map((part) => (
            <IdeaRow key={part.id} idea={part} all={all} above={[...above, String(idea.id)]} />
          ))}
        </ul>
      )}
    </li>
  );
}
