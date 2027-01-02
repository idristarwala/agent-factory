import { act, cleanup, render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import type { useAppController } from "./hooks/useAppController";
import { navigateTo } from "./route";
import { loadOffset, saveOffset } from "./streams";
import { pages } from "./workspaces";

type Controller = ReturnType<typeof useAppController>;

let app: Controller;

function probe(props: { app: Controller }) {
  app = props.app;
  return <p>signed in</p>;
}

// Every value the controller holds is visible here, also those no screen shows.
vi.mock("./views/PlainLayout", () => ({ PlainLayout: (props: { app: Controller }) => probe(props) }));
vi.mock("./views/AdvancedLayout", () => ({ AdvancedLayout: (props: { app: Controller }) => probe(props) }));

const mark = "first-person";
const stream = "/api/v1/streams/events";
const person = (id: string) => ({ id, name: id, role: "owner", authorities: ["owner"] });

let mode: "first" | "expired" | "waiting";

function answer(status: number, body: unknown) {
  return Promise.resolve({ ok: status < 300, status, statusText: "", text: async () => JSON.stringify(body) } as Response);
}

beforeEach(() => {
  mode = "first";
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === "/api/auth/login") {
        mode = "waiting";
        return answer(200, person("next"));
      }
      if (url === "/api/auth/logout") {
        return answer(200, {});
      }
      if (mode === "expired") {
        return answer(401, { error: "unauthenticated" });
      }
      if (mode === "waiting") {
        return new Promise(() => {});
      }
      if (url === "/api/auth/me") {
        return answer(200, person(mark));
      }
      if (url.startsWith("/api/status") || /^\/api\/cases\/./.test(url) || url.endsWith("/summary")) {
        return answer(200, { id: mark, note: mark });
      }
      return answer(200, init?.method ? {} : [{ id: mark, domain_id: mark }]);
    }),
  );
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
  window.history.replaceState({}, "", "/");
});

async function fillEveryScreen() {
  render(<App />);
  await screen.findByText("signed in");
  for (const page of pages) {
    await act(async () => {
      await app.refresh(page);
    });
  }
  await act(async () => {
    navigateTo(`/cases/${mark}`);
  });
  await waitFor(() => expect(app.caseDetail).toBeTruthy());
  act(() => app.setGeneratedSecret(mark));
  saveOffset(stream, "7");
  for (const key of ["generatedSecret", "caseDetail", "patterns", "triggers", "shadowRecords", "driftMetrics", "gaps"] as const) {
    expect(JSON.stringify(app[key]), key).toContain(mark);
  }
}

async function expectNothingLeft() {
  const field = await screen.findByLabelText("Access token");
  expect(loadOffset(stream)).toBe("-1");
  const user = userEvent.setup();
  await user.type(field, "token");
  await user.click(screen.getByRole("button", { name: "Sign in" }));
  await screen.findByText("signed in");
  expect(app.principal?.id).toBe("next");
  expect(JSON.stringify(app)).not.toContain(mark);
  expect(loadOffset(stream)).toBe("-1");
}

describe("the end of a visit", () => {
  it("clears everything of this person on sign-out", async () => {
    await fillEveryScreen();
    await act(async () => {
      await app.signOut();
    });
    expect(window.location.pathname).toBe("/");
    await expectNothingLeft();
  });

  it("clears the same when the session has expired", async () => {
    await fillEveryScreen();
    mode = "expired";
    await act(async () => {
      await app.refresh("cases");
    });
    window.history.replaceState({}, "", "/");
    await expectNothingLeft();
  });

  it("ignores answers that arrive after sign-out", async () => {
    await fillEveryScreen();
    const late = app;
    await act(async () => {
      await late.signOut();
    });
    await act(async () => {
      late.setGeneratedSecret(mark);
      await late.refresh("patterns");
    });
    await expectNothingLeft();
  });

  it("keeps the sign-in form and its message when a token is refused", async () => {
    mode = "expired";
    render(<App />);
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Access token"), "wrong");
    vi.mocked(fetch).mockImplementationOnce(() => answer(401, { error: "unknown token" }));
    await user.click(screen.getByRole("button", { name: "Sign in" }));
    expect(await screen.findByText(/unknown token/)).toBeTruthy();
    expect(screen.getByLabelText("Access token")).toHaveValue("wrong");
  });
});
