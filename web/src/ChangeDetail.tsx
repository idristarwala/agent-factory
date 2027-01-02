import { useState } from "react";
import { amountOf, changeState, changeTitle, hasStarted, impactWords, isWaiting, sentence, titleOf, unitWord, type Change, type Finding } from "./findings";
import { Facts, Line, TestResult } from "./FindingsPage";
import { plainName, plainValue } from "./plain";
import type { FindingsPlace } from "./route";

type Props = {
  change: Change;
  finding: Finding | undefined;
  /** True while the goal only practices, so nothing leaves the factory. */
  practice: boolean;
  canChange: boolean;
  busy: boolean;
  onOpen: (place: FindingsPlace) => void;
  onApprove: () => void;
  onStop: (reason: string) => void;
};

/** Statuses from which the server takes back what was sent, or drops what was not. */
const stoppable = ["proposed", "waiting_for_person", "refused", "canary", "full", "complete", "undo_failed"];

export function ChangeDetail({ change, finding, practice, canChange, busy, onOpen, onApprove, onStop }: Props) {
  const [stopping, setStopping] = useState(false);
  const state = changeState(change);
  const waiting = isWaiting(change);
  // A person may try a refused change again once what stood in its way is gone.
  const refused = change.status === "refused";
  const started = hasStarted(change);
  const canary = change.groups?.canary ?? [];
  const rest = change.groups?.rest ?? [];
  const control = change.groups?.control ?? [];
  const full = (change.stages ?? []).some((stage) => stage.name === "full" && stage.started_at);
  const value = change.value;
  const measure = change.input?.measure;
  const reading = change.readings?.full?.result ? change.readings.full : change.readings?.canary;
  const over = !["proposed", "waiting_for_person", "canary", "full", "delivery_unknown"].includes(change.status ?? "");
  const kept = change.status === "complete";

  const steps = [
    { title: `Try it in ${unitWord(change, canary.length)}`, detail: canary.join(", "), done: started },
    { title: `Compare with ${unitWord(change, control.length)} that keep the old way`, detail: control.join(", "), done: full || kept || (started && waiting) },
    ...(rest.length > 0 ? [{ title: `Use it in ${unitWord(change, rest.length, true)}`, detail: "Only if it helped", done: full || kept }] : []),
    { title: "Check that nothing got worse", detail: "It is undone if something did", done: kept },
  ];
  const now = over ? -1 : steps.findIndex((step) => !step.done);

  return (
    <>
      <header className="page-heading">
        <h1>{changeTitle(change)}</h1>
        <p>
          {state.label}. {sentence(change.reason)}
        </p>
      </header>

      {(waiting || (refused && canChange)) && (
        <section className="panel panel-question" aria-label="Your decision">
          <p className="panel-title">{refused ? "Try again?" : started ? `It worked in the first ${unitWord(change, canary.length)}. Use it in the rest?` : "Should your agents try this?"}</p>
          <p className="row-detail">
            {refused && "Your limits still apply, so it can be refused again. "}
            {practice
              ? "This goal is set to practice only, so Yes sends nothing."
              : started
              ? `Yes sends the change to ${unitWord(change, rest.length, true)}. ${unitWord(change, control.length)} keep the old way, so the result can still be checked.`
              : `Yes sends the change to ${unitWord(change, canary.length)} and nowhere else. It is undone if it does not help.`}
          </p>
          {canChange ? (
            <div className="actions">
              <button type="button" className="primary" disabled={busy} onClick={onApprove}>
                {started ? "Yes, use it in the rest" : refused ? "Yes, try again" : "Yes, try it"}
              </button>
              <button type="button" disabled={busy} onClick={() => (started ? setStopping(true) : onStop("turned down by a person"))}>
                {started ? "No, undo it" : "No, do not try this"}
              </button>
            </div>
          ) : (
            <p className="row-detail">An owner has to decide this.</p>
          )}
        </section>
      )}

      <section className="score-pair" aria-label="What it should bring">
        <div className="panel">
          <strong className={`big-number big-amount tone-${value?.profit_usd == null ? "plain" : value.profit_usd < 0 ? "bad" : "good"}`}>
            {value?.profit_usd == null ? "Not known" : `${value.profit_usd < 0 ? "−" : ""}${amountOf(value.profit_usd, "USD")}`}
          </strong>
          <p>{value?.profit_usd != null && value.profit_usd < 0 ? "expected loss of profit" : "expected extra profit, before the cost"}</p>
        </div>
        <div className="panel">
          <strong className="big-number big-amount tone-plain">{amountOf(value?.cost_usd ?? 0, "USD")}</strong>
          <p>cost of making the change</p>
        </div>
      </section>
      {(value?.flags ?? []).map((flag) => (
        <p key={flag} className="footnote">
          {sentence(flag)}
        </p>
      ))}

      {canary.length > 0 && (
        <section aria-label="The plan">
          <h2 className="list-label">The plan</h2>
          <ol className="list">
            {steps.map((step, index) => (
              <li key={step.title} className="row" aria-current={index === now ? "step" : undefined}>
                <span className={`step-mark ${step.done ? "step-done" : index === now ? "step-now" : ""}`} aria-hidden="true" />
                <span className="row-text">
                  <span className="row-title">
                    {step.title}
                    {step.done && <span className="visually-hidden">, done</span>}
                  </span>{" "}
                  <span className="row-detail clamp">{step.detail}</span>
                </span>
              </li>
            ))}
          </ol>
        </section>
      )}

      {reading?.result && (
        <section className="stack" aria-label="What happened">
          <div className="section-heading">
            <h2>{over ? "What happened" : "So far"}</h2>
          </div>
          <TestResult result={reading.result} outcome={measure?.column} higherIsBetter={measure?.higher_is_better} />
        </section>
      )}

      <section aria-label="Details">
        <h2 className="list-label">Details</h2>
        <Facts
          facts={[
            ...Object.entries(change.input?.content ?? {}).map(([name, set]): [string, string] => [`New ${plainName(name).toLowerCase()}`, plainValue(set)]),
            ["Sent to", plainName(change.input?.target)],
            ["Success means", measure?.column ? `${measure.higher_is_better ? "Higher" : "Lower"} ${plainName(measure.column).toLowerCase()}` : ""],
          ]}
        />
      </section>

      {finding && (
        <section aria-label="Why">
          <h2 className="list-label">Because of</h2>
          <ul className="list">
            <Line title={titleOf(finding)} value={impactWords(finding.impact)} onClick={() => onOpen({ section: "finding", id: String(finding.id) })} />
          </ul>
        </section>
      )}

      {canChange && stoppable.includes(change.status ?? "") && ((!waiting && !refused) || stopping) && (started || change.status === "proposed") && (
        <div>
          {stopping ? (
            <section className="panel" role="group" aria-label="Undo this change">
              <p>{started ? "Undo this? Everywhere that got the change goes back to the old way." : "Drop this change? Nothing was sent yet."}</p>
              <div className="actions">
                <button type="button" autoFocus disabled={busy} onClick={() => setStopping(false)}>
                  Keep it
                </button>
                <button
                  type="button"
                  className="danger"
                  disabled={busy}
                  onClick={() => {
                    setStopping(false);
                    onStop("stopped by a person");
                  }}
                >
                  {started ? "Yes, undo it" : "Yes, drop it"}
                </button>
              </div>
            </section>
          ) : (
            <button type="button" disabled={busy} onClick={() => setStopping(true)}>
              {started ? "Undo this change" : "Drop this change"}
            </button>
          )}
        </div>
      )}
    </>
  );
}
