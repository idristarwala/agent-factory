import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { ruleCount, ruleReview, ruleScore } from "./rules";

const rules = [
  { id: "r-on", statement: "Bills go to billing", source: "supplied", from: "You", state: "on", impact: { verdict: "helpful", compared: 50, right_with: 47, right_without: 43, fixed: 5, broken: 1 } },
  { id: "r-bad", statement: "Night requests are low urgency", source: "discovered", from: "Found by the factory", state: "paused", why: "It made results worse", outside: true, review: { approved: true, reason: "It follows the goal.", by: "agent:rule-review" }, impact: { verdict: "harmful", compared: 50, right_with: 42, right_without: 47, fixed: 0, broken: 5 } },
  { id: "r-wait", statement: "Refunds over $200 go to a manager", source: "discovered", from: "Found by the factory", state: "waiting", why: "It affects money", impact: { verdict: "too_early", compared: 0 } },
  { id: "r-clash", statement: "Bills go to finance", source: "feedback", from: "Feedback from Ana", state: "waiting", why: "It disagrees with another rule", conflicts_with: ["r-on"], words: "send <b>bills</b> to finance" },
  { id: "r-off", statement: "Old rule", source: "supplied", state: "off" },
  { id: "r-free", statement: "Loud requests are urgent", source: "feedback", state: "waiting", conflicts_with: ["r-bad"] },
];

function serve(path: string, role = "owner", failRules = false, reply: unknown = [], conflicts: unknown = [{ id: "r-on", other_id: "r-clash", status: "open" }], after: unknown = null) {
  window.history.replaceState({}, "", path);
  const posts: { url: string; body: unknown }[] = [];
  const routes: Record<string, unknown> = {
    "/api/auth/me": { id: "p", name: "Person", role, authorities: [role] },
    "/api/status": { counts: {} },
    "/api/domains": [{ id: "support", goal: "Sort requests" }],
    "/api/domains/support/rules": rules,
    "/api/conflicts": conflicts,
  };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?")[0];
      if (init?.method === "POST") {
        posts.push({ url, body: JSON.parse(String(init.body)) });
        if (after === "fails") {
          failRules = true;
        } else if (after) {
          routes["/api/domains/support/rules"] = after;
        }
      }
      const bad = failRules && url.endsWith("/rules") && init?.method !== "POST";
      return Promise.resolve({ ok: !bad, status: bad ? 500 : 200, statusText: "", text: async () => JSON.stringify(bad ? { error: "down" } : (init?.method === "POST" ? reply : (routes[url] ?? []))) } as Response);
    }),
  );
  render(<App />);
  return posts;
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

describe("rules", () => {
  it("lists what waits first, with source, score and count, and filters by source", async () => {
    serve("/rules");
    const user = userEvent.setup();
    const list = await screen.findByRole("region", { name: "All rules" });
    expect(within(list).getAllByRole("listitem")[0].textContent).toContain("Refunds over $200");
    expect(within(list).getByRole("button", { name: /Bills go to billing From you\. 4 more right in 50 tests\. Helpful/ })).toBeTruthy();
    expect(within(list).getByRole("button", { name: /5 more wrong in 50 tests\. Making results worse/ })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "From feedback" }));
    expect(screen.getAllByRole("listitem")).toHaveLength(2);
  });

  it("counts waiting rules as things that need a person", async () => {
    serve("/");
    expect(await screen.findByRole("button", { name: /Review 3 rules/ })).toBeTruthy();
    expect(screen.getByRole("button", { name: /Needs you 3/ })).toBeTruthy();
  });

  it("does not count waiting rules for someone who cannot decide them", async () => {
    serve("/", "expert");
    expect(await screen.findByRole("heading", { level: 1 })).toBeTruthy();
    expect(await screen.findByText("Nothing needs you right now.")).toBeTruthy();
  });

  it("pauses a rule from the list", async () => {
    const posts = serve("/rules");
    await userEvent.click(await screen.findByRole("switch", { name: /Bills go to billing/ }));
    await waitFor(() => expect(posts).toEqual([{ url: "/api/rules/r-on/pause", body: {} }]));
  });

  it("asks for a reason before turning on a harmful rule", async () => {
    const posts = serve("/rules");
    const user = userEvent.setup();
    await user.click(await screen.findByRole("switch", { name: /Night requests/ }));
    expect(await screen.findByRole("heading", { level: 1, name: "Night requests are low urgency" })).toBeTruthy();
    expect(posts).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Turn it on anyway" }));
    expect(screen.getByRole("button", { name: "Turn it on anyway" })).toBeDisabled();
    await user.type(screen.getByLabelText(/Why should your agents follow it/), "New night team");
    await user.click(screen.getByRole("button", { name: "Turn it on anyway" }));
    await waitFor(() => expect(posts).toEqual([{ url: "/api/rules/r-bad/approve", body: { reason: "New night team" } }]));
  });

  it("settles two rules that disagree, and shows people's words as text", async () => {
    const after = rules.map((rule) => (rule.id === "r-clash" ? { ...rule, state: "off" } : rule));
    const posts = serve("/rules/r-clash", "owner", false, {}, undefined, after);
    expect(await screen.findByText("“send <b>bills</b> to finance”")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
    const choice = screen.getByRole("region", { name: "Choose one rule" });
    await userEvent.click(within(choice).getByRole("button", { name: /Bills go to billing/ }));
    await waitFor(() => expect(posts[0]).toMatchObject({ url: "/api/conflicts/r-on/settle", body: { winner: "r-on" } }));
    expect((await screen.findByRole("status")).textContent).toBe("Saved. Your agents follow the rule you chose, and not the other one.");
  });

  it("does not claim a choice took effect when the rules did not change", async () => {
    serve("/rules/r-clash");
    const choice = await screen.findByRole("region", { name: "Choose one rule" });
    await userEvent.click(within(choice).getByRole("button", { name: /Bills go to billing/ }));
    expect((await screen.findByRole("status")).textContent).toContain("has not changed what your agents follow yet");
  });

  it("asks to pause the other rule when no open disagreement covers this pair", async () => {
    serve("/rules/r-clash", "owner", false, [], [{ id: "r-clash", other_id: "r-bad", status: "open" }]);
    const first = await screen.findByRole("region", { name: "Rules to pause first" });
    expect(screen.queryByRole("region", { name: "Choose one rule" })).toBeNull();
    await userEvent.click(within(first).getByRole("button", { name: /Bills go to billing/ }));
    expect(await screen.findByRole("button", { name: "Pause this rule" })).toBeTruthy();
  });

  it("trusts the saved rule, not a failed refresh", async () => {
    serve("/rules/r-wait", "owner", false, { ...rules[2], state: "on" }, [], "fails");
    await userEvent.click(await screen.findByRole("button", { name: "Approve" }));
    expect((await screen.findByRole("status")).textContent).toBe("This rule is on.");
    expect(screen.getByRole("alert").textContent).toContain("could not be loaded");
  });

  it("does not guess the result of a choice when the refresh failed", async () => {
    serve("/rules/r-clash", "owner", false, {}, undefined, "fails");
    const choice = await screen.findByRole("region", { name: "Choose one rule" });
    await userEvent.click(within(choice).getByRole("button", { name: /Bills go to finance/ }));
    expect((await screen.findByRole("status")).textContent).toContain("could not refresh");
  });

  it("says so when a new rule is saved but held back", async () => {
    const posts = serve("/rules", "owner", false, rules[3]);
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Add a rule" }));
    await user.type(screen.getByLabelText(/What should your agents always do/), "Bills go to finance");
    await user.click(screen.getByRole("button", { name: "Save rule" }));
    expect((await screen.findByRole("status")).textContent).toBe("Saved, but your agents do not follow it yet. It disagrees with another rule.");
    expect(posts).toEqual([{ url: "/api/domains/support/rules", body: { statement: "Bills go to finance" } }]);
  });

  it("does not offer to turn on a rule that is off for good", async () => {
    serve("/rules/r-off");
    expect(await screen.findByText(/cannot be turned back on/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Turn it back on" })).toBeNull();
  });

  it("offers a plain approval once the other rule is no longer on", async () => {
    serve("/rules/r-free");
    expect(await screen.findByRole("button", { name: "Approve" })).toBeTruthy();
    expect(screen.queryByRole("region", { name: "Choose one rule" })).toBeNull();
  });

  it("lets a person keep a waiting rule off", async () => {
    const posts = serve("/rules/r-wait", "owner", false, { ...rules[2], state: "paused" });
    await userEvent.click(await screen.findByRole("button", { name: "Keep this rule off" }));
    await waitFor(() => expect(posts).toEqual([{ url: "/api/rules/r-wait/pause", body: {} }]));
  });

  it("lets others read rules but not change them", async () => {
    serve("/rules/r-wait", "clerk");
    expect(await screen.findByText("Only an owner can change rules.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Approve" })).toBeNull();
  });

  it("does not call the list empty when it failed to load", async () => {
    serve("/rules", "owner", true);
    expect((await screen.findByRole("alert")).textContent).toContain("could not be loaded");
    expect(screen.queryByText(/There are no rules yet/)).toBeNull();
  });

  it("shows who decided about a rule and that it rests on outside information", async () => {
    serve("/rules/r-bad");
    expect(await screen.findByText("An agent approved it: It follows the goal.")).toBeTruthy();
    expect(screen.getByText("Information from outside the factory")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Turn it on anyway" })).toBeTruthy();
    expect(ruleReview({ review: { approved: false, reason: "It favors one customer" } })).toBe("An agent refused it: It favors one customer");
    expect(ruleReview({ state: "on", review: { approved: false, reason: "It favors one customer" } })).toBe("A person switched it on. Before that, an agent refused it: It favors one customer");
    expect(ruleReview({ state: "on", confirmed_by: "ana", confirmed_why: "New night team", review: { approved: true, reason: "It follows the goal." } })).toBe("A person switched it on: New night team. Before that, an agent approved it: It follows the goal.");
    expect(ruleReview({ state: "on", confirmed_by: "ana" })).toBe("A person switched it on.");
    expect(ruleReview({})).toBe("");
  });

  it("never scores a rule that was not compared", () => {
    expect(ruleScore({ impact: { verdict: "helpful", compared: 0 } }).label).toBe("Not measured yet");
    expect(ruleCount({})).toBe("");
  });
});
