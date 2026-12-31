import { countOf, latestTest, plainName, type TestResult } from "./plain";
import type { AgentView, DomainView, EvalRunView, SwarmBuildView, SwarmScoreView } from "./types";

const words = ["No", "One", "Two", "Three", "Four", "Five", "Six", "Seven", "Eight", "Nine", "Ten"];

export function numberWord(count: number): string {
  return words[count] ?? String(count);
}

/** The same test the server uses before it lets a group answer. */
export function groupWorks(domain: DomainView): boolean {
  if (domain.team_mode !== "specialists") {
    return false;
  }
  return domain.specialist_policy?.require_baseline_gate === false || ["passed", "overridden"].includes(domain.baseline_gate?.status ?? "");
}

export function agentName(agent: AgentView): string {
  return plainName(agent.id || agent.role);
}

/** What the agent does, in one line. Its role can repeat its name, so its instructions stand in then. */
export function agentJob(agent: AgentView): string {
  const role = (agent.role ?? "").trim();
  if (role && plainName(role).toLowerCase() !== agentName(agent).toLowerCase()) {
    // A sentence keeps its hyphens. Only a stored name such as `order-finder` loses them.
    return /\s/.test(role) ? role[0].toUpperCase() + role.slice(1) : plainName(role);
  }
  return (agent.prompt ?? "").trim().split(/(?<=[.!?])\s/)[0];
}

/** `requests` is the size of the test, which is smaller than `total` when each answer has several parts. `whole` counts the answers with every part right. */
export type Count = { right: number; total: number; requests: number; whole: number; of: string };

/** Answers with several parts are compared part by part, as the server does. */
export function countIn(score: SwarmScoreView | null | undefined): Count | null {
  if (!score) {
    return null;
  }
  if ((score.fields ?? 0) > 0) {
    return { right: score.fields_correct ?? 0, total: score.fields ?? 0, requests: score.total ?? 0, whole: score.correct ?? 0, of: "details" };
  }
  return (score.total ?? 0) > 0 ? { right: score.correct ?? 0, total: score.total ?? 0, requests: score.total ?? 0, whole: score.correct ?? 0, of: "" } : null;
}

export function countText(count: Count | TestResult): string {
  const of = "of" in count && count.of ? ` ${count.of}` : "";
  return `${count.right} of ${count.total}${of} right`;
}

export type Comparison = { one: Count | null; group: Count | null; size: number; effort: number | null; ruleAsked: boolean };

const nothing: Comparison = { one: null, group: null, size: 0, effort: null, ruleAsked: false };

/** The newest test of the design in use. A build that ended with "unchanged" tested a design that was not taken. */
export function comparison(domain: DomainView, builds: SwarmBuildView[]): Comparison {
  const agents = domain.specialists ?? [];
  const build = builds
    .filter((item) => item.domain_id === domain.id && item.status === "ready" && !item.reason?.startsWith("unchanged"))
    .sort((a, b) => String(b.created_at ?? "").localeCompare(String(a.created_at ?? "")))[0];
  const ids = (list: AgentView[] | undefined) => (list ?? []).map((agent) => agent.id).sort().join("|");
  // Someone can load other agents by hand after the build. Its scores say nothing about those.
  const same = build !== undefined && (agents.length === 0 ? !groupWorks(domain) && !build.team_kept : ids(build.agents) === ids(agents));
  const gate = domain.baseline_gate;
  const cases = gate?.case_count ?? 0;
  if (gate && cases > 0 && (!same || String(gate.evaluated_at ?? "") > String(build.finished_at ?? ""))) {
    const part = (rate: number | undefined): Count => ({
      right: Math.round((rate ?? 0) * cases),
      total: cases,
      requests: cases,
      whole: Math.round((rate ?? 0) * cases),
      of: "",
    });
    return { ...nothing, one: part(gate.single_accuracy), group: part(gate.specialist_accuracy), size: agents.length };
  }
  if (!same) {
    return { ...nothing, size: agents.length };
  }
  const { single, team } = build;
  const effort = single?.cost_usd && team?.cost_usd ? team.cost_usd / single.cost_usd : null;
  return { one: countIn(single), group: countIn(team), size: build.agents?.length ?? agents.length, effort, ruleAsked: build.team_required === true };
}

const fairTest = 30;

/** A few requests can come out either way by luck. */
function early(count: Count | TestResult): string {
  return ("requests" in count ? count.requests : count.total) < fairTest ? " That is a small test, so take it as an early sign." : "";
}

export type Summary = { title: string; lead: string; compared: Comparison; group: boolean };

export function summary(domain: DomainView, builds: SwarmBuildView[], tests: EvalRunView[]): Summary {
  const compared = comparison(domain, builds);
  const group = groupWorks(domain);
  const { one, group: together } = compared;
  const count = domain.specialists?.length ?? 0;
  const latest = latestTest(tests, domain.id);
  const untested = "Not tested yet, so check their answers with care.";
  if (group) {
    const title = count === 0 ? "A new group for each request" : count === 1 ? "One specialist, one goal" : `${numberWord(count)} agents, one goal`;
    const asked = compared.ruleAsked ? " They work together because one of your rules asks for it." : "";
    if (together && one) {
      return { title, lead: `Together they got ${countText(together)}. One agent alone got ${one.right}.${early(together)}${asked}`, compared, group };
    }
    return { title, lead: (latest ? `Together they got ${countText(latest)} in the latest test.${early(latest)}` : untested) + asked, compared, group };
  }
  if (together && one) {
    if (together.right > one.right || (together.right === one.right && together.whole > one.whole)) {
      return { title: "One agent, one goal", lead: "A group did better in the test, but it is not switched on." + early(together), compared, group };
    }
    const how = together.right === one.right ? "was no better" : "did worse";
    return { title: "One agent is enough", lead: `A group ${how} on this goal, so the simpler choice is in use.${early(together)}`, compared, group };
  }
  const score = one ?? latest;
  const planned = count > 1 ? ` A group of ${count} is ready, but has to pass a test first.` : "";
  return { title: "One agent, one goal", lead: (score ? `It got ${countText(score)} in the latest test.${early(score)}` : "Not tested yet, so check its answers with care.") + planned, compared, group };
}

/** How often the goal's agents are right: the newest full test, or else the test the factory ran when it built them. */
export function currentScore(domain: DomainView, builds: SwarmBuildView[], tests: EvalRunView[]): Count | TestResult | null {
  const { one, group } = comparison(domain, builds);
  return latestTest(tests, domain.id) ?? (groupWorks(domain) ? group : one);
}

export function effortText(effort: number | null): string {
  if (effort === null) {
    return "";
  }
  if (effort < 0.75) {
    return "Costs less";
  }
  const times = Math.round(effort);
  return times > 1 ? `Costs about ${times === 2 ? "twice" : `${numberWord(times).toLowerCase()} times`} as much` : "Costs about the same";
}

/** What the factory is doing to these agents right now, or why its last try stopped. */
export function buildNews(domain: DomainView, builds: SwarmBuildView[]): string {
  const newest = builds
    .filter((item) => item.domain_id === domain.id)
    .sort((a, b) => String(b.created_at ?? "").localeCompare(String(a.created_at ?? "")))[0];
  if (newest?.status === "building") {
    return `The factory is trying to improve this. ${newest.step ?? ""}`.trim().replace(/[^.?!]$/, "$&.");
  }
  if (newest?.status === "failed") {
    return `The last try to improve this did not finish, so nothing changed: ${newest.reason || "no reason was recorded"}`;
  }
  return "";
}

export function madeBy(domain: DomainView): string {
  const agents = domain.specialists ?? [];
  const more = (domain.specialist_policy?.max_rounds ?? 0) > 1 ? " It can call in others for a single request." : "";
  const own = agents.filter((agent) => agent.created_by).length;
  if (own === 0) {
    return "These agents were set up with the goal." + more.replace("It", "The factory");
  }
  const who = own === agents.length ? "The factory created these agents." : `The factory created ${countOf(own, "of these agents", "of these agents")}.`;
  return `${who} It changes them when a test shows that helps, or when a rule asks for it.${more}`;
}
