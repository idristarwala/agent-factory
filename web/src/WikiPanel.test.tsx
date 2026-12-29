import { render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { WikiPanel } from "./WikiPanel";

afterEach(() => {
  vi.unstubAllGlobals();
});

describe("WikiPanel", () => {
  it("shows flagged wiki claims for reviewers", async () => {
    vi.stubGlobal(
      "fetch",
      vi.fn(async (input: RequestInfo | URL) => {
        const url = String(input);
        const body = url.includes("/api/wiki/lint")
          ? [{ id: "lint-1", page_id: "wiki-1", status: "flagged", findings: [{ kind: "number", claim: "42", reason: "uncited", detail: "missing citation" }] }]
          : [{ id: "wiki-1", domain_id: "catalog", path: "orders.md", title: "Orders", body: "Total 42", status: "flagged", lint_status: "flagged" }];
        return new Response(JSON.stringify(body), { status: 200, headers: { "Content-Type": "application/json" } });
      }),
    );
    render(<WikiPanel domains={[{ id: "catalog" }]} />);
    expect(await screen.findByText(/unverified claims/)).toBeTruthy();
    expect(screen.getByLabelText("Flagged wiki claims").textContent).toContain("42");
  });
});
