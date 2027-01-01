import { useState, type ChangeEvent } from "react";
import { postJSON } from "./api";
import { NoLimitSwitch } from "./Spending";
import { exampleNote, money, mostAnswers, parseSpendingLimit, parseTokenLimit, scaledBuildTokens, stopsWhen, type BuildRequest } from "./builds";
import { columnsOf, isLabeled, likelyAnswer, readExamples, withAnswer } from "./examples";
import { countOf, plainName, plainValue } from "./plain";
import type { Row, SwarmBuildView } from "./types";

/** The server refuses a bigger request. */
const largest = 2 * 1024 * 1024;

export const starters = [
  { title: "Sort incoming requests", detail: "Send each one to the right team.", goal: "Send every incoming request to the right team." },
  { title: "Check documents", detail: "Find what is missing or does not match.", goal: "Check each document and say what is missing or does not match." },
  { title: "Match records", detail: "Find entries that are the same thing.", goal: "Decide whether two records describe the same thing." },
];

type Props = {
  first: string;
  /** False when the server says it has no model at all. */
  connected: boolean;
  /** Factory default used when the spending-limit field is left empty. */
  defaultLimit: number;
  /** Factory default used when the token-limit field is left empty. */
  defaultTokens: number;
  onStarted: (build: SwarmBuildView, request: BuildRequest) => void;
};

export function StartPage({ first, connected, defaultLimit, defaultTokens, onStarted }: Props) {
  const [goal, setGoal] = useState(first);
  const [rows, setRows] = useState<Row[]>([]);
  const [fileName, setFileName] = useState("");
  const [fileError, setFileError] = useState("");
  const [column, setColumn] = useState("");
  const [rules, setRules] = useState("");
  const [limitText, setLimitText] = useState("");
  const [tokenText, setTokenText] = useState("");
  const [asking, setAsking] = useState(false);
  const [unlimited, setUnlimited] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const labeled = rows.length > 0 && rows.every(isLabeled);
  const columns = labeled ? [] : columnsOf(rows);
  const examples = labeled ? rows : column ? withAnswer(rows, column) : [];
  const skipped = column ? rows.length - examples.length : 0;
  const known = rules.split("\n").map((line) => line.trim()).filter(Boolean);
  const parsedLimit = unlimited ? {} : parseSpendingLimit(limitText);
  const parsedTokens = parseTokenLimit(tokenText);
  const chosenLimit = parsedLimit.value ?? defaultLimit;
  const chosenTokens = parsedTokens.value ?? scaledBuildTokens(defaultTokens, chosenLimit, defaultLimit);
  const ready = goal.trim() !== "" && (rows.length === 0 || examples.length > 0) && !parsedLimit.error && !parsedTokens.error;

  async function choose(event: ChangeEvent<HTMLInputElement>) {
    const file = event.target.files?.[0];
    // Lets the person choose the same file again after correcting it.
    event.target.value = "";
    if (!file) {
      return;
    }
    setFileError("");
    try {
      if (file.size > largest) {
        throw new Error("This file is too big. Use one smaller than 2 MB, such as a few hundred examples.");
      }
      const found = readExamples(file.name, await file.text());
      setRows(found);
      setFileName(file.name);
      setColumn(found.every(isLabeled) ? "" : likelyAnswer(columnsOf(found)));
    } catch (err) {
      setRows([]);
      setFileName("");
      setColumn("");
      setFileError(err instanceof Error ? err.message : String(err));
    }
  }

  async function start() {
    const request: BuildRequest = { goal: goal.trim(), cases: examples, answer_column: column, rules: known, ...(asking && { governance_mode: "human_governed" }), ...(unlimited && { unlimited_spending: true }) };
    if (parsedLimit.value != null) {
      request.spending_limit = parsedLimit.value;
    }
    if (parsedTokens.value != null) {
      request.max_tokens = parsedTokens.value;
    }
    setError("");
    setBusy(true);
    try {
      if (new Blob([JSON.stringify(request)]).size > largest) {
        throw new Error("These examples are too big to send. Use fewer of them.");
      }
      onStarted((await postJSON("/api/swarms/builds", request)) as SwarmBuildView, request);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setConfirming(false);
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="column">
      <header className="page-heading">
        <h1>What do you want done?</h1>
        <p>Say it the way you would to a new colleague.</p>
      </header>
      {!connected && (
        <p role="alert" className="notice notice-warning">
          No AI model is connected, so the factory cannot build agents yet. Ask the person who runs Agent Factory to connect one.
        </p>
      )}
      {error && (
        <p role="alert" className="notice notice-warning">
          Nothing was started: {error}
        </p>
      )}
      <form
        className="change-form stack"
        onSubmit={(event) => {
          event.preventDefault();
          if (ready) {
            setConfirming(true);
          }
        }}
      >
        {/* While the person confirms, what they confirm must not change. */}
        <fieldset className="plain-set stack" disabled={confirming || busy}>
          <label>
            Your goal
            <textarea rows={3} value={goal} onChange={(event) => setGoal(event.target.value)} />
          </label>
          <section className="panel" aria-label="Past examples">
            <h2 className="field-title">Past examples</h2>
            <p className="row-detail">Requests you already have the right answer to, in a CSV or JSON file. {exampleNote(examples.length)}</p>
            {fileError && (
              <p role="alert" className="row-warning">
                {fileError}
              </p>
            )}
            {rows.length > 0 && (
              <>
                <p className="field-gap">
                  <strong>{countOf(examples.length, "example")}</strong> from {fileName}
                  {skipped > 0 && `. ${countOf(skipped, "row has", "rows have")} no answer and will be left out`}.
                </p>
                {columns.length > 0 && (
                  <label className="field-gap">
                    Which column has the right answer?
                    <select value={column} onChange={(event) => setColumn(event.target.value)}>
                      <option value="">Choose a column</option>
                      {columns.map((name) => (
                        <option key={name} value={name}>
                          {plainName(name)}
                        </option>
                      ))}
                    </select>
                  </label>
                )}
                {column && examples[0] && <p className="row-detail">The first one is answered “{plainValue(examples[0][column])}”.</p>}
              </>
            )}
            <div className="actions">
              <label className="file-button">
                {rows.length > 0 ? "Choose another file" : "Choose a file"}
                <input type="file" className="visually-hidden" accept=".csv,.json,.jsonl" onChange={(event) => void choose(event)} />
              </label>
              {rows.length > 0 && (
                <button
                  type="button"
                  className="text-button"
                  onClick={() => {
                    setRows([]);
                    setFileName("");
                    setColumn("");
                  }}
                >
                  Remove
                </button>
              )}
            </div>
          </section>
          <label>
            Rules you already know
            <textarea rows={3} value={rules} onChange={(event) => setRules(event.target.value)} />
            <span className="row-detail">Optional. Write one on each line, such as “Refunds over $200 go to a manager”.</span>
          </label>
          {!unlimited && (
            <label>
              Spending limit
              <input
                type="number"
                min="0.01"
                step="any"
                inputMode="decimal"
                value={limitText}
                onChange={(event) => setLimitText(event.target.value)}
                placeholder={String(defaultLimit)}
              />
              <span className="row-detail">
                Optional. USD this build and the new agents may spend. Leave it empty to use {money(defaultLimit)}.
              </span>
            </label>
          )}
          {parsedLimit.error && (
            <p role="alert" className="row-warning">
              {parsedLimit.error}
            </p>
          )}
          <NoLimitSwitch on={unlimited} onChange={setUnlimited} detail="When this is on, no amount of money stops the build or your agents. You still see what they spent." />
          <label>
            Token limit
            <input
              type="number"
              min="1"
              step="1"
              inputMode="numeric"
              value={tokenText}
              onChange={(event) => setTokenText(event.target.value)}
              placeholder={String(chosenTokens)}
            />
            <span className="row-detail">
              Optional. Tokens this build may use. Leave it empty to use {chosenTokens.toLocaleString("en-US")}. {!unlimited && "The spending limit still stops the build when the money is gone."}
            </span>
          </label>
          {parsedTokens.error && (
            <p role="alert" className="row-warning">
              {parsedTokens.error}
            </p>
          )}
          <div className="row panel">
            <span className="row-text" id="ask-first">
              <span className="row-title">Ask me before changing answers or rules</span>
              <span className="row-detail">When this is off, your agents correct past answers that the evidence contradicts and approve the rules they find. You can undo each one.</span>
            </span>
            <button type="button" role="switch" className="switch" aria-checked={asking} aria-labelledby="ask-first" onClick={() => setAsking(!asking)} />
          </div>
          {!confirming && (
            <div className="actions">
              <button type="submit" className="primary" disabled={!ready}>
                Build my agents
              </button>
            </div>
          )}
        </fieldset>
      </form>
      {confirming && (
        <Confirm examples={examples.length} limit={unlimited ? undefined : chosenLimit} tokens={chosenTokens} busy={busy} onStart={() => void start()} onCancel={() => setConfirming(false)} />
      )}
    </div>
  );
}

function Confirm({
  examples,
  limit,
  tokens,
  busy,
  onStart,
  onCancel,
}: { examples: number; limit: number | undefined; tokens: number; busy: boolean; onStart: () => void; onCancel: () => void }) {
  return (
    <section className="panel panel-question" aria-label="Before it starts">
      <h2 className="field-title">This spends money</h2>
      <ul className="plain-points">
        <li>Your AI provider charges for every answer the factory tries.</li>
        <li>
          {examples > 0
            ? `With ${countOf(examples, "example")}, it can try up to ${mostAnswers(examples)} answers, and a group of agents uses several calls for each. More examples cost more.`
            : "Without examples it only designs the agents, so it costs little."}
        </li>
        <li>{stopsWhen(limit, tokens)}</li>
        <li>Your goal{examples > 0 ? ", rules and examples are" : " and rules are"} sent to the AI model you connected.</li>
        <li>Nothing your agents decide is sent out. They start in practice only.</li>
      </ul>
      <div className="actions">
        {/* The safe choice takes the focus, so a second Enter does not spend anything. */}
        <button type="button" autoFocus disabled={busy} onClick={onCancel}>
          Not yet
        </button>
        <button type="button" className="primary" disabled={busy} onClick={onStart}>
          {busy ? "Starting…" : "Yes, start building"}
        </button>
      </div>
    </section>
  );
}
