import type { Row } from "./types";

export function QuestionsPanel({
  questions,
  onAnswer,
}: {
  questions: Row[];
  onAnswer: (id: string, choice: number) => void;
}) {
  const open = questions.filter((item) => String(item.status ?? "open") !== "answered");
  return (
    <section aria-label="Clarification questions">
      <h2>Clarification questions</h2>
      {open.length === 0 && <p>No clarification questions are waiting.</p>}
      {open.map((question) => {
        const readings = Array.isArray(question.readings) ? (question.readings as Row[]) : [];
        return (
          <article className="card" key={String(question.id)}>
            <h3>{String(question.question ?? "Choose the intended reading")}</h3>
            <div className="actions">
              {(readings.length ? readings : [{ statement: "Choice 0" }, { statement: "Choice 1" }]).map((reading, index) => (
                <button key={index} type="button" onClick={() => onAnswer(String(question.id), index)}>
                  {String(reading.statement ?? reading.Statement ?? `Choice ${index}`)}
                </button>
              ))}
            </div>
          </article>
        );
      })}
    </section>
  );
}
