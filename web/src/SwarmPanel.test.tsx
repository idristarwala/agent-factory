import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { SwarmPanel } from "./SwarmPanel";

function jsonResponse(body: unknown, status = 200) {
  return Promise.resolve({
    ok: status >= 200 && status < 300,
    status,
    statusText: "OK",
    text: async () => JSON.stringify(body),
  } as Response);
}

describe("swarm case board", () => {
  beforeEach(() => {
    vi.stubGlobal(
      "fetch",
      vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
        const url = String(input);
        if (url.endsWith("/board") && (init?.method ?? "GET") === "GET") {
          return jsonResponse({
            messages: [
              { id: "brd-1", seq: 1, author_role: "coordinator", kind: "handoff", body: "handoff @matcher", mentions: ["matcher"] },
              { id: "brd-2", seq: 2, author_role: "verifier", kind: "challenge", body: "verifier challenge: cite destination", mentions: ["worker"] },
            ],
            roster: [{ id: "matcher", role: "matcher", model: "worker", owns: ["answer"], status: "idle", parked: true, tool_status: "parked", token_usage: { total_tokens: 8 } }],
            trajectory: [
              { seq: 0, kind: "brief", actor: "coordinator", label: "Initial brief" },
              { seq: 1, kind: "finding", actor: "matcher", label: "matched" },
              { seq: 2, kind: "verifier", actor: "verifier", label: "approve" },
            ],
          });
        }
        if (url.endsWith("/board") && init?.method === "POST") {
          return jsonResponse({ id: "brd-3", seq: 3, kind: "steer", body: "steer" });
        }
        return jsonResponse({});
      }),
    );
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
  });

  it("shows board mentions, roster scope, and graph replay", async () => {
    const user = userEvent.setup();
    render(<SwarmPanel caseId="case-1" detail={{ id: "case-1", team_mode: "specialists" }} />);
    expect(await screen.findByRole("heading", { name: "Swarm / Case Board" })).toBeTruthy();
    expect(await screen.findByText("@matcher")).toBeTruthy();
    expect(screen.getByText("Verifier challenge")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Roster" }));
    expect(await screen.findByText(/Owns:/)).toBeTruthy();
    expect(screen.getByText(/tokens 8/)).toBeTruthy();

    await user.click(screen.getByRole("button", { name: "Graph" }));
    expect(await screen.findByText(/Initial brief/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Board" }));
    await user.type(screen.getByLabelText("Operator steer"), "@matcher recheck");
    await user.click(screen.getByRole("button", { name: "Post steer" }));
  });
});
