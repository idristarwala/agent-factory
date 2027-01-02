import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { amountOf, changeState, findingState, impactRange, impactWords, resultWords, searchState, titleOf } from "./findings";

const readout = { verdict: "raised", lift: { estimate: 4, low: 2, high: 6 }, lift_percent: 8, lift_percent_low: 4, lift_percent_high: 12, counterfactual: 50, treated_during: 54, treated_units: 4, control_units: 4 };

const findings = [
  { id: "f-1", domain_id: "shop", investigation_id: "inv-1", summary: "Store 4 sells coffee below cost", scope: { store_id: "4" }, measure: "gross_margin", validation_status: "supports", confirmed: true, impact: { currency: "USD", material: true, amount: { expected: -12431, low: -15000, high: -9000 } } },
  { id: "f-2", domain_id: "shop", mechanism: "stock_out", scope: { region: "west" }, confirmed: true, impact: { reason: "impact unknown: no unit cost", missing: ["unit_cost"] } },
  { id: "f-3", domain_id: "shop", mechanism: "price_drop", validation_status: "failed" },
];
const change = {
  id: "c-1",
  domain_id: "shop",
  finding_id: "f-1",
  status: "waiting_for_person",
  reason: "the goal asks a person first",
  input: { name: "Raise the coffee price", target: "price_list", content: { new_price: 4.5 }, measure: { column: "margin", unit: "store_id", higher_is_better: true } },
  value: { profit_usd: 9000, cost_usd: 200 },
  groups: { canary: ["4", "7"], control: ["1", "2"], rest: ["5", "6", "8"] },
  stages: [] as unknown[],
};
const base: Record<string, unknown> = {
  "/api/status": { counts: {}, provider: "router" },
  "/api/domains": [{ id: "shop", goal: "Earn more per store" }],
  "/api/patterns": findings,
  "/api/rollouts": [change],
  "/api/outcomes/experiments": [{ id: "t-1", domain_id: "shop", finding_id: "f-1", spec: { kind: "matched_pairs", outcome: "margin" }, readout, verified: true, higher_is_better: true }],
  "/api/data-requests": [{ id: "d-1", investigation_id: "inv-1", needed: "supplier prices", hypothesis: "the supplier got dearer" }],
  "/api/investigations": [{ id: "inv-1", domain_id: "shop", question: "Where do we lose money?", status: "running" }],
  "/api/investigations/inv-1/tree": {
    governance_mode: "human_governed",
    spending: { cost_usd: 1.5, max_cost_usd: 5, tokens: 12000, max_tokens: 0 },
    ideas: [
      { id: "i-1", parent_ids: [], statement: "Coffee is priced too low", status: "supported", cost_usd: 0.4, debate: [{ kind: "challenge", body: "it could be the season" }, { kind: "falsification", error: "the query failed" }] },
      { id: "i-2", parent_ids: ["i-1"], statement: "Only in store 4", status: "supported", debate: [] },
      { id: "i-3", parent_ids: [], statement: "Theft", status: "rejected", debate: [] },
      { id: "i-4", parent_ids: [], statement: "Weather", status: "something_new", debate: [] },
    ],
  },
};

function serve(path: string, { role = "owner", over = {}, broken = [], reply = {} }: { role?: string; over?: Record<string, unknown>; broken?: string[]; reply?: unknown } = {}) {
  window.history.replaceState({}, "", path);
  const posts: { url: string; body: unknown }[] = [];
  const routes: Record<string, unknown> = { ...base, "/api/auth/me": { id: "p", name: "Person", role, authorities: [role] }, ...over };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?")[0];
      const post = init?.method === "POST";
      if (post) {
        posts.push({ url, body: JSON.parse(String(init.body)) });
      }
      const bad = broken.includes(url);
      return Promise.resolve({ ok: !bad, status: bad ? 500 : 200, statusText: "", text: async () => JSON.stringify(bad ? { error: "down" } : post ? reply : (routes[url] ?? [])) } as Response);
    }),
  );
  render(<App />);
  return posts;
}

const nothing = Object.fromEntries(["/api/patterns", "/api/rollouts", "/api/outcomes/experiments", "/api/data-requests", "/api/investigations"].map((path) => [path, []]));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

describe("findings list", () => {
  it("opens from the menu and shows money, changes, tests and wanted data", async () => {
    serve("/");
    const user = userEvent.setup();
    await user.click(within(await screen.findByRole("navigation", { name: "Main" })).getByRole("button", { name: "Findings" }));
    const found = await screen.findByRole("region", { name: "Found, most important first" });
    const rows = within(found).getAllByRole("listitem");
    expect(rows).toHaveLength(2);
    expect(rows[0].textContent).toContain("Store 4 sells coffee below cost");
    expect(rows[0].textContent).toContain("Costs about $12,400");
    expect(rows[1].textContent).toContain("Stock out in region west");
    expect(rows[1].textContent).toContain("Value not known");
    expect(within(screen.getByRole("region", { name: "Changes" })).getByText("Waiting for a decision")).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "Tests" })).getByText("Margin went up by 8%")).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "Searches" })).getByText("Looking now")).toBeTruthy();
    expect(screen.getByText("Supplier prices.")).toBeTruthy();
    expect(screen.getByText("1 idea that did not hold up or is not confirmed")).toBeTruthy();
  });

  it("explains itself when there is nothing yet", async () => {
    serve("/findings", { over: nothing });
    expect(await screen.findByText("Nothing has been looked into yet.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Look for problems" })).toBeTruthy();
  });

  it("names what could not be loaded instead of showing it as empty", async () => {
    serve("/findings", { over: nothing, broken: ["/api/patterns", "/api/rollouts"] });
    expect((await screen.findByText(/Some things could not be loaded: findings, changes/)).textContent).toContain("There may be more");
    expect(screen.queryByText("Nothing has been looked into yet.")).toBeNull();
  });

  it("stays out of a clerk's menu", async () => {
    serve("/", { role: "clerk" });
    const menu = await screen.findByRole("navigation", { name: "Main" });
    expect(within(menu).queryByRole("button", { name: "Findings" })).toBeNull();
  });
});

describe("one finding, test or search", () => {
  it("shows what a finding is worth and what was done about it", async () => {
    serve("/findings/finding/f-1");
    expect(await screen.findByRole("heading", { name: "Store 4 sells coffee below cost" })).toBeTruthy();
    expect(screen.getByText(/Most likely between \$9,000 and \$15,000/)).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "What was done about it" })).getAllByRole("listitem")).toHaveLength(2);
  });

  it("still opens a finding after a change was proposed for it", async () => {
    serve("/findings/finding/f-1", { over: { "/api/patterns": [{ ...findings[0], id: "fnd_f-1" }] } });
    expect(await screen.findByRole("heading", { name: "Store 4 sells coffee below cost" })).toBeTruthy();
  });

  it("says what is missing when a finding has no value", async () => {
    serve("/findings/finding/f-2");
    expect(await screen.findByText("To work it out, your agents need: unit cost.")).toBeTruthy();
  });

  it("shows a test with and without the change", async () => {
    serve("/findings/test/t-1");
    const pair = await screen.findByRole("region", { name: "With and without the change" });
    expect(within(pair).getByText("50")).toBeTruthy();
    expect(within(pair).getByText("54")).toBeTruthy();
    expect(screen.getByText(/between \+4% and \+12%/)).toBeTruthy();
  });

  it("shows ideas, arguments, cost and who decides, and can be stopped", async () => {
    const posts = serve("/findings/search/inv-1");
    const user = userEvent.setup();
    const held = await screen.findByRole("region", { name: "Held up" });
    expect(within(held).getByText("Coffee is priced too low")).toBeTruthy();
    expect(within(held).getByText("Only in store 4")).toBeTruthy();
    expect(within(held).getByText(/it could be the season/i)).toBeTruthy();
    expect(within(held).getByText("A check that did not run:")).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "Ruled out" })).getByText("Theft")).toBeTruthy();
    expect(within(screen.getByRole("region", { name: "Could not be settled" })).getByText("Weather")).toBeTruthy();
    expect(screen.getByText("$1.50 of $5.00")).toBeTruthy();
    expect(screen.getByText("12,000")).toBeTruthy();
    expect(screen.getByText("A person decides every change.")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Stop looking" }));
    await waitFor(() => expect(posts.map((post) => post.url)).toEqual(["/api/investigations/inv-1/cancel"]));
  });

  it("says so when the ideas cannot be loaded", async () => {
    serve("/findings/search/inv-1", { broken: ["/api/investigations/inv-1/tree"] });
    expect(await screen.findByText("The ideas your agents had could not be loaded.")).toBeTruthy();
  });

  it("says so when the page is gone", async () => {
    serve("/findings/test/other");
    expect(await screen.findByRole("heading", { name: "This is no longer here" })).toBeTruthy();
  });
});

describe("deciding on a change", () => {
  it("counts under Needs you and can be approved", async () => {
    const posts = serve("/needs-you");
    const user = userEvent.setup();
    expect(await screen.findByRole("button", { name: /Needs you 1/ })).toBeTruthy();
    await user.click(within(screen.getByRole("region", { name: "Changes waiting for you" })).getByRole("button", { name: /Raise the coffee price/ }));
    expect(await screen.findByText(/Yes sends the change to 2 stores and nowhere else/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Yes, try it" }));
    await waitFor(() => expect(posts).toEqual([{ url: "/api/rollouts/c-1/start", body: {} }]));
  });

  it("can be turned down", async () => {
    const posts = serve("/findings/change/c-1");
    await userEvent.setup().click(await screen.findByRole("button", { name: "No, do not try this" }));
    await waitFor(() => expect(posts).toEqual([{ url: "/api/rollouts/c-1/stop", body: { reason: "turned down by a person" } }]));
  });

  it("asks before it undoes a change", async () => {
    const posts = serve("/findings/change/c-1", { over: { "/api/rollouts": [{ ...change, status: "canary", stages: [{ name: "canary", started_at: "2026-12-01" }] }] } });
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: "Undo this change" }));
    expect(posts).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Yes, undo it" }));
    await waitFor(() => expect(posts[0].url).toBe("/api/rollouts/c-1/stop"));
  });

  it("says when yes sends nothing", async () => {
    serve("/findings/change/c-1", { over: { "/api/domains": [{ id: "shop", goal: "Earn", execution_mode: "shadow" }] } });
    expect(await screen.findByText(/so Yes sends nothing/)).toBeTruthy();
  });

  it("is not offered to someone who cannot decide", async () => {
    serve("/findings/change/c-1", { role: "expert" });
    expect(await screen.findByText("An owner has to decide this.")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Yes, try it" })).toBeNull();
  });
});

describe("starting a search", () => {
  it("sends every file as a table after the person confirms the cost", async () => {
    const posts = serve("/findings/new", { reply: { id: "inv-1" } });
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Your question"), "Where do we lose money?");
    await user.upload(screen.getByLabelText("Choose files"), [new File(["store,total\n4,10\n"], "Daily sales.csv"), new File(["store,city\n4,Reno\n"], "stores.csv")]);
    await screen.findByText("stores.csv");
    await user.click(screen.getByRole("button", { name: "Start looking" }));
    expect(posts).toHaveLength(0);
    await user.click(screen.getByRole("button", { name: "Yes, start looking" }));
    await waitFor(() => expect(posts).toHaveLength(1));
    expect(posts[0].url).toBe("/api/investigations");
    expect(posts[0].body).toMatchObject({ domain_id: "shop", question: "Where do we lose money?", swarm: true, max_cost_usd: 5, tables: { daily_sales: [{ store: expect.anything() }], stores: [{ city: "Reno" }] } });
    expect(await screen.findByRole("heading", { name: "Where do we lose money?" })).toBeTruthy();
  });

  it("does not start without a model", async () => {
    serve("/findings/new", { over: { "/api/status": { counts: {}, provider: "offline" } } });
    expect(await screen.findByText(/No AI model is connected/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Start looking" })).toBeDisabled();
  });
});

describe("plain words", () => {
  it("never turns an unknown or unclear value into money", () => {
    expect(impactWords(undefined).label).toBe("Value not known");
    expect(impactWords({ amount: { expected: -5, low: -12, high: 2 } }).label).toBe("May cost nothing");
    expect(impactRange({ currency: "USD", amount: { expected: -5, low: -12, high: 2 } })).toBe("It could be anything from a loss of $12 to a gain of $2.");
    expect(amountOf(1234)).toBe("1,230");
  });

  it("reads results, states and names", () => {
    expect(resultWords({ verdict: "inconclusive", lift_percent: 9 }, "sales", true).label).toBe("No clear difference");
    expect(resultWords({ verdict: "lowered", lift_percent: -9 }, "returns", false)).toEqual({ label: "Returns went down by 9%", tone: "good" });
    expect(findingState({ status: "candidate" })).toBe("Not confirmed yet");
    expect(searchState({ status: "completed", no_pattern: true })).toBe("Nothing unusual found");
    expect(changeState({ status: "stopped" }).label).toBe("Turned down");
    expect(titleOf({ statement: "drop map[store:4] x", slice: { store: "4" } })).toBe("Drop in store 4");
  });
});
