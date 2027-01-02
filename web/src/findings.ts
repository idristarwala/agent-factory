import { asRows, getJSON } from "./api";
import { countOf, plainName, plainValue } from "./plain";
import type { Row } from "./types";

/** What a finding is worth. No amount means that nobody can say, which is not zero. */
export type Impact = {
  amount?: { expected: number; low: number; high: number };
  currency?: string;
  material?: boolean;
  unprofitable_lift?: boolean;
  basis?: string;
  reason?: string;
  missing?: string[];
};

export type Finding = {
  id?: string;
  domain_id?: string;
  finding_id?: string;
  investigation_id?: string;
  summary?: string;
  statement?: string;
  mechanism?: string;
  scope?: Row;
  slice?: unknown;
  measure?: string;
  onset?: string;
  status?: string;
  validation_status?: string;
  /** False on a finding that only an agent has looked at. */
  verified?: boolean;
  confirmed?: boolean;
  reason?: string;
  event_over?: boolean;
  untrusted?: boolean;
  impact?: Impact;
  monitor?: { state?: string } | null;
  created_at?: string;
};

export type Search = {
  id?: string;
  domain_id?: string;
  question?: string;
  status?: string;
  stop_reason?: string;
  warning?: string;
  error?: string;
  no_pattern?: boolean;
  patterns?: Finding[];
  confirmed_patterns?: Finding[];
  hypotheses_tested?: number;
  cost_usd?: number;
  created_at?: string;
};

export type Argument = { kind?: string; by?: string; round?: number; body?: string; error?: string };

export type Idea = {
  id?: string;
  parent_ids?: string[];
  statement?: string;
  mechanism?: string;
  slice?: Row;
  measure?: string;
  status?: string;
  joined?: boolean;
  cost_usd?: number;
  tokens?: number;
  debate?: Argument[];
  repeats?: number;
};

export type Tree = {
  governance_mode?: string;
  spending?: { cost_usd?: number; max_cost_usd?: number; tokens?: number; max_tokens?: number };
  ideas?: Idea[];
};

export type Readout = {
  lift?: { estimate?: number; low?: number; high?: number };
  lift_percent?: number;
  lift_percent_low?: number;
  lift_percent_high?: number;
  counterfactual?: number;
  treated_during?: number;
  treated_units?: number;
  control_units?: number;
  periods_during?: number;
  start?: string;
  end?: string;
  verdict?: string;
};

export type Test = {
  id?: string;
  domain_id?: string;
  finding_id?: string;
  spec?: { kind?: string; outcome?: string; unit?: string };
  readout?: Readout;
  verified?: boolean;
  reason?: string;
  higher_is_better?: boolean;
  created_at?: string;
};

export type Change = {
  id?: string;
  domain_id?: string;
  finding_id?: string;
  status?: string;
  reason?: string;
  input?: {
    name?: string;
    target?: string;
    content?: Row;
    units?: string[];
    measure?: { column?: string; unit?: string; periods?: number; higher_is_better?: boolean };
  };
  value?: { profit_usd?: number; stake_usd?: number; cost_usd?: number; flags?: string[] };
  groups?: { canary?: string[]; control?: string[]; rest?: string[] };
  stages?: { name?: string; units?: string[]; started_at?: string; outcome_id?: string }[];
  readings?: Record<string, { reason?: string; periods?: number; result?: Readout }>;
  created_at?: string;
};

export type DataRequest = { id?: string; domain_id?: string; investigation_id?: string; hypothesis?: string; needed?: string; decides?: string };

export type Discovery = {
  findings: Finding[];
  searches: Search[];
  tests: Test[];
  changes: Change[];
  requests: DataRequest[];
  /** The parts that could not be read, so a gap never looks like an empty list. */
  problems: string[];
};

export async function loadDiscovery(): Promise<Discovery> {
  const problems: string[] = [];
  const load = async <T>(path: string, name: string) => {
    try {
      return asRows(await getJSON(path)) as T[];
    } catch {
      problems.push(name);
      return [];
    }
  };
  const [findings, searches, tests, changes, requests] = await Promise.all([
    load<Finding>("/api/patterns?sort=impact", "findings"),
    load<Search>("/api/investigations", "searches"),
    load<Test>("/api/outcomes/experiments", "tests"),
    load<Change>("/api/rollouts", "changes"),
    load<DataRequest>("/api/data-requests", "requests for data"),
  ]);
  const newest = <T extends { created_at?: string }>(rows: T[]) => [...rows].sort((a, b) => String(b.created_at ?? "").localeCompare(String(a.created_at ?? "")));
  return { findings, searches: newest(searches), tests: newest(tests), changes: newest(changes), requests, problems };
}

export type Tone = "good" | "bad" | "plain";
export type Words = { label: string; tone: Tone };

/** An amount without more digits than the estimate deserves. The currency is named only when it is known. */
export function amountOf(value: number, currency = ""): string {
  const size = { maximumSignificantDigits: 3 };
  const number = Math.abs(value);
  try {
    return new Intl.NumberFormat("en-US", currency ? { style: "currency", currency, minimumFractionDigits: 0, ...size } : size).format(number);
  } catch {
    return `${new Intl.NumberFormat("en-US", size).format(number)} ${currency}`;
  }
}

/** Money that was spent is counted to the cent, not estimated. */
export function spent(usd: number | undefined): string {
  const value = usd ?? 0;
  return value > 0 && value < 0.01 ? "less than $0.01" : `$${value.toFixed(2)}`;
}

export function impactWords(impact: Impact | undefined): Words {
  const amount = impact?.amount;
  if (!amount) {
    return { label: "Value not known", tone: "plain" };
  }
  if (amount.low <= 0 && amount.high >= 0) {
    return { label: "May cost nothing", tone: "plain" };
  }
  const money = amountOf(amount.expected, impact?.currency);
  return amount.expected < 0 ? { label: `Costs about ${money}`, tone: "bad" } : { label: `Brings in about ${money}`, tone: "good" };
}

/** Both ends of the estimate, the smaller loss or gain first. */
export function impactRange(impact: Impact | undefined): string {
  const amount = impact?.amount;
  if (!amount) {
    return "";
  }
  const side = (value: number) => `${value < 0 ? "a loss" : "a gain"} of ${amountOf(value, impact?.currency)}`;
  const ends = [amount.low, amount.high].sort((a, b) => Math.abs(a) - Math.abs(b));
  return ends[0] < 0 === ends[1] < 0
    ? `Most likely between ${amountOf(ends[0], impact?.currency)} and ${amountOf(ends[1], impact?.currency)}.`
    : `It could be anything from ${side(amount.low)} to ${side(amount.high)}.`;
}

/** The server explains itself in lower case with no full stop, and calls a goal a domain. */
export function sentence(text: string | undefined): string {
  const words = (text ?? "").trim().replace(/\bdomain\b/g, "goal");
  return words ? `${words[0].toUpperCase()}${words.slice(1)}${/[.?!]$/.test(words) ? "" : "."}` : "";
}

/** Where a finding holds, such as "store 4, region west". */
export function whereOf(scope: unknown): string {
  return scope && typeof scope === "object" && !Array.isArray(scope)
    ? Object.entries(scope as Row)
        .map(([key, value]) => `${plainName(key).replace(/ id$/i, "").toLowerCase()} ${plainValue(value)}`)
        .join(", ")
    : "";
}

/** A name in the agent's own words, or one made from what it found and where. */
export function titleOf(item: { summary?: string; statement?: string; mechanism?: string; scope?: Row; slice?: unknown }): string {
  if (item.summary) {
    return item.summary;
  }
  // A statement the factory wrote for itself lists its columns like a program does.
  if (item.statement && !/map\[/.test(item.statement)) {
    return item.statement;
  }
  const what = plainName(item.mechanism ?? String(item.statement ?? "").split(" map[")[0]) || "Something unusual";
  const where = whereOf(item.scope ?? item.slice);
  return where ? `${what} in ${where}` : what;
}

export function isConfirmed(finding: Finding): boolean {
  return finding.confirmed === true || finding.validation_status === "supports" || finding.status === "validated" || finding.status === "approved";
}

export function findingState(finding: Finding): string {
  if (finding.status === "rejected" || finding.status === "withdrawn") {
    return "Set aside by a person";
  }
  if (isConfirmed(finding)) {
    if (finding.event_over) {
      return "Confirmed, and over now";
    }
    return finding.monitor?.state === "expired" ? "Was confirmed, but it stopped" : "Confirmed on data it had not seen";
  }
  return ["failed", "verification_failed", "holdout_inconsistent", "contradicts", "harmful"].includes(finding.validation_status ?? finding.status ?? "")
    ? "Did not hold up when checked"
    : "Not confirmed yet";
}

export function isLooking(search: Search): boolean {
  return search.status === "queued" || search.status === "running";
}

export function searchState(search: Search): string {
  const found = (search.confirmed_patterns ?? search.patterns ?? []).length;
  switch (search.status) {
    case "queued":
      return "Waiting to start";
    case "running":
      return "Looking now";
    case "waiting_for_intake":
      return "Waiting for a person to confirm the question";
    case "cancelled":
      return "Stopped by a person";
    case "failed":
      return "It could not finish";
    case "budget_exhausted":
      return found > 0 ? `Stopped at its limit. ${countOf(found, "finding")}` : "Stopped at its limit before it found anything";
    case "incomplete":
      return "It ended without an answer";
    case "completed":
      return found > 0 ? countOf(found, "finding") : search.no_pattern ? "Nothing unusual found" : "Nothing was confirmed";
    default:
      return plainName(search.status) || "Not recorded";
  }
}

const stops: Record<string, string> = {
  evidence_resolved: "It stopped because every idea was settled.",
  diminishing_returns: "It stopped because new ideas no longer turned anything up.",
  budget_exhausted: "It stopped because it reached its limit.",
  hard_budget_cap: "It stopped because it reached its limit.",
  time_exhausted: "It stopped because its time was up.",
  max_turns: "It stopped because it had used all its steps.",
  max_rounds: "It stopped because it had used all its steps.",
  no_usable_answer: "It stopped because the AI model gave no answer it could use.",
  provider_error: "It stopped because the AI model could not be reached.",
};

export function stopWords(reason: string | undefined): string {
  return stops[reason ?? ""] ?? "";
}

export function whoDecides(mode: string | undefined): string {
  switch (mode) {
    case "autonomous":
      return "Your agents decide. A second agent checks every change.";
    case "hybrid":
      return "Your agents decide small changes. A person decides big ones.";
    case "human_governed":
      return "A person decides every change.";
    default:
      return "Not recorded";
  }
}

export const ideaGroups = [
  { label: "Held up", states: ["supported"] },
  { label: "Still being checked", states: ["proposed", "testing"] },
  { label: "Could not be settled", states: ["inconclusive"] },
  { label: "Ruled out", states: ["rejected"] },
  { label: "Could not be checked", states: ["failed"] },
];

/** An idea whose state has no group is shown as not settled, never as ruled out. */
export function ideaGroup(idea: Idea): string {
  return (ideaGroups.find((group) => group.states.includes(idea.status ?? "")) ?? ideaGroups[2]).label;
}

export function argumentWords(item: Argument): string {
  if (item.error) {
    return "A check that did not run";
  }
  switch (item.kind) {
    case "challenge":
      return "Against";
    case "support":
      return "For";
    case "falsification":
      return "Tried to prove it wrong";
    case "check":
      return "Checked";
    case "ruling":
      return "Decided";
    default:
      return plainName(item.kind) || "Said";
  }
}

const few = (units: string[] | undefined) => units?.length ?? 0;

/** The kind of thing a change is tried on, such as "stores". */
export function unitWord(change: Change, count: number, more = false): string {
  const unit = plainName(change.input?.measure?.unit).replace(/ (id|code|name)$/i, "").toLowerCase() || "place";
  const many = /[^aeiou]y$/.test(unit) ? `${unit.slice(0, -1)}ies` : /(s|x|ch|sh)$/.test(unit) ? `${unit}es` : `${unit}s`;
  return more ? countOf(count, `more ${unit}`, `more ${many}`) : countOf(count, unit, many);
}

export function isWaiting(change: Change): boolean {
  return change.status === "waiting_for_person";
}

/** True once the small group has the change, so the next step is everyone else. */
export function hasStarted(change: Change): boolean {
  return (change.stages ?? []).some((stage) => stage.name === "canary" && stage.started_at);
}

export function changeState(change: Change): Words {
  const first = few(change.groups?.canary);
  const all = first + few(change.groups?.rest);
  switch (change.status) {
    case "proposed":
      return { label: "About to be tried", tone: "plain" };
    case "waiting_for_person":
      return { label: "Waiting for a decision", tone: "good" };
    case "canary":
      return { label: `Being tried in ${unitWord(change, first)}`, tone: "plain" };
    case "full":
      return { label: `Now in ${unitWord(change, all)}, still being checked`, tone: "plain" };
    case "complete":
      return { label: "Done. The change stays", tone: "good" };
    case "rolled_back":
      return { label: "Undone. It did not help", tone: "plain" };
    case "stopped":
      return { label: hasStarted(change) ? "Stopped and undone" : "Turned down", tone: "plain" };
    case "rejected":
      return { label: "Not worth trying", tone: "plain" };
    case "refused":
      return { label: "Not allowed", tone: "plain" };
    case "undo_failed":
      return { label: "Could not be undone", tone: "bad" };
    case "delivery_unknown":
      return { label: "We do not know if it arrived", tone: "bad" };
    case "not_sent":
      return { label: "Not sent", tone: "plain" };
    case "practice":
      return { label: "Practice only. Nothing was sent", tone: "plain" };
    default:
      return { label: plainName(change.status) || "Not recorded", tone: "plain" };
  }
}

export function changeTitle(change: Change): string {
  const name = change.input?.name?.trim() ?? "";
  // Only a name with no spaces is a stored one, so "two-for-one" keeps its hyphens.
  return (name.includes(" ") ? name[0].toUpperCase() + name.slice(1) : plainName(name)) || "A change";
}

const figure = (value: number | undefined) => new Intl.NumberFormat("en-US", { maximumSignificantDigits: 3 }).format(Math.abs(value ?? 0));

/** What a test showed in one line. An unclear result is never written as a gain. */
export function resultWords(result: Readout | undefined, outcome: string | undefined, higherIsBetter: boolean | undefined): Words {
  const what = plainName(outcome) || "The result";
  if (!result || (result.verdict !== "raised" && result.verdict !== "lowered")) {
    return { label: result?.verdict === "invalid" ? "This test cannot tell" : "No clear difference", tone: "plain" };
  }
  const up = result.verdict === "raised";
  const by = result.lift_percent == null ? figure(result.lift?.estimate) : `${figure(result.lift_percent)}%`;
  const tone = higherIsBetter == null ? "plain" : up === higherIsBetter ? "good" : "bad";
  return { label: `${what} went ${up ? "up" : "down"} by ${by}`, tone };
}

export function resultRange(result: Readout | undefined): string {
  const percent = result?.lift_percent_low != null && result.lift_percent_high != null;
  const low = percent ? result?.lift_percent_low : result?.lift?.low;
  const high = percent ? result?.lift_percent_high : result?.lift?.high;
  if (low == null || high == null) {
    return "";
  }
  const side = (value: number) => `${value < 0 ? "−" : "+"}${figure(value)}${percent ? "%" : ""}`;
  return `The true difference is most likely between ${side(low)} and ${side(high)}.`;
}
