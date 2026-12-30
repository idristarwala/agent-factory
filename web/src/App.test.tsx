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
    window.history.replaceState({}, "", "/");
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
      if (url.includes("/api/proposals")) {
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
          images: [{ id: "img-1", url: "https://cdn.example/label.png", alt: "Product label", caption: "Front", source: "cdn.example" }],
          lineage: { case_id: "case-1", root_case_id: "case-1", hop_depth: 0, nodes: [{ id: "case-1", domain_id: "product-grouping" }], edges: [] },
        });
      }
      if (url.includes("/api/lessons")) {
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
    await user.click(screen.getByRole("button", { name: "Show details" }));
    expect(await screen.findByText("listings: Found = two widths")).toBeTruthy();
    expect(screen.getByText("barcode: Lookup failed")).toBeTruthy();
    expect(screen.getByText("supplier: Could not tell")).toBeTruthy();
    expect(screen.getByText("specs: Looked up and not there")).toBeTruthy();
    expect(screen.getByText("allowed: Passed — ok")).toBeTruthy();
    expect(screen.getByAltText("Product label")).toBeTruthy();
    expect(screen.getByText("End-to-end lineage")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Accept this answer" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Reject this answer" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Submit corrected answer" })).toBeTruthy();
    expect(screen.getByLabelText("Stakeholder feedback")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Learning & Patterns" }));
    await user.click(screen.getByRole("button", { name: "Lessons" }));
    expect(await screen.findByRole("heading", { name: "Split listings when widths differ" })).toBeTruthy();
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
      if (url.includes("/api/proposals")) {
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
      if (url.includes("/api/proposals")) {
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
    await user.click(screen.getByRole("button", { name: "Show details" }));
    expect(await screen.findByText("price_positive: Failed — sale_price must be greater than 0")).toBeTruthy();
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
      if (url.includes("/api/proposals")) {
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
    await user.click(screen.getByRole("button", { name: "Discovery & Forecasting" }));
    await user.click(screen.getByRole("button", { name: "Specialists" }));
    expect(await screen.findByRole("heading", { name: "Specialist teams" })).toBeTruthy();
    expect(screen.getByText("Spawned: 2")).toBeTruthy();
    expect(screen.getByText("reader — completed — split")).toBeTruthy();
  });

  it("previews bulk changes, shows pins, and reviews a proposal set", async () => {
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
        return jsonResponse({ counts: { waiting_for_person: 2 } });
      }
      if (url.endsWith("/api/domains")) {
        return jsonResponse([]);
      }
      if (url.endsWith("/api/approvals/groups")) {
        return jsonResponse([{ key: "g1", domain_id: "product-grouping", kind: "listing_set", answer: "split", proposal_ids: ["prop-1", "prop-2"], count: 2 }]);
      }
      if (url.endsWith("/api/approvals/bulk-preview") && method === "POST") {
        return jsonResponse({
          id: "bpv-1",
          content_hash: "abc",
          items: [
            { proposal_id: "prop-1", kind: "listing_set", members: ["set-1"], answer: "split", expected_version: "v1" },
            { proposal_id: "prop-2", kind: "listing_set", members: ["set-2"], answer: "split", expected_version: "v2" },
          ],
        });
      }
      if (url.endsWith("/api/approvals/bulk-decide") && method === "POST") {
        return jsonResponse({ ok: true });
      }
      if (url.endsWith("/api/proposal-sets") && method === "GET") {
        return jsonResponse([{ id: "set-1", title: "related listings", domain_id: "product-grouping", state: "open", proposal_ids: ["prop-a", "prop-b"], version: 1 }]);
      }
      if (url.endsWith("/api/proposal-sets/set-1")) {
        return jsonResponse({
          set: { id: "set-1", title: "related listings", state: "open", version: 1 },
          members: [
            { proposal: { id: "prop-a", answer: "split" }, case: { kind: "listing_set", members: ["a"] } },
            { proposal: { id: "prop-b", answer: "split" }, case: { kind: "listing_set", members: ["b"] } },
          ],
        });
      }
      if (url.endsWith("/api/proposal-sets/set-1/decide") && method === "POST") {
        return jsonResponse({ id: "set-1", state: "accepted" });
      }
      if (url.endsWith("/api/pins") && method === "GET") {
        return jsonResponse([{ id: "pin-1", domain_id: "product-grouping", subject_id: "set-1", field: "answer", value: "split", actor_id: "owner-1", created_at: "now", active: true }]);
      }
      if (url.endsWith("/api/pins/pin-1") && method === "DELETE") {
        return jsonResponse({ id: "pin-1", active: false });
      }
      if (url.includes("/api/proposals")) {
        return jsonResponse([]);
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    await user.click(await screen.findByRole("button", { name: "Bulk review" }));
    expect(await screen.findByText("Bulk review of similar cases")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Preview this group" }));
    const preview = await screen.findByRole("dialog", { name: "Per-change preview" });
    expect(preview.textContent).toContain("prop-1");
    expect(preview.textContent).toContain("prop-2");
    await user.type(screen.getByLabelText("Bulk decision reason"), "same split");
    await user.click(screen.getByRole("button", { name: "Approve previewed changes" }));
    await waitFor(() => expect(calls.some((item) => item.includes("/api/approvals/bulk-decide"))).toBe(true));

    await user.click(screen.getByRole("button", { name: "Sets" }));
    expect(await screen.findByText("related listings")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Show every member change" }));
    expect(await screen.findByRole("dialog", { name: "Set member diffs" })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Approve the whole set" }));
    await waitFor(() => expect(calls.some((item) => item.includes("/api/proposal-sets/set-1/decide"))).toBe(true));

    await user.click(screen.getByRole("button", { name: "Pins" }));
    expect(await screen.findByText("Pinned value: split")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Release pin" }));
    await waitFor(() => expect(calls.some((item) => item.includes("DELETE") && item.includes("/api/pins/pin-1"))).toBe(true));
  });

  it("shows evaluation, trigger, and delivery verification controls", async () => {
    const user = userEvent.setup();
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: {}, provider: "offline", targets: [] });
      }
      if (url.endsWith("/api/domains")) {
        return jsonResponse([{ id: "product-grouping", decision_memory: { enabled: false } }]);
      }
      if (url.endsWith("/api/evaluations")) {
        return jsonResponse([
          {
            id: "eval-1",
            domain_id: "product-grouping",
            scorecard: { total_cases: 2, exact_match_rate: 1, field_level_accuracy: 1, precision_intervention: 1, recall_intervention: 1, false_positive_rate: 0, check_pass_rate: 1 },
          },
        ]);
      }
      if (url.endsWith("/api/domains/product-grouping/triggers") && method === "GET") {
        return jsonResponse([{ id: "hook-1", domain_id: "product-grouping", kind: "webhook", enabled: true, has_secret: true }]);
      }
      if (url.endsWith("/api/domains/product-grouping/triggers/runs")) {
        return jsonResponse([{ id: "run-1", trigger_id: "hook-1", status: "accepted", case_id: "case-9", idempotency_key: "idem-1" }]);
      }
      if (url.includes("/api/actions")) {
        return jsonResponse([{ id: "act-1", target: "warehouse", state: "confirmed", verification: { state: "matched", note: "readback matches the delivered change" } }]);
      }
      if (url.includes("/api/proposals") || url.includes("/api/lessons") || url.includes("/api/cases")) {
        return jsonResponse([]);
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    await user.click(await screen.findByRole("button", { name: "Discovery & Forecasting" }));
    await user.click(screen.getByRole("button", { name: "Evaluate" }));
    expect(await screen.findByText("Pre-launch evaluation")).toBeTruthy();
    expect(screen.getByText("Exact-match rate: 1")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open Prove It HTML scorecard" })).toHaveAttribute("href", "/api/proveit/scorecard/report");
    expect(screen.getByRole("link", { name: "Open HTML run report" })).toHaveAttribute("href", "/api/evaluations/eval-1/report");

    await user.click(screen.getByRole("button", { name: "Triggers" }));
    expect(await screen.findByText("Automatic triggers")).toBeTruthy();
    expect(screen.getByText("Decision memory for product-grouping")).toBeTruthy();
    expect(screen.getByText("webhook hook-1")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Review & Triage" }));
    await user.click(screen.getByRole("button", { name: "Actions" }));
    expect(await screen.findByText("Readback: matched")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Verify delivery" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Undo delivery" })).toBeTruthy();
  });

  it("shows domain inheritance lineage for packs that extend a base", async () => {
    const user = userEvent.setup();
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL) => {
      const url = String(input);
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: { waiting_for_person: 0 } });
      }
      if (url.endsWith("/api/domains")) {
        return jsonResponse([
          {
            id: "catalog-child",
            goal: "Child catalog",
            execution_mode: "live",
            extends: ["../catalog-base"],
            provenance: {
              chain: [
                { id: "catalog-base", ref: "../catalog-base", depth: 1 },
                { id: "catalog-child", depth: 0 },
              ],
              skill_sections: [
                { mode: "append", ref: "../catalog-base", source: "/packs/catalog-base" },
                { mode: "append", source: "/packs/catalog-child" },
              ],
            },
          },
        ]);
      }
      if (url.includes("/api/proposals") || url.includes("/api/lessons") || url.includes("/api/cases")) {
        return jsonResponse([]);
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    await user.click(await screen.findByRole("button", { name: "Admin & Security" }));
    await user.click(screen.getByRole("button", { name: "Domains" }));
    expect(await screen.findByRole("heading", { name: "Domains" })).toBeTruthy();
    expect(screen.getByText("Extends: ../catalog-base")).toBeTruthy();
    expect(screen.getByText("Inheritance lineage")).toBeTruthy();
    expect(screen.getByText("catalog-base from ../catalog-base")).toBeTruthy();
    expect(screen.getByText("Prompt provenance")).toBeTruthy();
  });

  it("supports keyboard triage and the shortcut sheet", async () => {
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
      if (url.includes("/api/proposals")) {
        return jsonResponse([
          { id: "prop-1", case_id: "case-1", domain_id: "catalog", answer: "split", doubt: 0.1, reasons: [] },
          { id: "prop-2", case_id: "case-2", domain_id: "catalog", answer: "merge", doubt: 0.2, reasons: [] },
        ]);
      }
      if (url.includes("/api/deferred")) {
        return jsonResponse([]);
      }
      return jsonResponse({ ok: true });
    });

    render(<App />);
    expect(await screen.findByText("Proposed answer: split")).toBeTruthy();
    await user.keyboard("?");
    expect(await screen.findByRole("dialog", { name: "Keyboard shortcuts" })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Close" }));
    await user.keyboard("j");
    await user.keyboard("a");
    await waitFor(() => expect(calls.some((item) => item.includes("/api/decide"))).toBe(true));
    await user.keyboard("p");
    expect(screen.getByLabelText("Filter and search")).toBeTruthy();
  });
});
