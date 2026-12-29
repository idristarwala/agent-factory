import { FormEvent, useState } from "react";
import { postJSON } from "./api";
import type { Row } from "./types";

export function IntakePanel({ intake, onConfirmed }: { intake: Row; onConfirmed?: () => void }) {
  const questions = Array.isArray(intake.questions) ? (intake.questions as Row[]) : [];
  const [restatement, setRestatement] = useState(String(intake.corrected_restatement || intake.restatement || ""));
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const pending = String(intake.status ?? "") === "pending";

  function submit(event: FormEvent) {
    event.preventDefault();
    void (async () => {
      await postJSON(`/api/intake/${encodeURIComponent(String(intake.id))}/confirm`, { restatement, answers });
      onConfirmed?.();
    })();
  }

  return (
    <section aria-label="Clarify-first intake">
      <h3>Clarify-first intake</h3>
      <p>Status: {String(intake.status ?? "")}</p>
      <p>Path: {String(intake.path ?? "")}</p>
      <p>{String(intake.restatement ?? "")}</p>
      {intake.corrected_restatement ? <p>Corrected: {String(intake.corrected_restatement)}</p> : null}
      <ul>
        {questions.map((question) => (
          <li key={String(question.id)}>
            {String(question.prompt ?? "")}
            {intake.answers && typeof intake.answers === "object" ? ` — ${String((intake.answers as Record<string, unknown>)[String(question.id)] ?? "")}` : ""}
          </li>
        ))}
      </ul>
      {pending ? (
        <form onSubmit={submit}>
          <label>
            Confirm or correct the restatement
            <textarea value={restatement} onChange={(event) => setRestatement(event.target.value)} rows={3} />
          </label>
          {questions.map((question) => (
            <label key={String(question.id)}>
              {String(question.prompt ?? "")}
              <input
                value={answers[String(question.id)] ?? ""}
                onChange={(event) => setAnswers((current) => ({ ...current, [String(question.id)]: event.target.value }))}
              />
            </label>
          ))}
          <button type="submit">Confirm intake</button>
        </form>
      ) : null}
    </section>
  );
}
