import { plainName } from "./plain";

export type RuleImpact = {
  verdict?: string;
  compared?: number;
  right_with?: number;
  right_without?: number;
  fixed?: number;
  broken?: number;
  error?: string;
  measured_at?: string;
};

export type RuleRef = { id?: string; statement?: string; source?: string; from?: string };

export type Rule = RuleRef & {
  domain_id?: string;
  state?: string;
  why?: string;
  words?: string;
  about?: string;
  conflicts_with?: string[];
  approved_by?: string;
  /** The person who decided that the rule should be on, and the reason they gave. */
  confirmed_by?: string;
  confirmed_why?: string;
  outside?: boolean;
  review?: { approved?: boolean; reason?: string; by?: string; at?: string };
  impact?: RuleImpact;
  created_at?: string;
};

export const ruleSources = [
  { id: "supplied", label: "From you" },
  { id: "discovered", label: "Found by the factory" },
  { id: "feedback", label: "From feedback" },
];

/** The short label used in lists. */
export function ruleSource(rule: RuleRef): string {
  return ruleSources.find((item) => item.id === rule.source)?.label ?? "Source not recorded";
}

/** Who or what the rule came from, for the rule's own page. */
export function ruleFrom(rule: RuleRef): string {
  return rule.from || ruleSource(rule);
}

/** Who decided about the rule and why: a person, whose word counts most, or the reviewing agent. */
export function ruleReview(rule: Rule): string {
  const reason = (rule.review?.reason ?? "").trim();
  const agent = reason ? `n agent ${rule.review?.approved ? "approved" : "refused"} it: ${reason}` : "";
  if (rule.state === "on" && (rule.confirmed_by || (reason && !rule.review?.approved))) {
    const why = (rule.confirmed_why ?? "").trim();
    return `A person switched it on${why ? `: ${why}` : ""}${/[.!?]$/.test(why) ? "" : "."}${agent && ` Before that, a${agent}`}`;
  }
  return agent && `A${agent}`;
}

/** Null until the rule has been compared on at least one finished request. */
export function measured(rule: Rule): RuleImpact | null {
  return (rule.impact?.compared ?? 0) > 0 ? (rule.impact as RuleImpact) : null;
}

export type Score = { label: string; tone: "good" | "bad" | "plain" };

export function ruleScore(rule: Rule): Score {
  const impact = measured(rule);
  if (!impact) {
    return { label: "Not measured yet", tone: "plain" };
  }
  switch (impact.verdict) {
    case "helpful":
      return { label: "Helpful", tone: "good" };
    case "harmful":
      return { label: "Making results worse", tone: "bad" };
    case "neutral":
      return { label: "No real difference", tone: "plain" };
    case "too_early":
      return { label: "Too early to tell", tone: "plain" };
    default:
      return { label: plainName(impact.verdict) || "Not measured yet", tone: "plain" };
  }
}

export function ruleCount(rule: Rule): string {
  const impact = measured(rule);
  if (!impact) {
    return "";
  }
  const change = (impact.right_with ?? 0) - (impact.right_without ?? 0);
  const tests = `${impact.compared} ${impact.compared === 1 ? "test" : "tests"}`;
  if (change === 0) {
    return `Same score with or without it in ${tests}.`;
  }
  return `${Math.abs(change)} ${change > 0 ? "more right" : "more wrong"} in ${tests}.`;
}

export function ruleState(rule: Rule): string {
  switch (rule.state) {
    case "on":
      return "On";
    case "testing":
      return "Being tested";
    case "waiting":
      return "Waiting for you";
    case "paused":
      return "Paused";
    case "off":
      return "Off for good";
    default:
      return plainName(rule.state) || "Not recorded";
  }
}

/** The server explains itself in lower case with no full stop. */
export function ruleWhy(rule: Rule): string {
  const why = (rule.why ?? "").trim();
  return why ? `${why[0].toUpperCase()}${why.slice(1)}${/[.?!]$/.test(why) ? "" : "."}` : "";
}

/** The rules in use that this waiting rule disagrees with. */
export function rivals(rule: Rule, rules: Rule[]): Rule[] {
  return rule.state === "waiting" ? rules.filter((item) => item.state === "on" && rule.conflicts_with?.includes(String(item.id))) : [];
}

/** A stored disagreement between two rules. Its id is not always the waiting rule's. */
export type RuleConflict = { id?: string; other_id?: string; status?: string };

/** The open disagreement between exactly these two rules, which is the only one the server can settle for them. */
export function openConflict(conflicts: RuleConflict[], a: Rule, b: Rule): RuleConflict | undefined {
  return conflicts.find((item) => item.status === "open" && ((item.id === a.id && item.other_id === b.id) || (item.id === b.id && item.other_id === a.id)));
}

export function isHarmful(rule: Rule): boolean {
  return rule.impact?.verdict === "harmful";
}
