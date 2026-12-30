import { cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { CheckDraftsPanel } from "./CheckDraftsPanel";
import { IdentityPanel } from "./IdentityPanel";
import { MemoryHygienePanel } from "./MemoryHygienePanel";
import { OIDCPanel } from "./OIDCPanel";
import { QuorumPanel } from "./QuorumPanel";
import { SignIn } from "./SignIn";
import { StandingPermissionsPanel } from "./StandingPermissionsPanel";

function jsonResponse(body: unknown, status = 200) {
  return Promise.resolve({
    ok: status >= 200 && status < 300,
    status,
    statusText: status === 401 ? "Unauthorized" : "OK",
    text: async () => JSON.stringify(body),
  } as Response);
}

describe("enterprise admin UI", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        const method = init?.method ?? "GET";
        if (url.endsWith("/api/auth/oidc")) {
          return jsonResponse({
            enabled: true,
            issuer: "https://idp.example",
            client_id_set: true,
            redirect_url: "http://127.0.0.1:8765/api/auth/oidc/callback",
            authority_claim: "groups",
            authority_mapped: true,
            login_path: "/api/auth/oidc/login",
            callback_path: "/api/auth/oidc/callback",
          });
        }
        if (url.endsWith("/api/actors") && method === "GET") {
          return jsonResponse([{ id: "owner-1", name: "Owner", authorities: ["owner"] }]);
        }
        if (url.endsWith("/api/tokens") && method === "GET") {
          return jsonResponse([{ id: "tok-1", actor_id: "owner-1", name: "review-bot", scopes: ["decide"] }]);
        }
        if (url.endsWith("/api/sessions")) {
          return jsonResponse([{ id: "sess-1", actor_id: "owner-1", expires_at: "2026-12-29T00:00:00Z" }]);
        }
        if (url.endsWith("/api/tokens") && method === "POST") {
          return jsonResponse({ id: "tok-2", name: "operator", token: "secret-once" });
        }
        if (url.includes("/api/actions")) {
          return jsonResponse([{ id: "act-1", case_id: "case-1", state: "pending_second_approval", authorization_id: "auth-1", target: "warehouse" }]);
        }
        if (url.endsWith("/api/overrides")) {
          return jsonResponse([{ id: "ovr-1", kind: "activate_lesson", subject_id: "les-1", reason: "force", status: "pending" }]);
        }
        if (url.includes("/api/deferred")) {
          return jsonResponse([{ id: "def-1", tool_name: "write_row", kind: "human_approval", case_id: "case-1", status: "pending" }]);
        }
        if (url.includes("/api/standing-permissions") && url.includes("/budget")) {
          return jsonResponse({ uses: 1, errors: 0, remaining_budget: 0.1, active: true });
        }
        if (url.endsWith("/api/standing-permissions") && method === "GET") {
          return jsonResponse([{ id: "sp-1", domain_id: "catalog", grantor_id: "owner-1", case_kind: "*", action: "act", error_limit: 0.1, active: true }]);
        }
        if (url.endsWith("/api/check-drafts") && method === "GET") {
          return jsonResponse([{ id: "cd-1", domain_id: "catalog", gap_id: "gap-1", state: "draft", check: { id: "must-split", assert: "answer == split" } }]);
        }
        if (url.endsWith("/api/check-drafts/cd-1")) {
          return jsonResponse({ id: "cd-1", state: "draft" });
        }
        if (url.endsWith("/api/explain/cfg-1")) {
          return jsonResponse({ id: "cfg-1", version: 1 });
        }
        if (url.includes("/backtest") && method === "POST") {
          return jsonResponse({ precision: 1, recall: 1, cases: 2 });
        }
        if (url.includes("/api/memories") && method === "GET") {
          return jsonResponse([
            { id: "mem-1", kind: "precedent", path: "/memories/precedents/a", body: "always accept matching widths together", quarantined: false },
            { id: "mem-2", kind: "anti_precedent", path: "/memories/precedents/b", body: "never accept matching widths together", quarantined: false },
          ]);
        }
        if (method === "POST" || method === "DELETE") {
          return jsonResponse({ ok: true, id: "ok" });
        }
        return jsonResponse({});
      }),
    );
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows the OIDC sign-in button", async () => {
    render(<SignIn token="" error="" onToken={() => undefined} onSubmit={(event) => event.preventDefault()} />);
    const link = await screen.findByRole("link", { name: "Sign in with SSO" });
    expect(link.getAttribute("href")).toBe("/api/auth/oidc/login");
    expect(await screen.findByText("SSO is configured for https://idp.example.")).toBeTruthy();
  });

  it("lists actors, tokens, and sessions", async () => {
    render(<IdentityPanel />);
    expect(await screen.findByText(/Owner · owner-1/)).toBeTruthy();
    expect(screen.getByText(/review-bot · actor owner-1/)).toBeTruthy();
    expect(screen.getByText(/sess-1 · actor owner-1/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Issue token" })).toBeTruthy();
  });

  it("issues a named token and shows the one-time secret", async () => {
    const user = userEvent.setup();
    render(<IdentityPanel />);
    await screen.findByRole("button", { name: "Issue token" });
    await user.click(screen.getByRole("button", { name: "Issue token" }));
    expect(await screen.findByText(/secret-once/)).toBeTruthy();
  });

  it("cosigns pending authorizations, overrides, and deferred tools", async () => {
    render(<QuorumPanel />);
    expect(await screen.findByRole("button", { name: "Cosign authorization" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Cosign override" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Approve deferred tool" })).toBeTruthy();
  });

  it("lists standing permissions and budgets", async () => {
    render(<StandingPermissionsPanel domains={[{ id: "catalog", current_configuration_id: "cfg-1" }]} />);
    expect(await screen.findByText(/catalog · \* · act/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Withdraw" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Grant standing permission" })).toBeTruthy();
  });

  it("grants standing permissions for the current configuration version", async () => {
    const user = userEvent.setup();
    render(<StandingPermissionsPanel domains={[{ id: "catalog", current_configuration_id: "cfg-1" }]} />);
    await screen.findByRole("button", { name: "Grant standing permission" });
    await user.click(screen.getByRole("button", { name: "Grant standing permission" }));
    await waitFor(() => {
      const calls = vi.mocked(fetch).mock.calls.filter(([input, init]) => String(input).endsWith("/api/standing-permissions") && (init?.method ?? "GET") === "POST");
      expect(calls.length).toBeGreaterThan(0);
      const body = JSON.parse(String(calls[0][1]?.body ?? "{}")) as { configuration_min?: number; configuration_max?: number };
      expect(body.configuration_min).toBe(1);
      expect(body.configuration_max).toBe(1);
    });
  });

  it("reviews and confirms check drafts", async () => {
    const user = userEvent.setup();
    render(<CheckDraftsPanel />);
    expect(await screen.findByRole("button", { name: "Confirm check draft" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Backtest draft" })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Inspect draft" }));
    expect(await screen.findByLabelText("Check draft detail")).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Backtest draft" }));
    expect(await screen.findByLabelText("Check draft backtest")).toBeTruthy();
  });

  it("shows memory contradictions and hygiene actions", async () => {
    render(<MemoryHygienePanel domains={[{ id: "catalog" }]} />);
    expect(await screen.findByText(/mem-1 contradicts mem-2/)).toBeTruthy();
    expect(screen.getAllByRole("button", { name: "Quarantine memory" }).length).toBeGreaterThan(0);
    expect(screen.getByRole("button", { name: "Run memory curator" })).toBeTruthy();
  });

  it("shows OIDC configuration without secrets", async () => {
    render(<OIDCPanel />);
    expect(await screen.findByText("Enabled: yes")).toBeTruthy();
    expect(screen.getByText("Issuer: https://idp.example")).toBeTruthy();
    expect(screen.getByRole("link", { name: "Sign in with SSO" })).toBeTruthy();
  });

  it("opens admin tabs after sign-in", async () => {
    const user = userEvent.setup();
    vi.mocked(fetch).mockImplementation((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      const method = init?.method ?? "GET";
      if (url.endsWith("/api/auth/me")) {
        return jsonResponse({ id: "owner-1", name: "Owner", role: "owner", authorities: ["owner"] });
      }
      if (url.endsWith("/api/status")) {
        return jsonResponse({ counts: { waiting_for_person: 0 }, provider: "offline", targets: [] });
      }
        if (url.endsWith("/api/domains")) {
          return jsonResponse([{ id: "catalog", current_configuration_id: "cfg-1" }]);
        }
        if (url.endsWith("/api/explain/cfg-1")) {
          return jsonResponse({ id: "cfg-1", version: 1 });
        }
        if (url.includes("/backtest") && method === "POST") {
          return jsonResponse({ precision: 1, recall: 1, cases: 2 });
        }
      if (url.includes("/api/proposals")) {
        return jsonResponse([]);
      }
      if (url.includes("/api/deferred")) {
        return jsonResponse([]);
      }
      if (url.endsWith("/api/actors")) {
        return jsonResponse([{ id: "owner-1", name: "Owner", authorities: ["owner"] }]);
      }
      if (url.endsWith("/api/tokens") && method === "GET") {
        return jsonResponse([]);
      }
      if (url.endsWith("/api/sessions")) {
        return jsonResponse([]);
      }
      return jsonResponse([]);
    });
    render(<App />);
    expect(await screen.findByRole("button", { name: "Admin & Security" })).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Admin & Security" }));
    await user.click(screen.getByRole("button", { name: "Identity" }));
    await waitFor(() => {
      expect(screen.getByRole("heading", { name: "Identity, tokens, and sessions" })).toBeTruthy();
    });
  });
});
