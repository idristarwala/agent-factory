import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { agentJob, buildNews, comparison, effortText, groupWorks, madeBy, summary } from "./agents";

const agents = [
  { id: "request-reader", role: "Finds what the customer wants", prompt: "Read the request. Say what they want.", reports: "finding", created_by: "steward" },
  { id: "urgency-judge", role: "urgency-judge", prompt: "Decide how fast to reply. Use the rules.", reports: "finding", created_by: "steward" },
];
const team = { id: "support", goal: "Sort requests", execution_mode: "practice", team_mode: "specialists", specialists: agents, baseline_gate: { status: "passed" } };
const single = { id: "support", goal: "Sort requests", execution_mode: "live", team_mode: "single" };
const build = {
  id: "b1",
  domain_id: "support",
  status: "ready",
  reason: "the team got 47 of 50",
  agents,
  single: { correct: 41, total: 50, cost_usd: 0.1 },
  team: { correct: 47, total: 50, cost_usd: 0.3 },
  created_at: "2026-01-01",
  finished_at: "2026-01-02",
};
const traces = [
  { id: "t1", case_id: "c1", created_at: "2026-01-01", runs: [{ id: "r1", role: "Finds what the customer wants", status: "completed", finding: "Wants a refund" }] },
  { id: "t2", case_id: "c2", created_at: "2026-01-02", runs: [{ id: "r2", role: "Finds what the customer wants", status: "budget_exhausted" }, { id: "r3", role: "urgency-judge", status: "completed", finding: "NOT_URGENT" }] },
];

function serve(path: string, domains: unknown[], builds: unknown = [build], tests: unknown = [], more: Record<string, unknown> = {}) {
  window.history.replaceState({}, "", path);
  const routes: Record<string, unknown> = {
    "/api/auth/me": { id: "p", name: "Person", role: "owner", authorities: ["owner"] },
    "/api/status": { counts: {} },
    "/api/domains": domains,
    "/api/swarms/builds": builds,
    "/api/specialists": traces,
    "/api/evaluations": tests,
    ...more,
  };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL) => {
      const url = String(input).split("?")[0];
      const bad = routes[url] === "fails";
      return Promise.resolve({ ok: !bad, status: bad ? 500 : 200, statusText: "", text: async () => JSON.stringify(bad ? { error: "down" } : (routes[url] ?? [])) } as Response);
    }),
  );
  render(<App />);
  return routes;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

describe("agents screen", () => {
  it("shows who works on the goal and how a group compared with one agent", async () => {
    serve("/agents", [team]);
    expect(await screen.findByRole("heading", { level: 1, name: "Two agents, one goal" })).toBeTruthy();
    expect(screen.getByText("Together they got 47 of 50 right. One agent alone got 41.")).toBeTruthy();
    const list = screen.getByRole("list", { name: "Agents at work" });
    expect(within(list).getByRole("button", { name: "Request reader Finds what the customer wants" })).toBeTruthy();
    expect(within(list).getByRole("button", { name: "Urgency judge Decide how fast to reply." })).toBeTruthy();
    expect(screen.getByText(/The factory created these agents\..*practice only/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Agents" })).toHaveAttribute("aria-current", "page");
  });

  it("shows what a goal spent and lets an owner lift the limit on purpose", async () => {
    const spending = { domain_id: "support", spending_limit: 25, unlimited_spending: false, spent_usd: 3.2 };
    const routes = serve("/agents", [team], undefined, undefined, { "/api/domains/support/spending": spending });
    const user = userEvent.setup();
    const section = await screen.findByRole("region", { name: "Spending" });
    expect(section).toHaveTextContent("$3.20 of $25.00");
    await user.click(within(section).getByRole("button", { name: "Change limit" }));
    expect(within(section).getByLabelText(/Limit in dollars/)).toHaveValue(25);
    await user.click(within(section).getByRole("switch", { name: /No spending limit.*Nothing will stop your agents/ }));
    expect(within(section).queryByLabelText(/Limit in dollars/)).toBeNull();
    routes["/api/domains/support/spending"] = { ...spending, spending_limit: 0, unlimited_spending: true };
    await user.click(within(section).getByRole("button", { name: "Save" }));
    await waitFor(() => expect(section).toHaveTextContent("$3.20 so far. There is no limit."));
  });

  it("opens one agent with its instructions and its own latest work", async () => {
    serve("/agents", [team]);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: /Request reader/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "Request reader" })).toHaveFocus();
    expect(window.location.pathname).toBe("/agents/support/request-reader");
    expect(screen.getByText("Read the request. Say what they want.")).toBeTruthy();
    const work = await screen.findByRole("region", { name: "Its latest work" });
    expect((await within(work).findAllByRole("listitem")).map((item) => item.querySelector(".row-title")?.textContent)).toEqual(["Stopped at its limit before it finished", "Wants a refund"]);
    await user.click(screen.getByRole("button", { name: "Back to Agents" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Two agents, one goal" })).toBeTruthy();
  });

  it("puts a finding stored as a code into words", async () => {
    serve("/agents/support/urgency-judge", [team]);
    expect(await screen.findByRole("button", { name: /^Not urgent/ })).toBeTruthy();
  });

  it("explains why one agent is enough", async () => {
    serve("/agents", [single], [{ ...build, team: { correct: 41, total: 50, cost_usd: 0.3 } }]);
    expect(await screen.findByRole("heading", { level: 1, name: "One agent is enough" })).toBeTruthy();
    const list = screen.getByRole("list", { name: "One agent or a group" });
    expect(within(list).getAllByRole("listitem").map((item) => item.textContent)).toEqual([
      "One agent In use 41 of 50 right",
      "A group of two agents Costs about three times as much 41 of 50 right",
    ]);
  });

  it("does not call agents untested when the results could not be loaded", async () => {
    serve("/agents", [team], "fails");
    expect(await screen.findByRole("alert")).toHaveTextContent("Some test results could not be loaded.");
    expect(screen.queryByText(/Not tested yet/)).toBeNull();
    expect(screen.getByRole("button", { name: /Request reader/ })).toBeTruthy();
  });

  it("loads the test results again when asked", async () => {
    const routes = serve("/agents", [team], [], "fails");
    expect(await screen.findByText("Test results could not be loaded.")).toBeTruthy();
    routes["/api/evaluations"] = [{ domain_id: "support", created_at: "2026-01-01", scorecard: { total_cases: 40, exact_match_rate: 0.9 } }];
    await userEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByText("Together they got 36 of 40 right in the latest test.")).toBeTruthy();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("names each goal when there are several, and says when an agent is gone", async () => {
    serve("/agents", [team, { id: "other", goal: "Group products" }]);
    expect(await screen.findByRole("heading", { level: 1, name: "Agents" })).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "Group products" })).getByText(/One agent, one goal\. Not tested yet/)).toBeTruthy();
    cleanup();
    serve("/agents/support/old", [team]);
    expect(await screen.findByRole("heading", { level: 1, name: "This agent is no longer here" })).toBeTruthy();
  });
});

describe("what a goal's agents are doing", () => {
  it("counts a group as working only after it passed its test", () => {
    expect(groupWorks(team)).toBe(true);
    expect(groupWorks({ ...team, baseline_gate: { status: "failed" } })).toBe(false);
    expect(groupWorks({ ...team, baseline_gate: null })).toBe(false);
    expect(groupWorks({ ...team, baseline_gate: null, specialist_policy: { require_baseline_gate: false } })).toBe(true);
    expect(summary({ ...team, baseline_gate: null }, [], []).lead).toContain("A group of 2 is ready, but has to pass a test first.");
  });

  it("uses only results that belong to the design in use", () => {
    const rejected = { ...build, id: "b2", created_at: "2026-02-01", reason: "unchanged: no new design did better", team: { correct: 10, total: 50 } };
    expect(comparison(team, [rejected, build]).group?.right).toBe(47);
    const others = { ...team, specialists: [{ id: "someone-else" }] };
    expect(comparison(others, [build]).group).toBeNull();
    // A group chosen per request is not the fixed group that was tested.
    expect(comparison({ ...team, specialists: [] }, [{ ...build, team_kept: true }]).group).toBeNull();
    expect(comparison(single, [{ ...build, team_kept: false }]).one?.right).toBe(41);
    const retested = { ...team, baseline_gate: { status: "passed", case_count: 20, single_accuracy: 0.5, specialist_accuracy: 0.75, evaluated_at: "2026-03-01" } };
    expect(summary(retested, [build], []).lead).toBe("Together they got 15 of 20 right. One agent alone got 10. That is a small test, so take it as an early sign.");
  });

  it("says so when a group did better or worse but is not in use, or a rule asked for it", () => {
    expect(summary(single, [build], []).lead).toBe("A group did better in the test, but it is not switched on.");
    expect(summary(single, [{ ...build, team: { correct: 30, total: 50 } }], []).lead).toContain("did worse");
    expect(summary(team, [{ ...build, team_required: true }], []).lead).toContain("one of your rules asks for it");
  });

  it("compares answers with several parts part by part", () => {
    const parts = { ...build, single: { correct: 5, total: 10, fields: 40, fields_correct: 30 }, team: { correct: 5, total: 10, fields: 40, fields_correct: 35 } };
    expect(summary(team, [parts], []).lead).toBe("Together they got 35 of 40 details right. One agent alone got 30. That is a small test, so take it as an early sign.");
  });

  it("settles a tie on details by whole answers", () => {
    const tie = (whole: number) => ({ correct: whole, total: 10, fields: 40, fields_correct: 30 });
    expect(summary(single, [{ ...build, single: tie(5), team: tie(7) }], []).lead).toContain("A group did better");
  });

  it("reports a running or stopped improvement, and rough cost", () => {
    expect(buildNews(team, [{ ...build, status: "building", step: "Trying design 1" }])).toBe("The factory is trying to improve this. Trying design 1.");
    expect(buildNews(team, [{ ...build, status: "failed", reason: "no money left" }])).toContain("nothing changed: no money left");
    expect(buildNews(team, [build])).toBe("");
    expect(buildNews(team, [{ ...build, status: "failed", reason: "" }])).toContain("no reason was recorded");
    expect(effortText(0.4)).toBe("Costs less");
    expect([effortText(null), effortText(1.2), effortText(2), effortText(3.4)]).toEqual(["", "Costs about the same", "Costs about twice as much", "Costs about three times as much"]);
    expect(agentJob({ id: "a", role: "checks non-faulty items" })).toBe("Checks non-faulty items");
    expect(madeBy({ specialists: agents, specialist_policy: { max_rounds: 2 } })).toContain("It can call in others for a single request.");
    expect(agentJob({ id: "a", prompt: "Look. Then act." })).toBe("Look.");
  });
});
