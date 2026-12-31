import { asRows, getJSON, pageMeta } from "./api";
import type { EvalRunView, LessonView, Row } from "./types";

/** Everything that waits for a person, and the parts that could not be loaded. */
export type Needs = {
  answers: Row[];
  answersTotal: number;
  questions: Row[];
  steps: Row[];
  rules: LessonView[];
  tests: EvalRunView[];
  problems: string[];
};

export const noNeeds: Needs = { answers: [], answersTotal: 0, questions: [], steps: [], rules: [], tests: [], problems: [] };

const rulesWaiting = new Set(["captured", "understood", "under_assessment"]);

export async function loadNeeds(canReviewRules: boolean): Promise<Needs> {
  const problems: string[] = [];
  async function load(path: string, name: string): Promise<unknown> {
    try {
      return await getJSON(path);
    } catch {
      problems.push(name);
      return [];
    }
  }
  const [answers, questions, steps, lessons, tests] = await Promise.all([
    load("/api/proposals?status=pending&limit=50", "answers"),
    load("/api/questions?limit=50", "questions"),
    load("/api/deferred?status=pending", "steps to approve"),
    canReviewRules ? load("/api/lessons", "rules") : [],
    load("/api/evaluations", "test results"),
  ]);
  const answerRows = asRows(answers);
  return {
    answers: answerRows,
    answersTotal: Math.max(pageMeta(answers).total ?? 0, answerRows.length),
    questions: asRows(questions).filter((item) => String(item.status ?? "open") !== "answered"),
    steps: asRows(steps).filter((item) => String(item.status ?? "pending") === "pending"),
    rules: (asRows(lessons) as LessonView[]).filter((item) => rulesWaiting.has(String(item.display_state ?? item.state ?? ""))),
    tests: asRows(tests) as EvalRunView[],
    problems,
  };
}

/** Rules are reviewed on their own screen, so the Needs you count leaves them out. */
export function needsCount(needs: Needs): number {
  return needs.answersTotal + needs.questions.length + needs.steps.length;
}
