import { useEffect, useState } from "react";
import { getJSON, postJSON } from "./api";
import { buildResult, buildSteps, goodEnough, keptOld, keptReason, money, mostAnswers, readable, stopsWhen, type BuildRequest } from "./builds";
import { PastAnswers } from "./PastAnswers";
import type { SwarmBuildView } from "./types";

const wait = 4000;
const yourChoice = "Use your best judgment, and list it as an assumption.";

type Props = {
  id: string;
  /** Known only in the tab that started the build. */
  request: BuildRequest | undefined;
  canBuild: boolean;
  onStarted: (build: SwarmBuildView, request: BuildRequest) => void;
  onStartOver: (goal: string) => void;
  onAgents: () => void;
  /** The new goal is not in the lists that were loaded before it was built. */
  onFinished: () => void;
};

export function BuildPage({ id, request, canBuild, onStarted, onStartOver, onAgents, onFinished }: Props) {
  const [build, setBuild] = useState<SwarmBuildView | null>(null);
  const [error, setError] = useState("");

  useEffect(() => {
    let current = true;
    let timer: number | undefined;
    let seen = "";
    async function load() {
      try {
        const next = (await getJSON(`/api/swarms/builds/${encodeURIComponent(id)}`)) as SwarmBuildView;
        if (!current) {
          return;
        }
        setBuild(next);
        setError("");
        if (next.status !== "building") {
          if (seen === "building") {
            onFinished();
          }
          return;
        }
        seen = "building";
      } catch (err) {
        if (!current) {
          return;
        }
        setError(err instanceof Error ? err.message : String(err));
      }
      timer = window.setTimeout(() => void load(), wait);
    }
    void load();
    return () => {
      current = false;
      window.clearTimeout(timer);
    };
    // Only another build starts the reading again.
  }, [id]);

  const problem = error && (
    <p role="alert" className="notice notice-warning">
      The progress could not be loaded. This page keeps trying: {error}
    </p>
  );
  if (!build) {
    return <div className="column">{problem || <p>Loading…</p>}</div>;
  }

  const improving = build.kind === "improve";
  const kept = keptOld(build);
  const titles: Record<string, [string, string]> = {
    building: [improving ? "Improving your agents" : "Building your agents", "This can take several minutes. You can close this page and find it again on Home."],
    ready: kept ? ["Nothing changed", keptReason(build)] : [`${improving ? "Your agents are improved" : "Your agents are built"}${goodEnough(build) ? "" : ", but not good enough yet"}`, buildResult(build)],
    needs_answers: ["The factory has a question", "It stopped, because it cannot choose without you."],
    failed: [improving ? "Your agents were not improved" : "Your agents were not built", build.reason || "No reason was recorded."],
  };
  const [title, lead] = titles[build.status ?? ""] ?? ["Building your agents", ""];
  const steps = buildSteps(build);

  return (
    <div className="column">
      <header className="page-heading">
        <h1>{title}</h1>
        <p>{lead}</p>
      </header>
      {problem}
      <section className="panel" aria-label="Your goal">
        <p className="row-detail goal-label">Your goal</p>
        <p>{build.goal}</p>
      </section>
      {(build.unlimited_spending || (build.spending_limit ?? 0) > 0) && (
        <p className="row-detail">
          {build.unlimited_spending ? "No spending limit" : `Spending limit ${money(build.spending_limit ?? 0)}`}
          {build.cost_usd != null ? `, spent ${money(build.cost_usd)}` : ""}.
        </p>
      )}
      {(build.max_tokens ?? 0) > 0 && (
        <p className="row-detail">
          Token limit {(build.max_tokens ?? 0).toLocaleString("en-US")}
          {build.total_tokens != null ? `, used ${build.total_tokens.toLocaleString("en-US")}` : ""}.
        </p>
      )}
      {build.status === "needs_answers" && (
        <Questions key={build.id} build={build} request={request} canBuild={canBuild} onStarted={onStarted} onStartOver={onStartOver} />
      )}
      {steps.length > 0 && build.status !== "needs_answers" && (
        <ol className="list" aria-label="Progress">
          {steps.map((step) => (
            <li key={step.title} className="row" aria-current={step.state === "now" ? "step" : undefined}>
              <span className={`step-mark step-${step.state}`} aria-hidden="true" />
              <span className="row-text">
                <span className="row-title">
                  {step.title}
                  {step.state === "done" && <span className="visually-hidden">, done</span>}
                </span>{" "}
                {step.detail && <span className="row-detail">{step.detail}</span>}
              </span>
            </li>
          ))}
        </ol>
      )}
      {build.status === "ready" && !kept && (build.assumptions?.length ?? 0) > 0 && (
        <section className="panel" aria-label="What the factory assumed">
          <h2 className="field-title">What the factory assumed</h2>
          <p className="row-detail">If one is wrong, add a rule that says what is right.</p>
          <ul className="plain-points">
            {build.assumptions?.map((text) => (
              <li key={text}>{readable(text)}</li>
            ))}
          </ul>
        </section>
      )}
      {build.status === "ready" && (build.outcome_cases ?? 0) > 0 && (
        <p className="row-detail">
          {build.outcome_cases === 1 ? "1 example was" : `${build.outcome_cases} examples were`} graded by what really happened, according to{" "}
          {[...new Set(build.outcome_sources?.map((from) => from.source))].filter(Boolean).join(", ")}.
        </p>
      )}
      {build.status === "ready" && build.domain_id && (build.answer_checks?.length ?? 0) > 0 && <PastAnswers domainId={build.domain_id} canChange={canBuild} />}
      {build.status === "ready" && (
        <div className="actions">
          <button type="button" className="primary" onClick={onAgents}>
            See your agents
          </button>
        </div>
      )}
      {build.status === "failed" && canBuild && !improving && (
        <div className="actions">
          <button type="button" className="primary" onClick={() => onStartOver(build.goal ?? "")}>
            Try again
          </button>
        </div>
      )}
    </div>
  );
}

function Questions({
  build,
  request,
  canBuild,
  onStarted,
  onStartOver,
}: { build: SwarmBuildView } & Pick<Props, "request" | "canBuild" | "onStarted" | "onStartOver">) {
  const questions = build.questions ?? [];
  const improving = build.kind === "improve";
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const complete = questions.every((question) => answers[question]?.trim());

  if (!canBuild || !request) {
    return (
      <section className="panel panel-question" aria-label="Questions">
        <ul className="plain-points">
          {questions.map((question) => (
            <li key={question}>{question}</li>
          ))}
        </ul>
        <p>
          {improving
            ? "Your agents keep working as before. To answer, add a rule that says what is right."
            : canBuild
            ? "What you added was not kept after you left this page. Start again, and put the answers in your goal or your rules."
            : "Only an owner can answer, because that starts the build again."}
        </p>
        {canBuild && !improving && (
          <div className="actions">
            <button type="button" className="primary" onClick={() => onStartOver(build.goal ?? "")}>
              Start again
            </button>
          </div>
        )}
      </section>
    );
  }

  const examples = request.cases.length;
  return (
    <form
      className="panel panel-question change-form stack"
      aria-label="Questions"
      onSubmit={(event) => {
        event.preventDefault();
        if (!complete || busy) {
          return;
        }
        setBusy(true);
        setError("");
        void postJSON("/api/swarms/builds", { ...request, answers })
          .then((next) => onStarted(next as SwarmBuildView, request))
          .catch((err: unknown) => {
            setError(err instanceof Error ? err.message : String(err));
            setBusy(false);
          });
      }}
    >
      {questions.map((question) => (
        <div key={question} className="question">
          <label>
            {question}
            <textarea
              rows={2}
              value={answers[question] ?? ""}
              onChange={(event) => setAnswers((all) => ({ ...all, [question]: event.target.value }))}
            />
          </label>
          <button
            type="button"
            className="text-button"
            aria-label={`You decide: ${question}`}
            onClick={() => setAnswers((all) => ({ ...all, [question]: yourChoice }))}
          >
            You decide
          </button>
        </div>
      ))}
      <p className="row-detail">
        This starts the build and spends money with your AI provider
        {examples > 0 ? `, for up to ${mostAnswers(examples)} answers. ` : ". "}
        {stopsWhen(request.unlimited_spending ? undefined : (request.spending_limit ?? build.spending_limit ?? 25), request.max_tokens ?? build.max_tokens)}
      </p>
      {error && (
        <p role="alert" className="row-warning">
          Nothing was started: {error}
        </p>
      )}
      <div className="actions">
        <button type="submit" className="primary" disabled={!complete || busy}>
          {busy ? "Starting…" : "Answer and start building"}
        </button>
      </div>
    </form>
  );
}
