import { countIn, countText } from "./agents";
import type { Row, SwarmBuildView, SwarmScoreView } from "./types";

/** What a person asked for. It stays in this tab only, so a question from the factory can be answered without adding the examples again. */
export type BuildRequest = {
  goal: string;
  cases: Row[];
  answer_column: string;
  rules: string[];
  spending_limit?: number;
  max_tokens?: number;
  /** Left out when agents settle past answers that look wrong. */
  governance_mode?: "human_governed";
  /** Left out when the build has the normal limit. */
  unlimited_spending?: true;
};

/** Built-in fallback when the server does not report a factory default. */
export const builtInBuildLimit = 25;
export const builtInBuildTokens = 3_000_000;

export function money(usd: number): string {
  return Number.isInteger(usd) ? `$${usd}` : `$${usd.toFixed(2)}`;
}

export function factoryBuildLimit(status: { default_build_limit_usd?: unknown } | null | undefined): number {
  const value = Number(status?.default_build_limit_usd);
  return Number.isFinite(value) && value > 0 ? value : builtInBuildLimit;
}

export function factoryBuildTokens(status: { default_build_tokens?: unknown } | null | undefined): number {
  const value = Number(status?.default_build_tokens);
  return Number.isInteger(value) && value > 0 ? value : builtInBuildTokens;
}

/** Empty means the factory default. Zero and negative values are refused. */
export function parseSpendingLimit(text: string): { value?: number; error?: string } {
  const trimmed = text.trim();
  if (trimmed === "") {
    return {};
  }
  const value = Number(trimmed);
  if (!Number.isFinite(value) || value <= 0) {
    return { error: "A spending limit must be greater than zero." };
  }
  return { value };
}

/** Empty means the factory default. Zero, fractions, and negative values are refused. */
export function parseTokenLimit(text: string): { value?: number; error?: string } {
  const trimmed = text.trim();
  if (trimmed === "") {
    return {};
  }
  const value = Number(trimmed);
  if (!Number.isInteger(value) || value <= 0) {
    return { error: "A token limit must be a whole number greater than zero." };
  }
  return { value };
}

/** The omitted token cap grows with a spending limit above the factory default. */
export function scaledBuildTokens(base: number, spending: number, factoryLimit: number): number {
  if (!(base > 0) || !(factoryLimit > 0) || !(spending > factoryLimit)) {
    return base;
  }
  return Math.max(base, Math.round(base * (spending / factoryLimit)));
}

/** Said before every build that spends money. No limit means that a person chose to have none. */
export function stopsWhen(limit: number | undefined, tokens?: number): string {
  const used = tokens === undefined ? "" : `used about ${tokens.toLocaleString("en-US")} tokens`;
  const stop = limit === undefined
    ? `You chose no spending limit, so it stops only when its tests are finished${used && `, or when it has ${used}`}.`
    : `It stops when it has spent about ${money(limit)}${used && `, or ${used}`}.`;
  return `${stop} You cannot stop it by hand before that.`;
}

/** The server takes at most three designs unless told otherwise. */
const designs = 3;
const smallestTested = 6;
const reliable = 0.8;

/** At most this many answers are made while the factory tries its designs. An example kept for the final test is answered twice, the others once for each design. */
export function mostAnswers(examples: number): number {
  return examples * designs;
}

export function exampleNote(count: number): string {
  if (count === 0) {
    return "Without them, nobody knows how often your agents are right.";
  }
  if (count < smallestTested) {
    return `Add at least ${smallestTested} to get a test at the end.`;
  }
  return "About a third are kept aside for the test at the end.";
}

/** The server's own words, with this screen's names. */
export function plainStep(step: string | undefined): string {
  return (step ?? "")
    .replace(/the steward has/g, "your agents have")
    .replace(/the steward/g, "the factory")
    .replace(/past cases/g, "past examples")
    .replace(/settled cases/g, "checked answers")
    .replace(/, try (\d+) of (\d+)/, ", design $1 of at most $2");
}

/** A model writes stored names such as `store_credit` into its sentences. */
export function readable(text: string): string {
  return text.replace(/\b[a-z0-9]+(?:_[a-z0-9]+)+\b/g, (name) => name.replace(/_/g, " "));
}

export type BuildStep = { title: string; detail: string; state: "done" | "now" | "later" };

const order = ["First", "Second", "Third", "Fourth", "Fifth"];

export function buildSteps(build: SwarmBuildView): BuildStep[] {
  const steps: BuildStep[] = (build.rounds ?? []).map((round, index) => {
    const title = `${order[index] ?? `Number ${index + 1}`} design`;
    const score = countIn(round.practice);
    const result = round.error ? "It did not work, so it was not used." : score ? `${countText(score)} in practice.` : "";
    return { title, detail: [result, readable(round.change ?? "")].filter(Boolean).join(" "), state: "done" };
  });
  const testing = /^Testing/.test(build.step ?? "");
  if (build.status === "building") {
    if (!testing) {
      steps.push({ title: "Working on it now", detail: plainStep(build.step), state: "now" });
    }
    if ((build.held_out_cases ?? 0) > 0) {
      steps.push({ title: "Final test", detail: "On examples your agents have not seen", state: testing ? "now" : "later" });
    }
  } else if (build.single) {
    steps.push({ title: "Final test", detail: "On examples your agents have not seen", state: "done" });
  }
  return steps;
}

/** The score of what will answer: the group when it is in use, otherwise one agent. */
function finalScore(build: SwarmBuildView): SwarmScoreView | undefined {
  return build.team_kept ? build.team : build.single;
}

/** The factory tried a change and kept the agents that were there. The scores are then those of the change it dropped. */
export function keptOld(build: SwarmBuildView): boolean {
  return build.status === "ready" && (build.reason ?? "").startsWith("unchanged");
}

export function keptReason(build: SwarmBuildView): string {
  const why = plainStep((build.reason ?? "").replace(/^unchanged:?\s*/, "").split("; ")[0])
    .replace(/the held-back cases/g, "examples they had not seen")
    .replace(/practice case\b/g, "practice example");
  return `The agents you had are still in use${why ? `, because ${why}` : ""}.`;
}

/** Older builds have no verdict, so their score decides. */
export function goodEnough(build: SwarmBuildView): boolean {
  const score = countIn(finalScore(build));
  return build.goal_met ?? (!score || score.right / score.total >= reliable);
}

function closeText(score: SwarmScoreView | undefined): string | undefined {
  if (!score || (score.numbers ?? 0) <= 0 || score.closeness == null) {
    return undefined;
  }
  return `${Math.round((100 * score.closeness) / (score.numbers ?? 1))}% close`;
}

/** What took no work and the design had to beat. */
function simplestGuess(build: SwarmBuildView): string {
  return build.baseline_today === 0 ? "always giving the usual past value" : "repeating today's value";
}

function baselineText(build: SwarmBuildView): string {
  if (build.baseline_rate == null || build.skill == null) {
    return "";
  }
  const design = build.design_rate != null ? `${Math.round(100 * build.design_rate)}% close` : "the design";
  const need = build.min_skill != null ? ` (needs ${Math.round(100 * build.min_skill)}%)` : "";
  return ` ${design} against ${Math.round(100 * build.baseline_rate)}% for ${simplestGuess(build)}, skill ${Math.round(100 * build.skill)}%${need}.`;
}

export function buildResult(build: SwarmBuildView): string {
  const raw = finalScore(build);
  const score = countIn(raw);
  if (!score) {
    if ((build.reason ?? "").includes("not finally tested")) {
      return `${readable(plainStep(build.reason))}. Check their answers with care.`;
    }
    return "They are not tested, because there were too few examples to keep some aside. Check their answers with care.";
  }
  const close = closeText(raw);
  const text = close
    ? `They were ${close} on examples they had not seen.`
    : `They got ${countText(score)} on examples they had not seen.`;
  const compared = baselineText(build);
  if (!goodEnough(build)) {
    const missedSkill = build.skill != null && build.min_skill != null && build.skill < build.min_skill;
    const why = missedSkill
      ? `no better than ${simplestGuess(build)}`
      : score.right / score.total < reliable
        ? "too many mistakes to rely on"
        : "no better than always giving the most common answer";
    return `${text}${compared} That is ${why}. More examples, or a rule you know, can help.`;
  }
  const early = score.requests < 30 ? " That is a small test, so take it as an early sign." : "";
  return `${text}${compared}${early}`;
}

/** Builds that still need attention. An answered question starts a newer build for the same goal. */
export function openBuilds(builds: SwarmBuildView[]): SwarmBuildView[] {
  return builds.filter(
    (build) =>
      build.status === "building" ||
      (build.status === "needs_answers" && !builds.some((other) => other.goal === build.goal && String(other.created_at ?? "") > String(build.created_at ?? ""))),
  );
}
