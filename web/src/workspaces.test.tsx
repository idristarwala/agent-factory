import { cleanup, render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { CheckDraftsPanel } from "./CheckDraftsPanel";
import { ForecastingPanel } from "./ForecastingPanel";
import { InvestigationsPanel } from "./InvestigationsPanel";
import { tabs, visibleMenu, visibleWorkspaces } from "./workspaces";

function jsonResponse(body: unknown, status = 200) {
  return Promise.resolve({
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 401 ? "Unauthorized" : "OK",
    text: async () => JSON.stringify(body),
  } as Response);
}

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

describe("role-gated workspaces", () => {
  it("hides admin and discovery workspaces from a clerk", () => {
    const visible = visibleWorkspaces("clerk", ["decide"]);
    expect(visible.map((item) => item.id)).toEqual(["review"]);
  });

  it("shows all four workspaces to an owner", () => {
    const visible = visibleWorkspaces("owner", ["owner"]);
    expect(visible.map((item) => item.id)).toEqual(["review", "learning", "discovery", "admin"]);
  });

  it("keeps Agents out of a clerk's menu", () => {
    expect(visibleMenu("clerk", ["decide"]).map((item) => item.label)).toEqual(["Home", "Needs you", "Rules", "Advanced"]);
  });

  it("gives every screen its own plain name", () => {
    expect(new Set(tabs.map((tab) => tab.title)).size).toBe(tabs.length);
  });

  it("renders workspace navigation after owner sign-in", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.endsWith("/api/auth/me")) {
          return jsonResponse({ error: "unauthenticated" }, 401);
        }
        if (url.endsWith("/api/auth/login") && (init?.method ?? "GET") === "POST") {
          return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
        }
        if (url.endsWith("/api/status")) {
          return jsonResponse({ counts: { waiting_for_person: 0 }, provider: "offline", targets: [] });
        }
        return jsonResponse([]);
      }),
    );
    render(<App />);
    await user.type(await screen.findByLabelText("Access token"), "secret-token");
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    const menu = await screen.findByRole("navigation", { name: "Main" });
    expect(within(menu).getAllByRole("button").map((item) => item.textContent?.trim())).toEqual(["Home", "Needs you", "Agents", "Findings", "Rules", "Advanced"]);
    expect(within(menu).getByRole("button", { name: "Home" })).toHaveAttribute("aria-current", "page");
    await user.click(within(menu).getByRole("button", { name: "Advanced" }));
    expect(await screen.findByRole("region", { name: "Answers and requests" })).toBeTruthy();
    expect(screen.getByRole("region", { name: "People and safety" })).toBeTruthy();
  });
});

describe("discovery and forecasting views", () => {
  it("inspects an investigation ledger", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith("/api/investigations")) {
          return jsonResponse([{ id: "inv-1", status: "complete", question: "late deliveries" }]);
        }
        if (url.endsWith("/api/investigations/inv-1")) {
          return jsonResponse({ id: "inv-1", status: "complete", budget_usd: 1.2, critic_wakes: 1 });
        }
        if (url.endsWith("/findings")) {
          return jsonResponse([{ id: "f-1", slice: "region=west", execution_status: "ok" }]);
        }
        if (url.endsWith("/hypotheses")) {
          return jsonResponse([{ id: "h-1", statement: "west delays", status: "confirmed" }]);
        }
        if (url.endsWith("/rounds")) {
          return jsonResponse([{ id: "r-1", round: 1, status: "done" }]);
        }
        return jsonResponse([]);
      }),
    );
    render(<InvestigationsPanel />);
    await user.click(await screen.findByRole("button", { name: "Inspect investigation" }));
    expect(await screen.findByText("west delays · confirmed")).toBeTruthy();
    expect(screen.getByText("region=west · ok")).toBeTruthy();
  });

  it("renders calibration and backtest tables", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL) => {
        const url = String(input);
        if (url.endsWith("/api/calibration")) {
          return jsonResponse({ mae: 1.5, n: 12 });
        }
        if (url.endsWith("/api/backtests")) {
          return jsonResponse([{ id: "bt-1", domain_id: "retail", as_of: "2026-01-01T00:00:00Z", mae: 0.4 }]);
        }
        return jsonResponse([]);
      }),
    );
    const { rerender } = render(<ForecastingPanel mode="forecasting" />);
    expect(await screen.findByText("mae")).toBeTruthy();
    rerender(<ForecastingPanel mode="backtests" />);
    expect(await screen.findByText("bt-1")).toBeTruthy();
  });

  it("renders a structured check-draft backtest scorecard", async () => {
    const user = userEvent.setup();
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.endsWith("/api/check-drafts") && (init?.method ?? "GET") === "GET") {
          return jsonResponse([{ id: "draft-1", domain_id: "retail", state: "draft", check: { id: "c1" } }]);
        }
        if (url.includes("/backtest")) {
          return jsonResponse({ precision: 0.9, recall: 0.8, false_positive_rate: 0.1, false_negative_rate: 0.2, flips: 2 });
        }
        return jsonResponse([]);
      }),
    );
    render(<CheckDraftsPanel />);
    await user.click(await screen.findByRole("button", { name: "Backtest draft" }));
    expect(await screen.findByRole("article", { name: "Check draft backtest" })).toBeTruthy();
    expect(screen.getByText("precision")).toBeTruthy();
    expect(screen.getByText("0.9")).toBeTruthy();
  });
});
