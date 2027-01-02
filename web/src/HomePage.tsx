import { useEffect, useState } from "react";
import { currentScore } from "./agents";
import { asRows, getJSON } from "./api";
import { openBuilds, plainStep } from "./builds";
import { changeTitle } from "./findings";
import { needsCount, type Needs } from "./needs";
import { countOf, isPractice, requestTitle } from "./plain";
import { starters } from "./StartPage";
import type { DomainView, ExplainView, Row, SwarmBuildView } from "./types";
import type { TabId } from "./workspaces";

type Props = {
  needs: Needs;
  loaded: boolean;
  domains: DomainView[];
  finished: number;
  canChangeMode: boolean;
  onOpenAnswer: (id: string) => void;
  onOpen: (tab: TabId) => void;
  onMode: (domainId: string, mode: "practice" | "live") => void;
  onStart: (goal: string) => void;
  onOpenBuild: (id: string) => void;
  /** Changes when new work arrives, so builds load again. */
  version: number;
};

const shown = 3;

export function HomePage({ needs, loaded, domains, finished, canChangeMode, onOpenAnswer, onOpen, onMode, onStart, onOpenBuild, version }: Props) {
  /** Undefined until they are read, and null when they could not be, so a running build or a test is never missed in silence. */
  const [allBuilds, setAllBuilds] = useState<SwarmBuildView[] | null | undefined>(undefined);
  useEffect(() => {
    let current = true;
    getJSON("/api/swarms/builds").then(
      (data) => current && setAllBuilds(asRows(data) as SwarmBuildView[]),
      () => current && setAllBuilds(null),
    );
    return () => {
      current = false;
    };
  }, [version]);
  const builds = openBuilds(allBuilds ?? []);
  const [titles, setTitles] = useState<Record<string, string>>({});
  const answers = needs.answers.slice(0, shown);
  const answerKey = answers.map((row) => String(row.id)).join("|");

  useEffect(() => {
    let current = true;
    for (const id of answerKey.split("|").filter(Boolean)) {
      void getJSON(`/api/explain/${id}`)
        .then((detail) => {
          if (current) {
            setTitles((all) => ({ ...all, [id]: requestTitle(detail as ExplainView) }));
          }
        })
        .catch(() => undefined);
    }
    return () => {
      current = false;
    };
  }, [answerKey]);

  if (!loaded || allBuilds === undefined) {
    return <p className="column">Loading…</p>;
  }

  // Whoever may change modes may also start a goal: both are for an owner.
  const problems = allBuilds === null ? [...needs.problems, "goals being built"] : needs.problems;
  const firstVisit = domains.length === 0 && canChangeMode && builds.length === 0 && needsCount(needs) === 0 && problems.length === 0;
  if (firstVisit) {
    return (
      <div className="column">
        <header className="page-heading">
          <h1>What should your agents do?</h1>
          <p>Describe a goal. The factory builds the agents, tests them, and asks you when it is unsure.</p>
        </header>
        <section aria-label="Start from an example">
          <h2 className="list-label">Start from an example</h2>
          <ul className="list">
            {starters.map((item) => (
              <HomeRow key={item.title} title={item.title} detail={item.detail} onClick={() => onStart(item.goal)} />
            ))}
          </ul>
        </section>
        <div>
          <button type="button" className="primary" onClick={() => onStart("")}>
            Describe my own goal
          </button>
        </div>
      </div>
    );
  }

  const only = domains.length === 1 ? domains[0] : null;
  const total = needsCount(needs);
  const waiting = total === 0 ? "Nothing needs you right now" : `${countOf(total, "thing needs", "things need")} you`;
  const more = needs.answersTotal - answers.length;

  return (
    <div className="column">
      <header className="page-heading">
        <h1>{only?.goal || waiting}</h1>
        {only?.goal && <p>{waiting}.</p>}
        {domains.length === 0 && !canChangeMode && <p>No goal is set up yet. Ask the person who runs Agent Factory to add one.</p>}
      </header>

      {problems.length > 0 && (
        <p role="alert" className="notice notice-warning">
          Some things could not be loaded: {problems.join(", ")}. There may be more waiting for you than is shown here.
        </p>
      )}

      {total > 0 && (
        <section aria-label="Needs you">
          <h2 className="list-label">Needs you</h2>
          <ul className="list">
            {answers.map((row) => (
              <HomeRow
                key={String(row.id)}
                title="Check an answer"
                detail={titles[String(row.id)] ?? ""}
                onClick={() => onOpenAnswer(String(row.id))}
              />
            ))}
            {more > 0 && <HomeRow title={`Check ${countOf(more, "more answer")}`} onClick={() => onOpen("needs-you")} />}
            {needs.questions.length > 0 && (
              <HomeRow
                title={`Answer ${countOf(needs.questions.length, "question")}`}
                detail={String((needs.questions[0] as Row).question ?? "")}
                onClick={() => onOpen("needs-you")}
              />
            )}
            {needs.steps.length > 0 && (
              <HomeRow
                title={`Approve ${countOf(needs.steps.length, "step")}`}
                detail="Your agents have stopped until you decide."
                onClick={() => onOpen("needs-you")}
              />
            )}
            {needs.changes.length > 0 && (
              <HomeRow
                title={`Decide on ${countOf(needs.changes.length, "change")}`}
                detail={changeTitle(needs.changes[0])}
                onClick={() => onOpen("needs-you")}
              />
            )}
            {needs.rules.length > 0 && (
              <HomeRow
                title={`Review ${countOf(needs.rules.length, "rule")}`}
                detail={String(needs.rules[0].statement ?? "")}
                onClick={() => onOpen("rules")}
              />
            )}
          </ul>
        </section>
      )}

      {builds.length > 0 && (
        <section aria-label="Being built">
          <h2 className="list-label">Being built</h2>
          <ul className="list">
            {builds.map((build) => (
              <HomeRow
                key={String(build.id)}
                title={build.goal ?? "A new goal"}
                detail={build.status === "needs_answers" ? "Stopped. The factory has a question." : plainStep(build.step)}
                onClick={() => onOpenBuild(String(build.id))}
              />
            ))}
          </ul>
        </section>
      )}

      {only && <TestCard domain={only} needs={needs} builds={allBuilds} />}

      {domains.length > 0 && (
        <section aria-label={only ? "Right now" : "Your goals"}>
          {!only && <h2 className="list-label">Your goals</h2>}
          <ul className="list">
            {domains.map((domain) => (
              <GoalRow key={String(domain.id)} domain={domain} needs={needs} builds={allBuilds} named={!only} canChangeMode={canChangeMode} onMode={onMode} />
            ))}
            <HomeRow title="Finished so far" value={countOf(finished, "request")} onClick={() => onOpen("cases")} />
          </ul>
        </section>
      )}
      {canChangeMode && (
        <div>
          <button type="button" onClick={() => onStart("")}>
            {domains.length > 0 ? "Start another goal" : "Start a goal"}
          </button>
        </div>
      )}
    </div>
  );
}

type Tested = { domain: DomainView; needs: Needs; builds: SwarmBuildView[] | null };

function testOf({ domain, needs, builds }: Tested) {
  const score = currentScore(domain, builds ?? [], needs.tests);
  const unread = score === null && (builds === null || needs.problems.includes("test results"));
  const what = score && "of" in score && score.of ? `${score.of} answered` : "test requests answered";
  const line = unread ? "Test results could not be loaded." : score ? `${score.right} of ${score.total} ${what} correctly.` : "Not tested yet.";
  return { score, unread, what, line };
}

function TestCard(props: Tested) {
  const { score, unread, what, line } = testOf(props);
  if (!score) {
    return (
      <section className="panel" aria-label="Test result">
        <p>{line}</p>
        {!unread && <p className="row-detail">We do not know yet how often your agents are right, so check their answers with care.</p>}
      </section>
    );
  }
  return (
    <section className="panel panel-result" aria-label="Test result">
      <strong className="big-number">{score.right}</strong>
      <span>
        of {score.total} {what} correctly
      </span>
    </section>
  );
}

function GoalRow({
  domain,
  needs,
  builds,
  named,
  canChangeMode,
  onMode,
}: {
  domain: DomainView;
  needs: Needs;
  builds: SwarmBuildView[] | null;
  named: boolean;
  canChangeMode: boolean;
  onMode: Props["onMode"];
}) {
  const [confirming, setConfirming] = useState(false);
  const id = String(domain.id ?? "");
  const practice = isPractice(domain);
  const name = domain.goal || id;
  const effect = practice ? "Practice only. Nothing is sent out." : "Live. Approved changes can be sent out.";
  return (
    <li>
      <div className="row">
        <span className="row-text">
          <span className="row-title">{named ? name : "Practice only"}</span>
          <span className="row-detail">{named ? `${testOf({ domain, needs, builds }).line} ${effect}` : (practice ? "On. Agents keep working, but nothing is sent out." : "Off. Approved changes can be sent out.")}</span>
        </span>
        {canChangeMode ? (
          <>
            {named && <span className="row-value">Practice only</span>}
            <button
              type="button"
              role="switch"
              className="switch"
              aria-checked={practice}
              aria-label={named ? `Practice only for ${name}` : "Practice only"}
              onClick={() => (practice ? setConfirming(true) : onMode(id, "practice"))}
            />
          </>
        ) : (
          <span className="row-value">{practice ? "On" : "Off"}</span>
        )}
      </div>
      {confirming && practice && (
        <div className="row-confirm" role="group" aria-label="Turn off practice only">
          <p>Turn this off? Changes that people approve can then be sent out for real.</p>
          <div className="actions">
            <button
              type="button"
              className="primary"
              onClick={() => {
                setConfirming(false);
                onMode(id, "live");
              }}
            >
              Yes, go live
            </button>
            <button type="button" onClick={() => setConfirming(false)}>
              Keep practicing
            </button>
          </div>
        </div>
      )}
    </li>
  );
}

function HomeRow({ title, detail, value, onClick }: { title: string; detail?: string; value?: string; onClick: () => void }) {
  return (
    <li>
      <button type="button" className="row" onClick={onClick}>
        <span className="row-text">
          <span className="row-title">{title}</span>{" "}
          {detail && <span className="row-detail">{detail}</span>}
        </span>
        {" "}
        {value && <span className="row-value">{value}</span>}
        <span className="row-arrow" aria-hidden="true" />
      </button>
    </li>
  );
}
