import type { DomainView, EvalRunView, EvidenceFact, ExplainView, Row } from "./types";

/** Turns a stored name such as `sale_price` into words a person would use. */
export function plainName(raw: unknown): string {
  const words = String(raw ?? "")
    .replace(/[_-]+/g, " ")
    .trim();
  return words ? words.charAt(0).toUpperCase() + words.slice(1) : "";
}

/** Turns a stored answer such as `returns:high` into "Returns, high". */
export function plainAnswer(value: unknown): string {
  if (value == null || value === "") {
    return "No answer";
  }
  if (value === "person") {
    return "A person should decide";
  }
  if (value === "cannot_answer") {
    return "There is not enough to answer";
  }
  if (typeof value === "boolean") {
    return value ? "Yes" : "No";
  }
  if (typeof value === "string") {
    return plainName(value.replace(/:(?=\S)/g, ", "));
  }
  return plainValue(value);
}

export function plainValue(value: unknown): string {
  if (value == null) {
    return "Nothing";
  }
  if (Array.isArray(value)) {
    return value.length === 0 ? "Nothing" : value.map(plainValue).join("; ");
  }
  if (typeof value === "object") {
    const entries = Object.entries(value as Row);
    return entries.length === 0
      ? "Nothing"
      : entries.map(([key, item]) => `${plainName(key).toLowerCase()} ${plainValue(item)}`).join(", ");
  }
  return String(value);
}

const requestNames = ["text", "message", "request", "body", "question", "description"];

/** The words the customer or colleague wrote, when a case has them. */
export function requestFact(evidence: EvidenceFact[] | undefined): EvidenceFact | undefined {
  return (evidence ?? []).find(
    (fact) => fact.status === "present" && typeof fact.value === "string" && requestNames.includes(String(fact.name ?? "").toLowerCase()),
  );
}

export function requestTitle(detail: ExplainView | null | undefined): string {
  const fact = requestFact(detail?.evidence);
  if (fact) {
    return String(fact.value);
  }
  const members = detail?.case?.members ?? [];
  const kind = plainName(detail?.case?.kind);
  return [kind, members.join(", ")].filter(Boolean).join(" ");
}

/** One line per fact. The four evidence states always read differently. */
export function evidenceLine(fact: EvidenceFact): string {
  switch (fact.status) {
    case "present":
      return plainValue(fact.value);
    case "absent":
      return "We looked, and it is not there.";
    case "unknown":
      return "We could not tell.";
    case "failed":
      return "We could not check this. The lookup failed.";
    default:
      return "This was not recorded.";
  }
}

export function suggestionLead(doubt: unknown): string {
  if (typeof doubt !== "number" || !Number.isFinite(doubt)) {
    return "Your agents suggest";
  }
  if (doubt <= 0.2) {
    return "Your agents are fairly sure it is";
  }
  if (doubt <= 0.5) {
    return "Your agents suggest, but are not sure";
  }
  return "Your agents are unsure. Their best guess is";
}

export function isPractice(domain: DomainView): boolean {
  return domain.execution_mode === "practice" || domain.execution_mode === "shadow";
}

export type TestResult = { right: number; total: number };

/** The newest test of a goal, as a count. Null means it has not been tested. */
export function latestTest(runs: EvalRunView[], domainId: unknown): TestResult | null {
  const mine = runs
    .filter((run) => run.domain_id === domainId)
    .sort((a, b) => String(b.created_at ?? "").localeCompare(String(a.created_at ?? "")));
  for (const run of mine) {
    const total = Number(run.scorecard?.total_cases);
    const rate = Number(run.scorecard?.exact_match_rate ?? NaN);
    if (Number.isFinite(rate) && total > 0) {
      return { right: Math.round(rate * total), total };
    }
  }
  return null;
}

export function countOf(count: number, one: string, many = `${one}s`): string {
  return `${count} ${count === 1 ? one : many}`;
}
