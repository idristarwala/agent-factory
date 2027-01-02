import { asRows, getJSON, pageMeta } from "./api";
import { isWaiting, type Change } from "./findings";
import type { Rule } from "./rules";
import type { DomainView, EvalRunView, Row } from "./types";

/** Everything that waits for a person, and the parts that could not be loaded. */
export type Needs = {
  answers: Row[];
  answersTotal: number;
  questions: Row[];
  steps: Row[];
  rules: Rule[];
  /** Fixes the agents want to try that a person has to decide. */
  changes: Change[];
  tests: EvalRunView[];
  problems: string[];
};

export const noNeeds: Needs = { answers: [], answersTotal: 0, questions: [], steps: [], rules: [], changes: [], tests: [], problems: [] };

/** Waiting rules and changes count only for someone who can decide them. */
export async function loadNeeds(canDecide: boolean): Promise<Needs> {
  const problems: string[] = [];
  async function load(path: string, name: string): Promise<unknown> {
    try {
      return await getJSON(path);
    } catch {
      problems.push(name);
      return [];
    }
  }
  async function loadRules(): Promise<Rule[]> {
    const domains = asRows(await load("/api/domains", "goals")) as DomainView[];
    const lists = await Promise.all(domains.map((domain) => load(`/api/domains/${domain.id}/rules`, "rules")));
    return lists.flatMap((list) => asRows(list) as Rule[]);
  }
  const [answers, questions, steps, rules, changes, tests] = await Promise.all([
    load("/api/proposals?status=pending&limit=50", "answers"),
    load("/api/questions?limit=50", "questions"),
    load("/api/deferred?status=pending", "steps to approve"),
    canDecide ? loadRules() : [],
    canDecide ? load("/api/rollouts", "changes to approve") : [],
    load("/api/evaluations", "test results"),
  ]);
  const answerRows = asRows(answers);
  return {
    answers: answerRows,
    answersTotal: Math.max(pageMeta(answers).total ?? 0, answerRows.length),
    questions: asRows(questions).filter((item) => String(item.status ?? "open") !== "answered"),
    steps: asRows(steps).filter((item) => String(item.status ?? "pending") === "pending"),
    rules: rules.filter((rule) => rule.state === "waiting"),
    changes: (asRows(changes) as Change[]).filter(isWaiting),
    tests: asRows(tests) as EvalRunView[],
    problems: [...new Set(problems)],
  };
}

export function needsCount(needs: Needs): number {
  return needs.answersTotal + needs.questions.length + needs.steps.length + needs.rules.length + needs.changes.length;
}
