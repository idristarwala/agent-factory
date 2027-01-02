import { useEffect, useState } from "react";
import { asRows, getJSON, postJSON } from "./api";
import { countOf, plainName, plainValue } from "./plain";
import type { AnswerCheckView, Row } from "./types";

type Props = { domainId: string; canChange: boolean };

const same = (a: unknown, b: unknown) => JSON.stringify(a) === JSON.stringify(b);

/** Only the parts that differ, so a long answer stays short. */
export function answerChange(check: AnswerCheckView): { name: string; before: string; after: string }[] {
  const { recorded, suggested } = check;
  const fields = (value: unknown): value is Row => typeof value === "object" && value !== null && !Array.isArray(value);
  if (!fields(recorded) || !fields(suggested)) {
    return [{ name: "", before: plainValue(recorded), after: plainValue(suggested) }];
  }
  return Object.keys({ ...recorded, ...suggested })
    .filter((name) => !same(recorded[name], suggested[name]))
    .map((name) => ({ name: plainName(name), before: plainValue(recorded[name]), after: plainValue(suggested[name]) }));
}

function inUse(check: AnswerCheckView): "old" | "new" | "other" | "none" | "test" {
  if (check.held_out && check.status !== "settled") {
    return "test";
  }
  if (check.status === "waiting" || check.status === "unsettled") {
    return "none";
  }
  return same(check.answer, check.recorded) ? "old" : same(check.answer, check.suggested) ? "new" : "other";
}

const stands = {
  old: "The old answer is in use.",
  new: "The new answer is in use.",
  other: "Another answer is in use.",
  none: "Not used until someone settles it.",
  test: "This is a test case, so the old answer counts until a person changes it.",
};

/** Past answers that the evidence contradicts, and a way to undo or settle each one. */
export function PastAnswers({ domainId, canChange }: Props) {
  const [checks, setChecks] = useState<AnswerCheckView[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const path = `/api/domains/${encodeURIComponent(domainId)}/past-answers`;

  useEffect(() => {
    let current = true;
    getJSON(path).then(
      (data) => current && setChecks(asRows(data) as AnswerCheckView[]),
      (err: unknown) => current && setError(`The past answers could not be loaded: ${err instanceof Error ? err.message : String(err)}`),
    );
    return () => {
      current = false;
    };
  }, [path]);

  async function settle(check: AnswerCheckView, choice: "accept" | "restore") {
    setBusy(true);
    setError("");
    try {
      const now = (await postJSON(path, { case_id: check.case_id, choice })) as AnswerCheckView;
      setChecks((all) => all.map((item) => (item.case_id === now.case_id ? now : item)));
    } catch (err) {
      setError(`This was not saved: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  }

  if (checks.length === 0 && !error) {
    return null;
  }
  const open = checks.filter((check) => check.status === "waiting" || check.status === "unsettled").length;
  return (
    <section aria-label="Past answers that looked wrong">
      <h2 className="list-label">{open > 0 ? `${countOf(open, "past answer")} to settle` : "Past answers that looked wrong"}</h2>
      {error && (
        <p role="alert" className="notice notice-warning">
          {error}
        </p>
      )}
      <ul className="list">
        {checks.map((check) => {
          const use = inUse(check);
          const about = Object.values(check.input ?? {}).find((value) => typeof value === "string" && value !== "") ?? check.case_id;
          return (
            <li key={check.case_id} className="row">
              <span className="row-text">
                <span className="row-detail clamp">{plainValue(about)}</span>
                {answerChange(check).map((part) => (
                  <span key={part.name} className="row-title">
                    {part.name && `${part.name}: `}
                    <s>
                      <span className="visually-hidden">old answer </span>
                      {part.before}
                    </s>{" "}
                    <span className="visually-hidden">new answer </span>
                    {part.after}
                  </span>
                ))}
                <span className="row-detail">
                  {check.reason} {stands[use]}
                </span>
              </span>
              {canChange && use !== "new" && (
                <button type="button" className="text-button" disabled={busy} aria-label={`Use the new answer for ${plainValue(about)}`} onClick={() => void settle(check, "accept")}>
                  Use new
                </button>
              )}
              {canChange && use !== "old" && (
                <button type="button" className="text-button" disabled={busy} aria-label={`Use the old answer for ${plainValue(about)}`} onClick={() => void settle(check, "restore")}>
                  {use === "none" || use === "test" ? "Keep old" : "Undo"}
                </button>
              )}
            </li>
          );
        })}
      </ul>
      {canChange && <p className="footnote">Your choice counts the next time you improve your agents.</p>}
    </section>
  );
}
