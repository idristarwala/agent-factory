/** One page under Findings. A new search has no id. */
export type FindingsPlace = { section: "finding" | "search" | "test" | "change" | "new"; id: string };

export type RouteMatch =
  | { kind: "findings"; place: FindingsPlace }
  | { kind: "home" }
  | { kind: "proposal"; domainId: string; proposalId: string }
  | { kind: "answer"; proposalId: string }
  | { kind: "rule"; ruleId: string }
  | { kind: "agent"; domainId: string; agentId: string }
  | { kind: "build"; buildId: string }
  | { kind: "case"; caseId: string }
  | { kind: "lesson"; lessonId: string }
  | { kind: "pattern"; patternId: string }
  | { kind: "tab"; tab: string };

export function parseRoute(pathname: string): RouteMatch {
  const path = pathname.replace(/\/+$/, "") || "/";
  const proposal = path.match(/^\/domains\/([^/]+)\/proposals\/([^/]+)$/);
  if (proposal) {
    return { kind: "proposal", domainId: decodeURIComponent(proposal[1]), proposalId: decodeURIComponent(proposal[2]) };
  }
  const answer = path.match(/^\/needs-you\/([^/]+)$/);
  if (answer) {
    return { kind: "answer", proposalId: decodeURIComponent(answer[1]) };
  }
  const rule = path.match(/^\/rules\/([^/]+)$/);
  if (rule) {
    return { kind: "rule", ruleId: decodeURIComponent(rule[1]) };
  }
  const agent = path.match(/^\/agents\/([^/]+)\/([^/]+)$/);
  if (agent) {
    return { kind: "agent", domainId: decodeURIComponent(agent[1]), agentId: decodeURIComponent(agent[2]) };
  }
  const build = path.match(/^\/builds\/([^/]+)$/);
  if (build) {
    return { kind: "build", buildId: decodeURIComponent(build[1]) };
  }
  if (path === "/findings/new") {
    return { kind: "findings", place: { section: "new", id: "" } };
  }
  const place = path.match(/^\/findings\/(finding|search|test|change)\/([^/]+)$/);
  if (place) {
    return { kind: "findings", place: { section: place[1] as FindingsPlace["section"], id: decodeURIComponent(place[2]) } };
  }
  const caseMatch = path.match(/^\/cases\/([^/]+)$/);
  if (caseMatch) {
    return { kind: "case", caseId: decodeURIComponent(caseMatch[1]) };
  }
  const lesson = path.match(/^\/lessons\/([^/]+)$/);
  if (lesson) {
    return { kind: "lesson", lessonId: decodeURIComponent(lesson[1]) };
  }
  const pattern = path.match(/^\/patterns\/([^/]+)$/);
  if (pattern) {
    return { kind: "pattern", patternId: decodeURIComponent(pattern[1]) };
  }
  const tab = path.match(/^\/([a-z0-9-]+)$/);
  if (tab && tab[1] !== "cases" && tab[1] !== "lessons") {
    return { kind: "tab", tab: tab[1] };
  }
  if (path === "/cases") {
    return { kind: "tab", tab: "cases" };
  }
  if (path === "/lessons") {
    return { kind: "tab", tab: "lessons" };
  }
  if (path === "/patterns") {
    return { kind: "tab", tab: "patterns" };
  }
  return { kind: "home" };
}

export function proposalPath(domainId: string, proposalId: string): string {
  return `/domains/${encodeURIComponent(domainId)}/proposals/${encodeURIComponent(proposalId)}`;
}

export function answerPath(proposalId: string): string {
  return `/needs-you/${encodeURIComponent(proposalId)}`;
}

export function rulePath(ruleId: string): string {
  return `/rules/${encodeURIComponent(ruleId)}`;
}

export function agentPath(domainId: string, agentId: string): string {
  return `/agents/${encodeURIComponent(domainId)}/${encodeURIComponent(agentId)}`;
}

export function buildPath(buildId: string): string {
  return `/builds/${encodeURIComponent(buildId)}`;
}

export function findingsPath(place: FindingsPlace | null): string {
  if (!place) {
    return "/findings";
  }
  return place.section === "new" ? "/findings/new" : `/findings/${place.section}/${encodeURIComponent(place.id)}`;
}

export function casePath(caseId: string): string {
  return `/cases/${encodeURIComponent(caseId)}`;
}

export function lessonPath(lessonId: string): string {
  return `/lessons/${encodeURIComponent(lessonId)}`;
}

export function patternPath(patternId: string): string {
  return `/patterns/${encodeURIComponent(patternId)}`;
}

export function navigateTo(path: string) {
  if (window.location.pathname !== path) {
    window.history.pushState({}, "", path);
  }
  window.dispatchEvent(new PopStateEvent("popstate"));
}
