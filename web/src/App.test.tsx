import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";

type Handler = (url: string, init?: RequestInit) => unknown;

function jsonResponse(body: unknown, status = 200) {
  return Promise.resolve({
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 401 ? "Unauthorized" : "OK",
    text: async () => JSON.stringify(body),
  } as Response);
}

function mockFetch(handler: Handler) {
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      return jsonResponse(handler(url, init));
    }),
  );
}

describe("business review UI", () => {
  beforeEach(() => {
    mockFetch(() => ({}));
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ error: "unauthenticated" }, 401);
      }
      return jsonResponse({});
    });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("asks a business user to sign in with a token", async () => {
    render(<App />);
    expect(await screen.findByRole("heading", { name: "Agent Factory" })).toBeTruthy();
    expect(screen.getByLabelText("Access token")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Sign in" })).toBeTruthy();
  });

  it("shows readable review cards and lesson controls after sign-in", async () => {
    const user = userEvent.setup();
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ error: "unauthenticated" }, 401);
      }
      if (url.endsWith("/api/auth/login") && method === "POST") {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: { waiting_for_person: 1 }, provider: "offline", targets: [] });
      }
      if (url.endsWith("/api/proposals")) {
        return jsonResponse([{ id: "prop-1", case_id: "case-1", answer: "split", doubt: 0.1, reasons: ["widths differ"] }]);
      }
      if (url.endsWith("/api/explain/prop-1")) {
        return jsonResponse({
          proposal: { id: "prop-1", case_id: "case-1", answer: "split", doubt: 0.1, reasons: ["widths differ"] },
          case: { id: "case-1", domain_id: "product-grouping", kind: "listing_set", members: ["set-1"] },
          checks: [{ id: "chk-1", check_name: "allowed", finding: "passed", detail: "ok" }],
          evidence: [
            { id: "ev-1", name: "listings", status: "present", value: "two widths" },
            { id: "ev-2", name: "barcode", status: "failed" },
            { id: "ev-3", name: "supplier", status: "unknown" },
            { id: "ev-4", name: "specs", status: "absent" },
          ],
        });
      }
      if (url.endsWith("/api/lessons")) {
        return jsonResponse([
          {
            id: "les-1",
            statement: "Split listings when widths differ",
            state: "under_assessment",
            display_state: "under_assessment",
            scope: { field: "width" },
            evidence: { assessment: "passed_no_regressions" },
          },
        ]);
      }
      if (url.endsWith("/api/explain/les-1")) {
        return jsonResponse({
          statement: "Split listings when widths differ",
          scope: { field: "width" },
          state: "under_assessment",
          assessment: { assessment: "passed_no_regressions" },
          activation_preview: { delta: 0.2, harm: 0, h_max: 0.08, changed_settled_decisions: [] },
        });
      }
      if (url.endsWith("/api/decide") || url.endsWith("/api/corrections") || url.endsWith("/api/feedback")) {
        return jsonResponse({ ok: true });
      }
      return jsonResponse({});
    });

    render(<App />);
    await user.type(await screen.findByLabelText("Access token"), "secret-token");
    await user.click(screen.getByRole("button", { name: "Sign in" }));

    expect(await screen.findByText("Proposed answer: split")).toBeTruthy();
    expect(screen.getByText("The system is fairly sure")).toBeTruthy();
    expect(await screen.findByText("listings: Found = two widths")).toBeTruthy();
    expect(screen.getByText("barcode: Lookup failed")).toBeTruthy();
    expect(screen.getByText("supplier: Could not tell")).toBeTruthy();
    expect(screen.getByText("specs: Looked up and not there")).toBeTruthy();
    expect(screen.getByText("allowed: Passed — ok")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Accept this answer" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reject this answer" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Submit corrected answer" })).toBeTruthy();
    expect(screen.getByLabelText("Stakeholder feedback")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Lessons" }));
    expect(await screen.findByText("Split listings when widths differ")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Inspect lesson" }));
    expect(await screen.findByText("field: width")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Approve and activate" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reject lesson" })).toBeTruthy();
  });

  it("submits accept, correction, and feedback from a review card", async () => {
    const user = userEvent.setup();
    const calls: string[] = [];
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      calls.push(`${method} ${url}`);
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: { waiting_for_person: 1 } });
      }
      if (url.endsWith("/api/proposals")) {
        return jsonResponse([{ id: "prop-1", case_id: "case-1", answer: "grouped", doubt: 0.4, reasons: [] }]);
      }
      if (url.endsWith("/api/explain/prop-1")) {
        return jsonResponse({
          proposal: { id: "prop-1", answer: "grouped", doubt: 0.4 },
          case: { members: ["set-1"], kind: "listing_set" },
          checks: [],
          evidence: [],
        });
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    expect(await screen.findByText("Proposed answer: grouped")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Accept this answer" }));
    await waitFor(() => expect(calls.some((item) => item.includes("/api/decide"))).toBe(true));

    await user.type(screen.getByLabelText("Corrected answer"), "split");
    await user.click(screen.getByRole("button", { name: "Submit corrected answer" }));
    await waitFor(() => expect(calls.some((item) => item.includes("/api/corrections"))).toBe(true));

    await user.type(screen.getByLabelText("Stakeholder feedback"), "Widths should stay split");
    await user.click(screen.getByRole("button", { name: "Send feedback" }));
    await waitFor(() => expect(calls.some((item) => item.includes("/api/feedback"))).toBe(true));
  });

  it("reviews multi-field proposals and custom exact checks", async () => {
    const user = userEvent.setup();
    const bodies: unknown[] = [];
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: { waiting_for_person: 1 } });
      }
      if (url.endsWith("/api/proposals")) {
        return jsonResponse([
          {
            id: "prop-fields",
            case_id: "case-fields",
            answer: { sale_price: 12, category: "shoes" },
            fields: [
              { name: "sale_price", value: 12, reason: "listed sale", cited_evidence: ["ev-1"] },
              { name: "category", value: "shoes", reason: "title says shoe", cited_evidence: ["ev-1"] },
            ],
            doubt: 0.2,
          },
        ]);
      }
      if (url.endsWith("/api/explain/prop-fields")) {
        return jsonResponse({
          proposal: {
            id: "prop-fields",
            answer: { sale_price: 12, category: "shoes" },
            fields: [
              { name: "sale_price", value: 12, reason: "listed sale", cited_evidence: ["ev-1"] },
              { name: "category", value: "shoes", reason: "title says shoe", cited_evidence: ["ev-1"] },
            ],
          },
          case: { members: ["sku-1"], kind: "sku", domain_id: "price-records" },
          checks: [
            { id: "chk-1", check_name: "price_positive", finding: "failed", detail: "sale_price must be greater than 0" },
            { id: "chk-2", check_name: "allowed", finding: "passed", detail: "allowed" },
          ],
          evidence: [{ id: "ev-1", name: "sku", status: "present", value: "ABC-12" }],
        });
      }
      if (url.endsWith("/api/decide") && method === "POST") {
        bodies.push(init?.body ? JSON.parse(String(init.body)) : {});
        return jsonResponse({ ok: true });
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    expect(await screen.findByText("Proposed field values")).toBeTruthy();
    expect(screen.getByLabelText("sale_price decision")).toBeTruthy();
    expect(screen.getByText("price_positive: Failed — sale_price must be greater than 0")).toBeTruthy();
    await user.selectOptions(screen.getByLabelText("sale_price decision"), "corrected");
    await user.clear(screen.getByLabelText("sale_price corrected value"));
    await user.type(screen.getByLabelText("sale_price corrected value"), "9");
    await user.click(screen.getByRole("button", { name: "Submit field decisions" }));
    await waitFor(() => expect(bodies.length).toBe(1));
    const payload = bodies[0] as { field_decisions?: Array<{ field: string; verdict: string; corrected_value?: unknown }> };
    expect(payload.field_decisions?.some((item) => item.field === "sale_price" && item.verdict === "corrected")).toBe(true);
  });

  it("lets an operator inspect practice mode and specialist traces", async () => {
    const user = userEvent.setup();
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: { waiting_for_person: 0 } });
      }
      if (url.endsWith("/api/domains") && method === "GET") {
        return jsonResponse([{ id: "product-grouping", execution_mode: "practice", team_mode: "single", requested_team_mode: "specialists" }]);
      }
      if (url.endsWith("/api/shadow")) {
        return jsonResponse([
          { id: "shd-1", case_id: "case-1", kind: "delivery", payload: { mark: "complete" }, proposed_answer: { mark: "complete" } },
        ]);
      }
      if (url.endsWith("/api/shadow/summary")) {
        return jsonResponse({ compared: 1, agreement_rate: 1, pass: true, fail: false });
      }
      if (url.endsWith("/api/specialists")) {
        return jsonResponse([
          { id: "spc-1", case_id: "case-1", spawned: 2, total_tokens: 16, total_cost: 0.01, budget_exhausted: false, synthesized_answer: "split", runs: [{ id: "spr-1", role: "reader", status: "completed", answer: "split" }] },
        ]);
      }
      if (url.endsWith("/api/proposals")) {
        return jsonResponse([]);
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    expect(await screen.findByRole("button", { name: "Practice" })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Practice" }));
    expect(await screen.findByText("Practice (shadow) mode")).toBeTruthy();
    expect(screen.getByText("Execution mode: practice")).toBeTruthy();
    expect(screen.getByText("Shadow delivery")).toBeTruthy();
    expect(screen.getByText("Agreement rate: 1")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Specialists" }));
    expect(await screen.findByRole("heading", { name: "Specialist teams" })).toBeTruthy();
    expect(screen.getByText("Spawned: 2")).toBeTruthy();
    expect(screen.getByText("reader — completed — split")).toBeTruthy();
  });
});
