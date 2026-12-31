import { useEffect, useState } from "react";
import { getJSON } from "./api";
import { needsCount, type Needs } from "./needs";
import { countOf, isPractice, latestTest, requestTitle } from "./plain";
import type { DomainView, ExplainView, Row } from "./types";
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
};

const shown = 3;

export function HomePage({ needs, loaded, domains, finished, canChangeMode, onOpenAnswer, onOpen, onMode }: Props) {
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

  if (!loaded) {
    return <p className="column">Loading…</p>;
  }

  const only = domains.length === 1 ? domains[0] : null;
  const total = needsCount(needs) + needs.rules.length;
  const waiting = total === 0 ? "Nothing needs you right now" : `${countOf(total, "thing needs", "things need")} you`;
  const more = needs.answersTotal - answers.length;

  return (
    <div className="column">
      <header className="page-heading">
        <h1>{only?.goal || waiting}</h1>
        {only?.goal && <p>{waiting}.</p>}
        {domains.length === 0 && <p>No goal is set up yet. Ask the person who runs Agent Factory to add one.</p>}
      </header>

      {needs.problems.length > 0 && (
        <p role="alert" className="notice notice-warning">
          Some things could not be loaded: {needs.problems.join(", ")}. There may be more waiting for you than is shown here.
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
            {needs.rules.length > 0 && (
              <HomeRow
                title={`Review ${countOf(needs.rules.length, "suggested rule")}`}
                detail={String(needs.rules[0].statement ?? "")}
                onClick={() => onOpen("lessons")}
              />
            )}
          </ul>
        </section>
      )}

      {only && <TestCard domain={only} needs={needs} />}

      {domains.length > 0 && (
        <section aria-label={only ? "Right now" : "Your goals"}>
          {!only && <h2 className="list-label">Your goals</h2>}
          <ul className="list">
            {domains.map((domain) => (
              <GoalRow key={String(domain.id)} domain={domain} needs={needs} named={!only} canChangeMode={canChangeMode} onMode={onMode} />
            ))}
            <HomeRow title="Finished so far" value={countOf(finished, "request")} onClick={() => onOpen("cases")} />
          </ul>
        </section>
      )}
    </div>
  );
}

function testLine(domain: DomainView, needs: Needs): string {
  if (needs.problems.includes("test results")) {
    return "Test results could not be loaded.";
  }
  const test = latestTest(needs.tests, domain.id);
  return test ? `${test.right} of ${test.total} test requests answered correctly.` : "Not tested yet.";
}

function TestCard({ domain, needs }: { domain: DomainView; needs: Needs }) {
  const test = latestTest(needs.tests, domain.id);
  if (!test || needs.problems.includes("test results")) {
    return (
      <section className="panel" aria-label="Test result">
        <p>{testLine(domain, needs)}</p>
        {!test && !needs.problems.includes("test results") && (
          <p className="row-detail">We do not know yet how often your agents are right, so check their answers with care.</p>
        )}
      </section>
    );
  }
  return (
    <section className="panel panel-result" aria-label="Test result">
      <strong className="big-number">{test.right}</strong>
      <span>of {test.total} test requests answered correctly</span>
    </section>
  );
}

function GoalRow({
  domain,
  needs,
  named,
  canChangeMode,
  onMode,
}: {
  domain: DomainView;
  needs: Needs;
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
          <span className="row-detail">{named ? `${testLine(domain, needs)} ${effect}` : (practice ? "On. Agents keep working, but nothing is sent out." : "Off. Approved changes can be sent out.")}</span>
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
