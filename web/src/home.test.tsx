import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { evidenceLine, latestTest, plainAnswer } from "./plain";

type Call = { method: string; url: string; body: Record<string, unknown> };

const goal = "Decide who handles a support request";

const applied = { outcome: "applied", outcome_reason: "authorized correction recorded as the accepted answer" };
const captured = { outcome: "held", outcome_reason: "lesson candidate captured; confirm the statement and scope" };

function serve(overrides: Record<string, unknown> = {}, failing: string[] = []) {
  const calls: Call[] = [];
  const routes: Record<string, unknown> = {
    "/api/auth/me": { id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] },
    "/api/status": { counts: { completed: 4 } },
    "/api/domains": [{ id: "support", goal, execution_mode: "live", allowed_answers: ["returns:high", "general:normal", "person"] }],
    "/api/proposals": {
      items: [
        { id: "prop-1", case_id: "case-1", answer: "general:normal", doubt: 0.4 },
        { id: "prop-2", case_id: "case-2", answer: "returns:high", doubt: 0.1 },
      ],
      total: 2,
    },
    "/api/explain/prop-1": {
      proposal: { id: "prop-1", case_id: "case-1", answer: "general:normal", doubt: 0.4, reasons: ["mentions an order"] },
      case: { id: "case-1", domain_id: "support", kind: "request", members: ["REQ-1"] },
      evidence: [
        { id: "e1", name: "text", status: "present", value: "My parcel arrived smashed" },
        { id: "e2", name: "order_system", status: "failed" },
        { id: "e3", name: "photo", status: "absent" },
        { id: "e4", name: "account", status: "unknown" },
      ],
      checks: [{ id: "c1", check_name: "allowed", finding: "passed" }],
    },
    "/api/explain/prop-2": {
      proposal: { id: "prop-2", case_id: "case-2", answer: "returns:high", doubt: 0.1 },
      case: { id: "case-2", domain_id: "support", kind: "request", members: ["REQ-2"] },
      evidence: [{ id: "e5", name: "text", status: "present", value: "Second request" }],
      checks: [],
    },
    "POST /api/corrections": applied,
    "POST /api/feedback": captured,
    ...overrides,
  };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?")[0];
      const method = init?.method ?? "GET";
      calls.push({ method, url, body: init?.body ? JSON.parse(String(init.body)) : {} });
      const bad = failing.includes(`${method} ${url}`);
      const body = bad ? { error: "refused" } : method === "GET" ? (routes[url] ?? []) : (routes[`${method} ${url}`] ?? { ok: true });
      return Promise.resolve({ ok: !bad, status: bad ? 409 : 200, statusText: "", text: async () => JSON.stringify(body) } as Response);
    }),
  );
  return { calls, routes, posts: () => calls.filter((call) => call.method === "POST") };
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

describe("home", () => {
  it("opens on the goal, what needs a person, and an honest test state", async () => {
    serve();
    render(<App />);
    expect(await screen.findByRole("heading", { level: 1, name: goal })).toBeTruthy();
    expect(screen.getByText("2 things need you.")).toBeTruthy();
    expect(await screen.findByRole("button", { name: /Check an answer My parcel arrived smashed/ })).toBeTruthy();
    expect(screen.getByText("Not tested yet.")).toBeTruthy();
    expect(screen.getByRole("button", { name: /Needs you 2/ })).toBeTruthy();
  });

  it("shows the newest test as a count", async () => {
    serve({
      "/api/evaluations": [
        { domain_id: "support", created_at: "2026-01-01", scorecard: { total_cases: 50, exact_match_rate: 0.5 } },
        { domain_id: "support", created_at: "2026-02-01", scorecard: { total_cases: 50, exact_match_rate: 0.94 } },
      ],
    });
    render(<App />);
    expect(await screen.findByText("47")).toBeTruthy();
    expect(screen.getByText("of 50 test requests answered correctly")).toBeTruthy();
  });

  it("does not count a test that has no score yet as zero right", () => {
    expect(latestTest([{ domain_id: "a", scorecard: { total_cases: 5, exact_match_rate: null } } as never], "a")).toBeNull();
  });

  it("forgets what needs a person when they sign out", async () => {
    const server = serve();
    const user = userEvent.setup();
    render(<App />);
    await screen.findByText("2 things need you.");
    await user.click(screen.getByRole("button", { name: "Sign out" }));
    server.routes["POST /api/auth/login"] = { id: "p2", name: "Next", role: "owner", authorities: ["owner"] };
    const hold = globalThis.fetch;
    vi.stubGlobal("fetch", (input: RequestInfo | URL, init?: RequestInit) =>
      String(input).startsWith("/api/proposals") ? new Promise(() => {}) : hold(input, init));
    await user.type(await screen.findByLabelText(/token/i), "next");
    await user.click(screen.getByRole("button", { name: /sign in/i }));
    await screen.findByRole("button", { name: "Sign out" });
    expect(screen.queryByText("2 things need you.")).toBeNull();
    expect(screen.queryByRole("button", { name: /Needs you 2/ })).toBeNull();
  });

  it("does not offer the practice switch to someone who only manages people", async () => {
    serve({ "/api/auth/me": { id: "a", name: "Admin", role: "admin", authorities: ["admin"] } });
    render(<App />);
    await screen.findByRole("heading", { level: 1, name: goal });
    expect(screen.queryByRole("switch")).toBeNull();
  });

  it("says so when part of the list could not be loaded", async () => {
    serve({ "/api/proposals": { items: [], total: 0 } }, ["GET /api/deferred"]);
    render(<App />);
    expect((await screen.findByRole("alert")).textContent).toContain("steps to approve");
  });

  it("asks before going live, and not before practice only", async () => {
    const user = userEvent.setup();
    const server = serve();
    render(<App />);
    await user.click(await screen.findByRole("switch", { name: "Practice only" }));
    await waitFor(() => expect(server.posts()).toEqual([{ method: "POST", url: "/api/domains/support/mode", body: { mode: "practice" } }]));
    cleanup();

    const practice = serve({ "/api/domains": [{ id: "support", goal, execution_mode: "practice" }] });
    render(<App />);
    await user.click(await screen.findByRole("switch", { name: "Practice only" }));
    expect(practice.posts()).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Yes, go live" }));
    await waitFor(() => expect(practice.posts()[0].body).toEqual({ mode: "live" }));
  });

  it("does not let a clerk change practice mode", async () => {
    serve({ "/api/auth/me": { id: "c", name: "Clerk", role: "clerk", authorities: ["clerk"] } });
    render(<App />);
    expect(await screen.findByRole("heading", { level: 1, name: goal })).toBeTruthy();
    expect(screen.queryByRole("switch")).toBeNull();
  });
});

describe("answer check", () => {
  async function openFirst() {
    const user = userEvent.setup();
    render(<App />);
    await user.click(await screen.findByRole("button", { name: /Check an answer My parcel/ }));
    await screen.findByRole("heading", { name: "Is this right?" });
    return user;
  }

  it("shows what was checked before the suggestion, with each evidence state apart", async () => {
    serve();
    await openFirst();
    const checked = screen.getByRole("region", { name: "What your agents checked" });
    expect(within(checked).getByText("We could not check this. The lookup failed.")).toBeTruthy();
    expect(within(checked).getByText("We looked, and it is not there.")).toBeTruthy();
    expect(within(checked).getByText("We could not tell.")).toBeTruthy();
    const suggested = screen.getByRole("region", { name: "Suggested answer" });
    expect(suggested.textContent).toContain("General, normal");
    expect(checked.compareDocumentPosition(suggested) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it("saves a yes and moves on to the next answer", async () => {
    const server = serve();
    const user = await openFirst();
    server.routes["/api/proposals"] = { items: [{ id: "prop-2", case_id: "case-2" }], total: 1 };
    await user.click(screen.getByRole("button", { name: "Yes, that’s right" }));
    expect(await screen.findByText("“Second request”")).toBeTruthy();
    expect(server.posts()[0]).toMatchObject({ url: "/api/decide", body: { proposal_id: "prop-1", verdict: "accept" } });
    expect(screen.getByText("Saved: General, normal.")).toBeTruthy();
    // Safety checks have not run on this one, so it cannot be accepted yet.
    expect(screen.queryByRole("button", { name: "Yes, that’s right" })).toBeNull();
    await user.click(screen.getByRole("button", { name: "Run the safety checks" }));
    await waitFor(() => expect(server.posts()[1]).toMatchObject({ url: "/api/check", body: { proposal_id: "prop-2" } }));
  });

  it("saves a correction and offers the reason as a rule", async () => {
    const server = serve();
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "No, change it" }));
    expect(screen.queryByRole("radio", { name: "General, normal" })).toBeNull();
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled();
    await user.click(screen.getByRole("radio", { name: "Returns, high" }));
    await user.type(screen.getByLabelText(/Why\?/), "Damaged parcels go to returns");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect(await screen.findByRole("heading", { name: "Saved. Your agents will learn from this" })).toBeTruthy();
    expect(server.posts().map((call) => call.url)).toEqual(["/api/corrections", "/api/feedback"]);
    expect(server.posts()[0].body).toMatchObject({ case_id: "case-1", proposal_id: "prop-1", correction: "returns:high", words: "The corrected answer is returns:high" });
    expect(server.posts()[1].body.words).toBe("Damaged parcels go to returns");
  });

  it("does not claim a rule was made when only the answer was saved", async () => {
    serve({}, ["POST /api/feedback"]);
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "No, change it" }));
    await user.click(screen.getByRole("radio", { name: "Returns, high" }));
    await user.type(screen.getByLabelText(/Why\?/), "Because");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect((await screen.findByRole("alert")).textContent).toContain("did not become a rule");
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Saved");
  });

  it.each([
    ["asked", "the feedback is vague; a clearer statement is needed"],
    ["declined", "feedback cannot increase access, authority, spending, or freedom from review"],
    ["applied", "one-time correction; it will not become a lesson"],
    ["held", "no domain context for a lesson"],
  ])("does not claim a rule when the server answers %s", async (outcome, outcome_reason) => {
    serve({ "POST /api/feedback": { outcome, outcome_reason } });
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "No, change it" }));
    await user.click(screen.getByRole("radio", { name: "Returns, high" }));
    await user.type(screen.getByLabelText(/Why\?/), "Too high");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect((await screen.findByRole("alert")).textContent).toContain(`did not become a rule: ${outcome_reason}`);
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Saved");
    expect(screen.queryByRole("region", { name: "Suggested rule" })).toBeNull();
  });

  it.each(["asked", "declined", "held"])("does not claim a change was saved when the server answers %s", async (outcome) => {
    const server = serve({ "POST /api/corrections": { outcome, outcome_reason: "not recorded" } });
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "No, change it" }));
    await user.click(screen.getByRole("radio", { name: "Returns, high" }));
    await user.type(screen.getByLabelText(/Why\?/), "Damaged parcels go to returns");
    await user.click(screen.getByRole("button", { name: "Save" }));
    expect((await screen.findByRole("alert")).textContent).toContain("This was not saved: not recorded");
    expect(screen.getByRole("heading", { name: "What is the right answer?" })).toBeTruthy();
    expect(server.posts().map((call) => call.url)).toEqual(["/api/corrections"]);
  });

  it("keeps the answer on screen when saving is refused", async () => {
    serve({}, ["POST /api/decide"]);
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "Yes, that’s right" }));
    expect((await screen.findByRole("alert")).textContent).toContain("This was not saved: refused");
    expect(screen.getByText("“My parcel arrived smashed”")).toBeTruthy();
  });

  it("skips without deciding, and can go back", async () => {
    const server = serve();
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "Skip for now" }));
    expect(await screen.findByText("“Second request”")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Skip for now" }));
    expect(await screen.findByRole("heading", { name: "That is all for now" })).toBeTruthy();
    expect(server.posts()).toEqual([]);
    await user.click(screen.getByRole("button", { name: "Go back to them" }));
    expect(await screen.findByRole("heading", { name: "Is this right?" })).toBeTruthy();
  });

  it("corrects one value of several and accepts the rest", async () => {
    const fields = [
      { name: "sale_price", value: 12 },
      { name: "category", value: "shoes" },
    ];
    const server = serve({
      "/api/explain/prop-1": {
        proposal: { id: "prop-1", case_id: "case-1", fields },
        case: { id: "case-1", domain_id: "support", kind: "sku", members: ["sku-1"] },
        evidence: [{ id: "e1", name: "text", status: "present", value: "My parcel arrived smashed" }],
        checks: [{ id: "c1", check_name: "allowed", finding: "passed" }],
      },
    });
    const user = await openFirst();
    await user.click(screen.getByRole("button", { name: "No, change it" }));
    await user.clear(screen.getByLabelText("Sale price"));
    await user.type(screen.getByLabelText("Sale price"), "9");
    await user.click(screen.getByRole("button", { name: "Save" }));
    await waitFor(() => expect(server.posts().length).toBe(1));
    expect(server.posts()[0].body.field_decisions).toMatchObject([
      { field: "sale_price", verdict: "corrected", corrected_value: 9 },
      { field: "category", verdict: "accepted" },
    ]);
  });
});

describe("plain words", () => {
  it("never reads unknown or failed evidence as absent", () => {
    const lines = ["present", "absent", "unknown", "failed"].map((status) => evidenceLine({ status, value: "x" }));
    expect(new Set(lines).size).toBe(4);
  });

  it("turns stored answers into words", () => {
    expect(plainAnswer("returns:high")).toBe("Returns, high");
    expect(plainAnswer("person")).toBe("A person should decide");
  });

  it("treats a goal with no usable test as untested", () => {
    expect(latestTest([{ domain_id: "a", scorecard: { total_cases: 0, exact_match_rate: 0 } }], "a")).toBeNull();
  });
});
