import { useState, type ChangeEvent } from "react";
import { postJSON } from "./api";
import { money, parseSpendingLimit } from "./builds";
import { columnsOf, readExamples } from "./examples";
import type { Search } from "./findings";
import { countOf } from "./plain";
import type { DomainView, Row } from "./types";

/** The server refuses a bigger request. */
const largest = 2 * 1024 * 1024;
const usualLimit = 5;
const longestMinutes = 30;

type Table = { name: string; file: string; rows: Row[] };

/** Asks a question about one or more files and starts a search for the answer. */
export function LookPage({ domains, connected, onStarted }: { domains: DomainView[]; connected: boolean; onStarted: (id: string) => void }) {
  const [domainId, setDomainId] = useState(String(domains[0]?.id ?? ""));
  const [question, setQuestion] = useState("");
  const [tables, setTables] = useState<Table[]>([]);
  const [fileError, setFileError] = useState("");
  const [limitText, setLimitText] = useState("");
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const limit = parseSpendingLimit(limitText);
  const most = limit.value ?? usualLimit;
  const ready = connected && domainId !== "" && question.trim() !== "" && tables.length > 0 && !limit.error;

  async function choose(event: ChangeEvent<HTMLInputElement>) {
    const files = [...(event.target.files ?? [])];
    // Lets the person choose the same file again after correcting it.
    event.target.value = "";
    setFileError("");
    const next = [...tables];
    for (const file of files) {
      try {
        if (file.size > largest) {
          throw new Error("It is too big. Use one smaller than 2 MB.");
        }
        const rows = readExamples(file.name, await file.text());
        const name = file.name.replace(/\.[^.]+$/, "").toLowerCase().replace(/[^a-z0-9]+/g, "_").replace(/^_+|_+$/g, "") || "data";
        const at = next.findIndex((table) => table.name === name);
        next.splice(at < 0 ? next.length : at, 1, { name, file: file.name, rows });
      } catch (err) {
        setFileError(`${file.name} was not added. ${err instanceof Error ? err.message : String(err)}`);
      }
    }
    setTables(next);
  }

  async function start() {
    setError("");
    setBusy(true);
    try {
      const request = {
        domain_id: domainId,
        question: question.trim(),
        tables: Object.fromEntries(tables.map((table) => [table.name, table.rows])),
        // The person has just read and confirmed the question here.
        intake: false,
        swarm: true,
        max_cost_usd: most,
        max_wall_ms: longestMinutes * 60 * 1000,
      };
      if (new Blob([JSON.stringify(request)]).size > largest) {
        throw new Error("These files are too big to send together. Use fewer rows.");
      }
      onStarted(String(((await postJSON("/api/investigations", request)) as Search).id));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      setConfirming(false);
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <header className="page-heading">
        <h1>What should your agents look into?</h1>
        <p>Ask the way you would ask a colleague. You do not need to say where to look.</p>
      </header>
      {domains.length === 0 && <p className="notice">Start a goal first. A search belongs to one of your goals.</p>}
      {!connected && (
        <p role="alert" className="notice notice-warning">
          No AI model is connected, so your agents cannot look yet. Ask the person who runs Agent Factory to connect one.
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
          {domains.length > 1 && (
            <label>
              For which goal?
              <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
                {domains.map((domain) => (
                  <option key={String(domain.id)} value={String(domain.id)}>
                    {domain.goal || String(domain.id)}
                  </option>
                ))}
              </select>
            </label>
          )}
          <label>
            Your question
            <textarea rows={3} value={question} placeholder="Where are we losing money, and why?" onChange={(event) => setQuestion(event.target.value)} />
          </label>
          <section className="panel" aria-label="Your data">
            <h2 className="field-title">Your data</h2>
            <p className="row-detail">One or more CSV or JSON files, such as sales, stores and prices. Add prices and costs if you can, so your agents can say what each problem costs.</p>
            {fileError && (
              <p role="alert" className="row-warning">
                {fileError}
              </p>
            )}
            {tables.length > 0 && (
              <ul className="plain-points">
                {tables.map((table) => (
                  <li key={table.name}>
                    <strong>{table.file}</strong>, {countOf(table.rows.length, "row")} and {countOf(columnsOf(table.rows).length, "column")}
                    <button type="button" className="text-button" aria-label={`Remove ${table.file}`} onClick={() => setTables(tables.filter((item) => item !== table))}>
                      Remove
                    </button>
                  </li>
                ))}
              </ul>
            )}
            <div className="actions">
              <label className="file-button">
                {tables.length > 0 ? "Add another file" : "Choose files"}
                <input type="file" multiple className="visually-hidden" accept=".csv,.json,.jsonl" onChange={(event) => void choose(event)} />
              </label>
            </div>
          </section>
          <label>
            Spending limit
            <input type="number" min="0.01" step="any" inputMode="decimal" value={limitText} placeholder={String(usualLimit)} onChange={(event) => setLimitText(event.target.value)} />
            <span className="row-detail">Optional. USD this search may spend. Leave it empty to use {money(usualLimit)}.</span>
          </label>
          {limit.error && (
            <p role="alert" className="row-warning">
              {limit.error}
            </p>
          )}
          {!confirming && (
            <div className="actions">
              <button type="submit" className="primary" disabled={!ready}>
                Start looking
              </button>
            </div>
          )}
        </fieldset>
      </form>
      {confirming && (
        <section className="panel panel-question" aria-label="Before it starts">
          <h2 className="field-title">This spends money</h2>
          <ul className="plain-points">
            <li>
              It stops when it has spent about {money(most)}, or after {longestMinutes} minutes. You can stop it sooner.
            </li>
            <li>Parts of your files are sent to the AI model you connected.</li>
            <li>It only looks. A fix is a separate step, with its own checks.</li>
          </ul>
          <div className="actions">
            {/* The safe choice takes the focus, so a second Enter does not spend anything. */}
            <button type="button" autoFocus disabled={busy} onClick={() => setConfirming(false)}>
              Not yet
            </button>
            <button type="button" className="primary" disabled={busy} onClick={() => void start()}>
              {busy ? "Starting…" : "Yes, start looking"}
            </button>
          </div>
        </section>
      )}
    </>
  );
}
