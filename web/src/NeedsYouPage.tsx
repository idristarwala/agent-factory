import { useEffect, useRef, useState } from "react";
import { postJSON } from "./api";
import { AnswerCheck, type AnswerResult } from "./AnswerCheck";
import { changeTitle, sentence } from "./findings";
import { Line } from "./FindingsPage";
import { needsCount, type Needs } from "./needs";
import { countOf, plainName } from "./plain";
import { ruleSource, ruleWhy } from "./rules";
import type { DomainView, Row } from "./types";
import type { TabId } from "./workspaces";

type Props = {
  needs: Needs;
  loaded: boolean;
  domains: DomainView[];
  focusId: string;
  onChanged: () => Promise<void>;
  onOpen: (tab: TabId) => void;
  onOpenDetail: (row: Row) => void;
  onOpenRule: (id: string) => void;
  onOpenChange: (id: string) => void;
};

/** Shows one answer at a time, plus any question or step the agents stopped at. */
export function NeedsYouPage({ needs, loaded, domains, focusId, onChanged, onOpen, onOpenDetail, onOpenRule, onOpenChange }: Props) {
  const [currentId, setCurrentId] = useState(focusId);
  const [skipped, setSkipped] = useState<string[]>([]);
  const [result, setResult] = useState<AnswerResult | null>(null);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const savedHeading = useRef<HTMLHeadingElement>(null);

  useEffect(() => {
    setCurrentId(focusId);
    setResult(null);
  }, [focusId]);

  // The answer on screen stays put when new work arrives.
  const current =
    needs.answers.find((row) => String(row.id) === currentId) ?? needs.answers.find((row) => !skipped.includes(String(row.id)));
  const nextId = String(current?.id ?? "");
  useEffect(() => {
    if (nextId) {
      setCurrentId(nextId);
    }
  }, [nextId]);

  useEffect(() => {
    if (result?.kind === "changed") {
      savedHeading.current?.focus();
    }
  }, [result]);

  async function send(path: string, body: unknown) {
    setError("");
    setBusy(true);
    try {
      await postJSON(path, body);
      await onChanged();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
    }
  }

  async function finish(next: AnswerResult) {
    setResult(next);
    setSkipped((all) => [...all, nextId]);
    setCurrentId("");
    await onChanged();
  }

  if (!loaded) {
    return <p className="column">Loading…</p>;
  }

  if (result?.kind === "changed") {
    return (
      <div className="column">
        <header className="page-heading">
          <h1 ref={savedHeading} tabIndex={-1}>
            {result.rule ? "Saved. Your agents will learn from this" : "Saved"}
          </h1>
          <p>The answer is now {result.answer}.</p>
        </header>
        {result.rule && (
          <section className="panel" aria-label="Suggested rule">
            <p className="panel-title">{result.rule}</p>
            <p className="row-detail">A suggested rule, from your feedback. Your agents follow it once it is approved.</p>
          </section>
        )}
        {result.ruleError && (
          <p role="alert" className="notice notice-warning">
            Your answer is saved, but your reason did not become a rule: {result.ruleError}
          </p>
        )}
        <div className="actions">
          <button type="button" className="primary" onClick={() => setResult(null)}>
            Next
          </button>
          {result.rule && (
            <button type="button" onClick={() => onOpen("rules")}>
              See all rules
            </button>
          )}
        </div>
      </div>
    );
  }

  const lost = focusId && !result && !skipped.includes(focusId) && !needs.answers.some((row) => String(row.id) === focusId);
  const nothing = needsCount(needs) === 0;
  const stops = (
    <>
      {needs.steps.map((step) => {
        const request = (step.request ?? {}) as Row;
        return (
          <section key={String(step.id)} className="panel" aria-label="Approve a step">
            <p className="row-detail">Your agents have stopped and want to use: {plainName(step.tool_name) || "a tool"}</p>
            <p className="panel-title">{String(request.reason ?? request.prompt ?? "They need a person to say yes before they go on.")}</p>
            <div className="actions">
              <button
                type="button"
                className="primary"
                disabled={busy}
                onClick={() => void send(`/api/deferred/${String(step.id)}/resolve`, { approved: true, output: { approved: true } })}
              >
                Yes, go on
              </button>
              <button
                type="button"
                disabled={busy}
                onClick={() => void send(`/api/deferred/${String(step.id)}/resolve`, { approved: false, output: { approved: false } })}
              >
                No, do not do this
              </button>
            </div>
          </section>
        );
      })}
      {needs.questions.map((question) => {
        const readings = Array.isArray(question.readings) ? (question.readings as Row[]) : [];
        return (
          <section key={String(question.id)} className="panel panel-question" aria-label="Answer a question">
            <p className="panel-title">{String(question.question ?? "Which of these did you mean?")}</p>
            <div className="actions">
              {readings.map((reading, choice) => (
                <button
                  key={choice}
                  type="button"
                  disabled={busy}
                  onClick={() => void send(`/api/questions/${String(question.id)}/answer`, { choice })}
                >
                  {String(reading.statement ?? reading.Statement ?? `Choice ${choice + 1}`)}
                </button>
              ))}
            </div>
            {readings.length === 0 && <p className="row-detail">This question has no choices to pick from. Open Rules to answer it.</p>}
          </section>
        );
      })}
      {needs.changes.length > 0 && (
        <section aria-label="Changes waiting for you">
          <h2 className="list-label">Changes waiting for you</h2>
          <ul className="list">
            {needs.changes.map((change) => (
              <Line key={change.id} title={changeTitle(change)} detail={sentence(change.reason)} onClick={() => onOpenChange(String(change.id))} />
            ))}
          </ul>
        </section>
      )}
      {needs.rules.length > 0 && (
        <section aria-label="Rules waiting for you">
          <h2 className="list-label">Rules waiting for you</h2>
          <ul className="list">
            {needs.rules.map((rule) => (
              <li key={rule.id}>
                <button type="button" className="row" onClick={() => onOpenRule(String(rule.id))}>
                  <span className="row-text">
                    <span className="row-title">{rule.statement}</span> <span className="row-detail">{[ruleSource(rule), ruleWhy(rule)].filter(Boolean).join(". ")}</span>
                  </span>
                  <span className="row-arrow" aria-hidden="true" />
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}
    </>
  );

  return (
    <div className="column">
      {result?.kind === "accepted" && (
        <p role="status" className="notice">
          Saved: {result.answer}.
        </p>
      )}
      {result?.kind === "rejected" && (
        <p role="status" className="notice">
          Saved. That answer will not be used.
        </p>
      )}
      {error && (
        <p role="alert" className="notice notice-warning">
          {error}
        </p>
      )}
      {needs.problems.length > 0 && (
        <p role="alert" className="notice notice-warning">
          Some things could not be loaded: {needs.problems.join(", ")}. There may be more waiting for you than is shown here.
        </p>
      )}
      {lost && (
        <p role="status" className="notice">
          The answer you opened is no longer waiting.
        </p>
      )}
      {!focusId && current && stops}
      {current ? (
        <AnswerCheck
          key={nextId}
          row={current}
          domains={domains}
          left={needs.answersTotal}
          onDone={finish}
          onSkip={() => {
            setResult(null);
            setSkipped((all) => [...all, nextId]);
            setCurrentId("");
          }}
          onOpenDetail={() => onOpenDetail(current)}
        />
      ) : (
        <header className="page-heading">
          <h1>{nothing ? "Nothing needs you right now" : needs.answersTotal > 0 ? "That is all for now" : "Your agents need a decision"}</h1>
          {needs.answersTotal > 0 && <p>You skipped {countOf(needs.answersTotal, "answer")}.</p>}
          <div className="actions">
            {needs.answersTotal > 0 && (
              <button type="button" className="primary" onClick={() => setSkipped([])}>
                Go back to them
              </button>
            )}
            <button type="button" onClick={() => onOpen("home")}>
              Go to Home
            </button>
          </div>
        </header>
      )}
      {(focusId || !current) && stops}
    </div>
  );
}
