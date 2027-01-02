import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { postJSON } from "./api";
import { ChangeDetail } from "./ChangeDetail";
import {
  changeState,
  changeTitle,
  findingState,
  impactRange,
  impactWords,
  isConfirmed,
  isLooking,
  loadDiscovery,
  resultRange,
  resultWords,
  searchState,
  sentence,
  titleOf,
  whereOf,
  type Change,
  type DataRequest,
  type Discovery,
  type Finding,
  type Search,
  type Test,
  type Words,
} from "./findings";
import { LookPage } from "./LookPage";
import { countOf, isPractice, plainName } from "./plain";
import type { FindingsPlace } from "./route";
import { SearchDetail } from "./SearchDetail";
import type { DomainView } from "./types";

type Props = {
  domains: DomainView[];
  place: FindingsPlace | null;
  canChange: boolean;
  /** False when the server says it has no model at all. */
  connected: boolean;
  /** Changes when new work arrives, so the lists load again. */
  version: number;
  onOpen: (place: FindingsPlace | null) => void;
  onNumbers: (findingId: string) => void;
  onChanged: () => Promise<void>;
};

const shown = 5;

export function FindingsPage({ domains, place, canChange, connected, version, onOpen, onNumbers, onChanged }: Props) {
  const [data, setData] = useState<Discovery | null>(null);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [tick, setTick] = useState(0);
  const newest = useRef(0);

  const load = useCallback(async () => {
    const turn = ++newest.current;
    const found = await loadDiscovery();
    // A slow, older answer must not replace a newer one.
    if (turn === newest.current) {
      setData(found);
    }
  }, []);

  useEffect(() => {
    void load();
  }, [load, version, tick]);

  // The last news of a search can get lost, so one that runs is also read on a timer.
  const looking = data?.searches.some(isLooking) ?? false;
  useEffect(() => {
    if (!looking) {
      return;
    }
    const timer = setInterval(() => setTick((count) => count + 1), 5000);
    return () => clearInterval(timer);
  }, [looking]);

  const placeKey = place ? `${place.section}/${place.id}` : "";
  useEffect(() => {
    setError("");
    setNotice("");
  }, [placeKey]);

  async function send(path: string, body: unknown, done: string) {
    setError("");
    setNotice("");
    setBusy(true);
    try {
      await postJSON(path, body);
      setNotice(done);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      // A refusal can still move a change, such as to waiting.
      await Promise.all([load(), onChanged()]);
      setBusy(false);
    }
  }

  if (!data) {
    return <p className="column">Loading…</p>;
  }

  const messages = (
    <>
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      {error && (
        <p role="alert" className="notice notice-warning">
          This did not work: {error}
        </p>
      )}
      {data.problems.length > 0 && (
        <div role="alert" className="notice notice-warning">
          Some things could not be loaded: {data.problems.join(", ")}. There may be more than is shown here.{" "}
          <button type="button" className="text-button" onClick={() => void load()}>
            Try again
          </button>
        </div>
      )}
    </>
  );

  if (place) {
    const finding = findingOf(place.id, data.findings);
    const search = data.searches.find((item) => item.id === place.id);
    const test = data.tests.find((item) => item.id === place.id);
    const change = data.changes.find((item) => item.id === place.id);
    let page: ReactNode = null;
    if (place.section === "new") {
      page = canChange ? (
        <LookPage domains={domains} connected={connected} onStarted={(id) => onOpen({ section: "search", id })} />
      ) : (
        <p>Only an owner can start a search, because it spends money.</p>
      );
    } else if (place.section === "finding" && finding) {
      page = <FindingDetail key={finding.id} finding={finding} data={data} onOpen={onOpen} onNumbers={onNumbers} />;
    } else if (place.section === "search" && search) {
      page = (
        <SearchDetail
          key={search.id}
          search={search}
          known={data.findings}
          requests={data.requests.filter((item) => item.investigation_id === search.id)}
          canChange={canChange}
          busy={busy}
          version={version + tick}
          onOpen={onOpen}
          onStop={() => void send(`/api/investigations/${encodeURIComponent(place.id)}/cancel`, {}, "The search is stopping. What it found so far stays here.")}
        />
      );
    } else if (place.section === "test" && test) {
      page = <TestDetail key={test.id} test={test} onOpen={onOpen} findings={data.findings} />;
    } else if (place.section === "change" && change) {
      page = (
        <ChangeDetail
          key={change.id}
          change={change}
          finding={findingOf(change.finding_id, data.findings)}
          practice={isPractice(domains.find((domain) => domain.id === change.domain_id) ?? {})}
          canChange={canChange}
          busy={busy}
          onOpen={onOpen}
          onApprove={() => void send(`/api/rollouts/${encodeURIComponent(place.id)}/start`, {}, "Saved. See below for where the change stands now.")}
          onStop={(reason) => void send(`/api/rollouts/${encodeURIComponent(place.id)}/stop`, { reason }, "Saved. See below for where the change stands now.")}
        />
      );
    }
    return (
      <div className="column">
        <button type="button" className="text-button back" aria-label="Back to Findings" onClick={() => onOpen(null)}>
          Findings
        </button>
        {messages}
        {page ??
          (data.problems.length === 0 && (
            <header className="page-heading">
              <h1>This is no longer here</h1>
            </header>
          ))}
      </div>
    );
  }

  const confirmed = data.findings.filter(isConfirmed);
  const others = data.findings.filter((item) => !isConfirmed(item));
  const empty = [data.findings, data.searches, data.tests, data.changes, data.requests].every((list) => list.length === 0) && data.problems.length === 0;
  // With several goals, each line says which one it belongs to.
  const goal = (id: string | undefined) => (domains.length > 1 ? (domains.find((domain) => domain.id === id)?.goal ?? id ?? "") : "");
  const line = (...parts: string[]) => parts.filter(Boolean).join(" · ");
  const look = canChange && (
    <div>
      <button type="button" className="primary" onClick={() => onOpen({ section: "new", id: "" })}>
        Look for problems
      </button>
    </div>
  );

  return (
    <div className="column">
      <header className="page-heading">
        <h1>Findings</h1>
        <p>What your agents found in your data, what it is worth, and what they are doing about it.</p>
      </header>
      {messages}
      {empty ? (
        <>
          <section className="panel" aria-label="How this works">
            <p>Nothing has been looked into yet.</p>
            <ul className="plain-points">
              <li>Ask a question about your data, such as “Where are we losing money?”</li>
              <li>Your agents search for problems and check each one on data they had not seen.</li>
              <li>They work out what each problem costs, and try a fix in a few places before it goes everywhere.</li>
            </ul>
          </section>
          {look || <p className="row-detail">An owner can start the first search.</p>}
        </>
      ) : (
        <>
          {look}
          <Section label="Changes" items={data.changes}>
            {(item: Change) => (
              <Line key={item.id} title={changeTitle(item)} detail={goal(item.domain_id)} value={changeState(item)} onClick={() => onOpen({ section: "change", id: String(item.id) })} />
            )}
          </Section>
          <Section label="Found, most important first" items={confirmed} none="Nothing is confirmed yet.">
            {(item: Finding) => (
              <Line
                key={item.id}
                title={titleOf(item)}
                detail={line(goal(item.domain_id), findingState(item))}
                value={impactWords(item.impact)}
                onClick={() => onOpen({ section: "finding", id: String(item.id) })}
              />
            )}
          </Section>
          <Section label="Searches" items={data.searches}>
            {(item: Search) => (
              <Line
                key={item.id}
                title={item.question || "A search"}
                detail={goal(item.domain_id)}
                value={{ label: searchState(item), tone: isLooking(item) ? "good" : "plain" }}
                onClick={() => onOpen({ section: "search", id: String(item.id) })}
              />
            )}
          </Section>
          <Section label="Tests" items={data.tests}>
            {(item: Test) => (
              <Line
                key={item.id}
                title={resultWords(item.readout, item.spec?.outcome, item.higher_is_better).label}
                detail={line(goal(item.domain_id), item.verified ? "Clear result" : "Not clear enough to count")}
                onClick={() => onOpen({ section: "test", id: String(item.id) })}
              />
            )}
          </Section>
          <DataWanted requests={data.requests} />
          {others.length > 0 && (
            <details className="more">
              <summary>{countOf(others.length, "idea")} that did not hold up or is not confirmed</summary>
              <ul className="list field-gap">
                {others.map((item) => (
                  <Line key={item.id} title={titleOf(item)} detail={line(goal(item.domain_id), findingState(item))} onClick={() => onOpen({ section: "finding", id: String(item.id) })} />
                ))}
              </ul>
            </details>
          )}
        </>
      )}
    </div>
  );
}

/** A finding can be known by its own id, by the one it was submitted under, or by
 * the id of the pattern it was before somebody proposed a change for it. */
export function findingOf(id: string | undefined, findings: Finding[]): Finding | undefined {
  return id ? findings.find((item) => item.id === id || item.finding_id === id || item.id === `fnd_${id}`) : undefined;
}

function Section<T>({ label, items, none, children }: { label: string; items: T[]; none?: string; children: (item: T) => ReactNode }) {
  const [all, setAll] = useState(false);
  if (items.length === 0 && !none) {
    return null;
  }
  return (
    <section aria-label={label}>
      <h2 className="list-label">{label}</h2>
      {items.length === 0 ? (
        <p className="panel">{none}</p>
      ) : (
        <ul className="list">{(all ? items : items.slice(0, shown)).map(children)}</ul>
      )}
      {items.length > shown && !all && (
        <button type="button" className="text-button show-all" onClick={() => setAll(true)}>
          Show all {items.length}
        </button>
      )}
    </section>
  );
}

export function Line({ title, detail, value, onClick }: { title: string; detail?: string; value?: Words; onClick?: () => void }) {
  const inside = (
    <>
      <span className="row-text">
        <span className="row-title">{title}</span> {detail && <span className="row-detail">{detail}</span>}
      </span>{" "}
      {value && <span className={`row-value row-result tone-${value.tone}`}>{value.label}</span>}
      {onClick && <span className="row-arrow" aria-hidden="true" />}
    </>
  );
  return (
    <li>
      {onClick ? (
        <button type="button" className="row" onClick={onClick}>
          {inside}
        </button>
      ) : (
        <div className="row">{inside}</div>
      )}
    </li>
  );
}

export function Facts({ facts }: { facts: [string, string][] }) {
  return (
    <dl className="list facts">
      {facts
        .filter(([, value]) => value)
        .map(([name, value]) => (
          <div key={name} className="row">
            <dt className="row-title">{name}</dt>
            <dd className="row-value">{value}</dd>
          </div>
        ))}
    </dl>
  );
}

export function DataWanted({ requests }: { requests: DataRequest[] }) {
  if (requests.length === 0) {
    return null;
  }
  return (
    <section aria-label="Data that would help">
      <h2 className="list-label">Data that would help</h2>
      <ul className="list">
        {requests.map((item) => (
          <Line key={item.id} title={sentence(item.needed)} detail={[item.hypothesis && `To settle: ${sentence(item.hypothesis)}`, sentence(item.decides)].filter(Boolean).join(" ")} />
        ))}
      </ul>
    </section>
  );
}

function FindingDetail({ finding, data, onOpen, onNumbers }: { finding: Finding; data: Discovery; onOpen: Props["onOpen"]; onNumbers: Props["onNumbers"] }) {
  const worth = impactWords(finding.impact);
  const ids = [finding.id, finding.finding_id, finding.id?.replace(/^fnd_/, "")].filter(Boolean);
  const changes = data.changes.filter((item) => ids.includes(item.finding_id));
  const tests = data.tests.filter((item) => ids.includes(item.finding_id));
  const search = data.searches.find((item) => item.id === finding.investigation_id);
  const missing = finding.impact?.missing ?? [];
  return (
    <>
      <header className="page-heading">
        <h1>{titleOf(finding)}</h1>
        <p>{findingState(finding)}.</p>
      </header>
      <section className="panel" aria-label="What it is worth">
        <p className={`panel-title tone-${worth.tone}`}>{worth.label}</p>
        {finding.impact?.amount ? (
          <p className="row-detail">{impactRange(finding.impact)} This is the change in profit in the data that was looked at.</p>
        ) : (
          <p className="row-detail">
            {missing.length > 0
              ? `To work it out, your agents need: ${missing.map((item) => plainName(item).toLowerCase()).join(", ")}.`
              : sentence(finding.impact?.reason?.replace(/^impact unknown: /, "")) || "Your agents could not put a number on it."}
          </p>
        )}
        {finding.impact?.unprofitable_lift && <p className="row-warning">Sales went up here, but profit went down.</p>}
      </section>
      <Facts
        facts={[
          ["Where", sentence(whereOf(finding.scope)).replace(/\.$/, "")],
          ["What changed", plainName(finding.measure)],
          ["Since", finding.onset?.slice(0, 10) ?? ""],
          ["How it was checked", sentence(finding.reason)],
          ["Where it came from", finding.untrusted ? "Sent in from outside the factory" : ""],
        ]}
      />
      {(changes.length > 0 || tests.length > 0) && (
        <section aria-label="What was done about it">
          <h2 className="list-label">What was done about it</h2>
          <ul className="list">
            {changes.map((item) => (
              <Line key={item.id} title={changeTitle(item)} value={changeState(item)} onClick={() => onOpen({ section: "change", id: String(item.id) })} />
            ))}
            {tests.map((item) => (
              <Line key={item.id} title={resultWords(item.readout, item.spec?.outcome, item.higher_is_better).label} detail="Measured in a test" onClick={() => onOpen({ section: "test", id: String(item.id) })} />
            ))}
          </ul>
        </section>
      )}
      {search && (
        <section aria-label="Where it was found">
          <h2 className="list-label">Found while looking into</h2>
          <ul className="list">
            <Line title={search.question || "A search"} onClick={() => onOpen({ section: "search", id: String(search.id) })} />
          </ul>
        </section>
      )}
      <div>
        <button type="button" onClick={() => onNumbers(String(finding.id))}>
          See all the numbers
        </button>
      </div>
    </>
  );
}

const kinds: Record<string, string> = {
  matched_pairs: "Similar places were paired. One of each pair got the change.",
  geo_split: "Some regions got the change and others did not.",
  switchback: "The change was switched on and off over time.",
};

/** With and without the change, side by side, then how sure the result is. */
export function TestResult({ result, outcome, higherIsBetter }: { result: Test["readout"]; outcome?: string; higherIsBetter?: boolean }) {
  const words = resultWords(result, outcome, higherIsBetter);
  const number = (value: number | undefined) => (value == null ? "?" : new Intl.NumberFormat("en-US", { maximumSignificantDigits: 4 }).format(value));
  const what = plainName(outcome).toLowerCase() || "result";
  return (
    <>
      <section className="score-pair" aria-label="With and without the change">
        <div className="panel">
          <strong className="big-number big-amount tone-plain">{number(result?.counterfactual)}</strong>
          <p>average {what} expected without the change</p>
        </div>
        <div className="panel">
          <strong className={`big-number big-amount tone-${words.tone}`}>{number(result?.treated_during)}</strong>
          <p>average {what} with the change</p>
        </div>
      </section>
      <p className="footnote">{[`${words.label}.`, resultRange(result)].filter(Boolean).join(" ")}</p>
    </>
  );
}

function TestDetail({ test, findings, onOpen }: { test: Test; findings: Finding[]; onOpen: Props["onOpen"] }) {
  const words = resultWords(test.readout, test.spec?.outcome, test.higher_is_better);
  const finding = findingOf(test.finding_id, findings);
  const result = test.readout;
  return (
    <>
      <header className="page-heading">
        <h1>{words.label}</h1>
        <p>{test.verified ? "The result is clear enough to count." : `This does not count as proof. ${sentence(test.reason)}`}</p>
      </header>
      <TestResult result={result} outcome={test.spec?.outcome} higherIsBetter={test.higher_is_better} />
      <Facts
        facts={[
          ["How it was tested", kinds[test.spec?.kind ?? ""] ?? plainName(test.spec?.kind)],
          ["Had the change", result?.treated_units ? String(result.treated_units) : ""],
          ["Did not have it", result?.control_units ? String(result.control_units) : ""],
          ["When", result?.start && result.end ? `${result.start} to ${result.end}` : ""],
        ]}
      />
      {finding && (
        <section aria-label="What it was about">
          <h2 className="list-label">Tested because of</h2>
          <ul className="list">
            <Line title={titleOf(finding)} onClick={() => onOpen({ section: "finding", id: String(finding.id) })} />
          </ul>
        </section>
      )}
    </>
  );
}
