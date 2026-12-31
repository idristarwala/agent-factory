import { FormEvent, useEffect, useRef, useState } from "react";
import { getJSON, postJSON } from "./api";
import { ImageGallery } from "./ImageGallery";
import { evidenceLine, isPractice, plainAnswer, plainName, requestFact, requestTitle, suggestionLead } from "./plain";
import { ruleSource } from "./rules";
import { coerceValue, proposalFields } from "./ReviewCard";
import type { DomainView, ExplainView, FieldDecision, Proposal, Row } from "./types";
import { WebSources } from "./WebSources";

/** The server answers 200 even when it did not act, and says so in `outcome`. */
type FeedbackResult = { outcome?: string; outcome_reason?: string };

/** "held" is also used when nothing was captured, so only the captured wording counts as a rule. */
function madeRule(result: FeedbackResult): boolean {
  return result.outcome === "held" && (result.outcome_reason ?? "").startsWith("lesson candidate captured");
}

export type AnswerResult =
  | { kind: "accepted"; answer: string }
  | { kind: "rejected" }
  | { kind: "changed"; answer: string; rule?: string; ruleError?: string };

type Props = {
  row: Row;
  domains: DomainView[];
  left: number;
  onDone: (result: AnswerResult) => Promise<void>;
  onSkip: () => void;
  onOpenDetail: () => void;
};

const notSure = "__not_sure__";

function message(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

/** One answer to check: the request, what was looked up, then the suggestion. */
export function AnswerCheck({ row, domains, left, onDone, onSkip, onOpenDetail }: Props) {
  const id = String(row.id ?? "");
  const [detail, setDetail] = useState<ExplainView | null>(null);
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [changing, setChanging] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);

  async function load() {
    setLoadError("");
    try {
      setDetail((await getJSON(`/api/explain/${id}`)) as ExplainView);
    } catch (err) {
      setLoadError(message(err));
    }
  }

  useEffect(() => {
    void load();
    // The card is keyed by proposal, so it loads once for each answer.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, []);

  useEffect(() => {
    heading.current?.focus();
  }, [changing]);

  const view = detail?.proposal ?? (row as Proposal);
  const domain = domains.find((item) => item.id === detail?.case?.domain_id);
  const fields = proposalFields(view);
  const answer = fields.length > 0 ? "these values" : plainAnswer(view.answer);

  async function run(work: () => Promise<AnswerResult | null>) {
    setError("");
    setBusy(true);
    try {
      const result = await work();
      if (result) {
        await onDone(result);
      }
    } catch (err) {
      setError(message(err));
      setBusy(false);
      return;
    }
    setBusy(false);
  }

  const accept = () =>
    run(async () => {
      await postJSON("/api/decide", {
        proposal_id: id,
        verdict: "accept",
        comment: "Accepted in review",
        ...(fields.length > 0 ? { field_decisions: fields.map((field) => ({ field: field.name, verdict: "accepted" })) } : {}),
      });
      return { kind: "accepted", answer };
    });

  const runChecks = () =>
    run(async () => {
      await postJSON("/api/check", { proposal_id: id });
      await load();
      return null;
    });

  if (loadError) {
    return (
      <div>
        <header className="page-heading">
          <h1>This answer could not be opened</h1>
          <p>{loadError}</p>
        </header>
        <div className="actions">
          <button type="button" className="primary" onClick={() => void load()}>
            Try again
          </button>
          <button type="button" className="text-button" onClick={onSkip}>
            Skip for now
          </button>
        </div>
      </div>
    );
  }
  if (!detail) {
    return <p>Loading…</p>;
  }

  if (changing) {
    return (
      <ChangeAnswer
        view={view}
        caseId={String(detail.case?.id ?? row.case_id ?? "")}
        choices={domain?.allowed_answers ?? []}
        heading={heading}
        error={error}
        busy={busy}
        onBack={() => {
          setError("");
          setChanging(false);
        }}
        onSave={run}
      />
    );
  }

  const request = requestFact(detail.evidence);
  const facts = (detail.evidence ?? []).filter((fact) => fact !== request);
  const checks = detail.checks?.length ? detail.checks : (view.check_results ?? []);
  const open = checks.filter((check) => check.finding !== "passed");
  const rules = view.rules?.length
    ? view.rules.map((rule) => `${rule.statement} (${ruleSource(rule)})`)
    : (detail.lessons ?? []).map((lesson) => String(lesson.statement ?? "")).filter(Boolean);
  const pinned = (detail.pin_conflicts ?? view.pin_conflicts ?? []).length > 0;
  const reasons = Array.isArray(view.reasons) ? view.reasons : [];
  const title = requestTitle(detail);

  return (
    <article className="stack" aria-label="Check an answer">
      <header className="page-heading">
        <h1 ref={heading} tabIndex={-1}>
          Is this right?
        </h1>
        <p>{left === 1 ? "This is the only answer to check." : `${left} answers to check.`}</p>
      </header>

      <section className="panel" aria-label="The request">
        <p className="row-detail">{domain?.goal ?? "The request"}</p>
        <p className="panel-title">{request ? `“${title}”` : title || "A request"}</p>
        <ImageGallery images={detail.images} />
      </section>

      <section aria-label="What your agents checked">
        <h2 className="list-label">What your agents checked</h2>
        <ul className="list">
          {facts.map((fact) => (
            <FactRow key={String(fact.id ?? fact.name)} title={plainName(fact.name)} detail={evidenceLine(fact)} warn={fact.status === "failed" || fact.status === "unknown"} />
          ))}
          <FactRow title="Rules" detail={rules.length > 0 ? `Followed: ${rules.join("; ")}` : "No rule covers this yet."} />
          {open.map((check) => (
            <FactRow
              key={String(check.id ?? check.check_name)}
              title={`Safety check: ${plainName(check.check_name)}`}
              detail={`${check.finding === "failed" ? "Did not pass." : "We could not tell."} ${check.detail ?? ""}`.trim()}
              warn
            />
          ))}
          {checks.length > 0 && open.length === 0 && <FactRow title="Safety checks" detail={`All ${checks.length} passed.`} />}
          {checks.length === 0 && <FactRow title="Safety checks" detail="Not run yet." warn />}
        </ul>
      </section>

      <section className="suggestion" aria-label="Suggested answer">
        <p className="row-detail">{suggestionLead(view.doubt)}</p>
        {fields.length > 0 ? (
          <dl className="field-values">
            {fields.map((field) => (
              <div key={String(field.name)}>
                <dt>{plainName(field.name)}</dt>
                <dd>{plainAnswer(field.value)}</dd>
              </div>
            ))}
          </dl>
        ) : (
          <p className="panel-title">{answer}</p>
        )}
      </section>

      {pinned && (
        <p role="status" className="notice notice-warning">
          A person already fixed this value, and this answer would change it. Open all the details to see it.
        </p>
      )}
      {error && (
        <p role="alert" className="notice notice-warning">
          This was not saved: {error}
        </p>
      )}

      <div>
        <div className="actions">
          {checks.length === 0 ? (
            <button type="button" className="primary" disabled={busy} onClick={() => void runChecks()}>
              Run the safety checks
            </button>
          ) : (
            <button type="button" className="primary" disabled={busy} onClick={() => void accept()}>
              Yes, that’s right
            </button>
          )}
          <button type="button" disabled={busy} onClick={() => setChanging(true)}>
            No, change it
          </button>
          <button type="button" className="text-button" disabled={busy} onClick={onSkip}>
            Skip for now
          </button>
        </div>
        <p className="row-detail">
          {checks.length === 0
            ? "The safety checks have to run before you can say yes."
            : domain && isPractice(domain)
              ? "Saying yes saves this answer. Practice only is on, so nothing is sent out."
              : "Saying yes saves this answer. Sending a change out is a separate step."}
        </p>
      </div>

      <WebSources proposal={view} />

      <details className="more">
        <summary>More about this answer</summary>
        {reasons.length > 0 && (
          <ul>
            {reasons.map((reason) => (
              <li key={reason}>{reason}</li>
            ))}
          </ul>
        )}
        <button type="button" className="text-button" onClick={onOpenDetail}>
          Open all the details
        </button>
      </details>
    </article>
  );
}

function FactRow({ title, detail, warn }: { title: string; detail: string; warn?: boolean }) {
  return (
    <li className="row">
      <span className="row-text">
        <span className="row-title">{title}</span>
        <span className={warn ? "row-detail row-warning" : "row-detail"}>{detail}</span>
      </span>
    </li>
  );
}

function ChangeAnswer({
  view,
  caseId,
  choices,
  heading,
  error,
  busy,
  onBack,
  onSave,
}: {
  view: Proposal;
  caseId: string;
  choices: string[];
  heading: React.RefObject<HTMLHeadingElement | null>;
  error: string;
  busy: boolean;
  onBack: () => void;
  onSave: (work: () => Promise<AnswerResult | null>) => Promise<void>;
}) {
  const id = String(view.id ?? "");
  const fields = proposalFields(view);
  const [choice, setChoice] = useState("");
  const [values, setValues] = useState<Record<string, string>>(() =>
    Object.fromEntries(fields.map((field) => [String(field.name), field.value == null ? "" : typeof field.value === "object" ? JSON.stringify(field.value) : String(field.value)])),
  );
  const [initial] = useState(values);
  const [why, setWhy] = useState("");
  const options = choices.filter((item) => item !== view.answer);
  const changed = fields.filter((field) => values[String(field.name)] !== initial[String(field.name)]);
  const ready = fields.length > 0 ? changed.length > 0 : choice.trim() !== "";

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!ready) {
      return;
    }
    const words = why.trim();
    void onSave(async () => {
      if (choice === notSure) {
        await postJSON("/api/decide", { proposal_id: id, verdict: "reject", comment: words || "Rejected in review" });
        return { kind: "rejected" };
      }
      let answer = plainAnswer(choice.trim());
      if (fields.length > 0) {
        const decisions: FieldDecision[] = fields.map((field) => {
          const name = String(field.name);
          return changed.includes(field)
            ? { field: name, verdict: "corrected", corrected_value: coerceValue(values[name], field.value), rationale: words }
            : { field: name, verdict: "accepted" };
        });
        await postJSON("/api/decide", { proposal_id: id, verdict: "accept", comment: words || "Corrected in review", field_decisions: decisions });
        answer = changed.map((field) => `${plainName(field.name)}: ${values[String(field.name)]}`).join(", ");
      } else {
        // The server reads these words before it saves, and can refuse because of them. The person's own reason goes to feedback below.
        const saved = (await postJSON("/api/corrections", {
          case_id: caseId,
          proposal_id: id,
          correction: choice.trim(),
          words: `The corrected answer is ${choice.trim()}`,
        })) as FeedbackResult;
        if (saved.outcome !== "applied") {
          throw new Error(saved.outcome_reason || "the change was not accepted");
        }
      }
      if (!words) {
        return { kind: "changed", answer };
      }
      try {
        const heard = (await postJSON("/api/feedback", {
          words,
          case_id: caseId,
          proposal_id: id,
          looking_at: { proposal_id: id, case_id: caseId },
        })) as FeedbackResult;
        return madeRule(heard)
          ? { kind: "changed", answer, rule: words }
          : { kind: "changed", answer, ruleError: heard.outcome_reason || "no rule was made" };
      } catch (err) {
        return { kind: "changed", answer, ruleError: message(err) };
      }
    });
  }

  return (
    <form className="stack change-form" onSubmit={submit}>
      <button type="button" className="text-button back" onClick={onBack}>
        Back
      </button>
      <header className="page-heading">
        <h1 ref={heading} tabIndex={-1}>
          What is the right answer?
        </h1>
      </header>
      {fields.length > 0 ? (
        fields.map((field) => {
          const name = String(field.name);
          return (
            <label key={name}>
              {plainName(name)}
              <input value={values[name] ?? ""} onChange={(event) => setValues((all) => ({ ...all, [name]: event.target.value }))} />
            </label>
          );
        })
      ) : (
        <fieldset className="list choice-list">
          <legend className="visually-hidden">Right answer</legend>
          {options.map((item) => (
            <label key={item} className="row">
              <input type="radio" name="answer" value={item} checked={choice === item} onChange={() => setChoice(item)} />
              <span className="row-title">{plainAnswer(item)}</span>
            </label>
          ))}
          <label className="row">
            <input type="radio" name="answer" value={notSure} checked={choice === notSure} onChange={() => setChoice(notSure)} />
            <span className="row-title">It is wrong, but I do not know the right answer</span>
          </label>
        </fieldset>
      )}
      {fields.length === 0 && options.length === 0 && (
        <label>
          Right answer
          <input value={choice === notSure ? "" : choice} onChange={(event) => setChoice(event.target.value)} />
        </label>
      )}
      <label>
        Why? (optional)
        <textarea rows={2} value={why} onChange={(event) => setWhy(event.target.value)} />
        {choice !== notSure && <span className="row-detail">Your reason becomes a suggested rule, so your agents can learn it.</span>}
      </label>
      {error && (
        <p role="alert" className="notice notice-warning">
          This was not saved: {error}
        </p>
      )}
      <div className="actions">
        <button type="submit" className="primary" disabled={busy || !ready}>
          Save
        </button>
      </div>
    </form>
  );
}
