import { cleanup, render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { App } from "./App";
import { buildResult, buildSteps, goodEnough, openBuilds, plainStep } from "./builds";
import { csvCells, isLabeled, likelyAnswer, readExamples } from "./examples";

const csv = 'text,Team\n"Broken, and ""wet""",returns\nWrong bill,billing\nNo idea,\n';
const building = { id: "b1", goal: "Sort requests", status: "building", step: "Trying design 1 on 16 past cases", rounds: [], held_out_cases: 8 };

function serve(path: string, given: Record<string, unknown> = {}, authority = "owner") {
  window.history.replaceState({}, "", path);
  const posts: { url: string; body: Record<string, unknown> }[] = [];
  const routes: Record<string, unknown> = {
    "/api/auth/me": { id: "p", name: "Person", role: authority, authorities: [authority] },
    "/api/status": { counts: {}, provider: "openai", default_build_limit_usd: 25, default_build_tokens: 3000000 },
    "/api/domains": [],
    ...given,
  };
  vi.stubGlobal(
    "fetch",
    vi.fn((input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input).split("?")[0];
      const key = init?.method === "POST" ? `POST ${url}` : url;
      if (init?.method === "POST") {
        posts.push({ url, body: JSON.parse(String(init.body)) as Record<string, unknown> });
      }
      const reply = routes[key] ?? [];
      const bad = reply === "fails";
      return Promise.resolve({ ok: !bad, status: bad ? 400 : 200, statusText: "", text: async () => JSON.stringify(bad ? { error: "no model" } : reply) } as Response);
    }),
  );
  render(<App />);
  return { posts, routes };
}

afterEach(() => {
  cleanup();
  vi.useRealTimers();
  vi.unstubAllGlobals();
  window.history.replaceState({}, "", "/");
});

describe("starting a goal", () => {
  it("leads an owner from an empty Home to a filled-in goal, and spends nothing before a second yes", async () => {
    const { posts } = serve("/", { "POST /api/swarms/builds": building, "/api/swarms/builds/b1": building });
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: /Sort incoming requests/ }));
    expect(await screen.findByLabelText("Your goal")).toHaveValue("Send every incoming request to the right team.");
    await user.upload(screen.getByLabelText("Choose a file"), new File([csv], "old.csv", { type: "text/csv" }));
    expect(await screen.findByText(/3 rows|0 examples/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Build my agents" })).toBeDisabled();
    await user.selectOptions(screen.getByLabelText("Which column has the right answer?"), "Team");
    expect(screen.getByText(/1 row has no answer and will be left out/)).toBeTruthy();
    expect(screen.getByText("The first one is answered “returns”.")).toBeTruthy();
    await user.click(screen.getByRole("switch", { name: /Ask me before changing answers or rules/ }));
    await user.type(screen.getByLabelText(/Rules you already know/), "Bills go to billing{enter}{enter}Be quick");
    expect(screen.getByRole("switch", { name: /No spending limit/ })).toHaveAttribute("aria-checked", "false");
    await user.click(screen.getByRole("button", { name: "Build my agents" }));

    const confirm = screen.getByRole("region", { name: "Before it starts" });
    expect(confirm).toHaveTextContent("This spends money");
    expect(confirm).toHaveTextContent("With 2 examples, it can try up to 6 answers");
    expect(confirm).toHaveTextContent("stops when it has spent about $25, or used about 3,000,000 tokens");
    expect(screen.getByLabelText(/Spending limit/)).toHaveValue(null);
    expect(within(confirm).getByRole("button", { name: "Not yet" })).toHaveFocus();
    expect(screen.getByLabelText("Your goal")).toBeDisabled();
    expect(posts).toEqual([]);
    await user.click(within(confirm).getByRole("button", { name: "Yes, start building" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Building your agents" })).toBeTruthy();
    expect(window.location.pathname).toBe("/builds/b1");
    expect(posts).toEqual([
      {
        url: "/api/swarms/builds",
        body: {
          goal: "Send every incoming request to the right team.",
          cases: [
            { text: 'Broken, and "wet"', Team: "returns" },
            { text: "Wrong bill", Team: "billing" },
          ],
          answer_column: "Team",
          rules: ["Bills go to billing", "Be quick"],
          governance_mode: "human_governed",
        },
      },
    ]);
  });

  it("lets the owner set a spending limit, and refuses one that is not greater than zero", async () => {
    const { posts } = serve("/start", { "POST /api/swarms/builds": building, "/api/swarms/builds/b1": building, "/api/status": { counts: {}, provider: "openai", default_build_limit_usd: 40, default_build_tokens: 3000000 } });
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Your goal"), "Sort requests");
    expect(screen.getByText(/Leave it empty to use \$40/)).toBeTruthy();
    await user.type(screen.getByLabelText(/Spending limit/), "0");
    expect(screen.getByText("A spending limit must be greater than zero.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Build my agents" })).toBeDisabled();
    await user.clear(screen.getByLabelText(/Spending limit/));
    await user.type(screen.getByLabelText(/Spending limit/), "12.5");
    await user.click(screen.getByRole("button", { name: "Build my agents" }));
    const confirm = screen.getByRole("region", { name: "Before it starts" });
    expect(confirm).toHaveTextContent("stops when it has spent about $12.50");
    await user.click(within(confirm).getByRole("button", { name: "Yes, start building" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Building your agents" })).toBeTruthy();
    expect(posts[0].body.spending_limit).toBe(12.5);
  });

  it("lets the owner set a token limit, and refuses one that is not a whole number greater than zero", async () => {
    const { posts } = serve("/start", { "POST /api/swarms/builds": building, "/api/swarms/builds/b1": building });
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Your goal"), "Sort requests");
    expect(screen.getByText(/Leave it empty to use 3,000,000/)).toBeTruthy();
    await user.type(screen.getByLabelText(/Token limit/), "0");
    expect(screen.getByText("A token limit must be a whole number greater than zero.")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Build my agents" })).toBeDisabled();
    await user.clear(screen.getByLabelText(/Token limit/));
    await user.type(screen.getByLabelText(/Token limit/), "4500000");
    await user.click(screen.getByRole("button", { name: "Build my agents" }));
    const confirm = screen.getByRole("region", { name: "Before it starts" });
    expect(confirm).toHaveTextContent("used about 4,500,000 tokens");
    await user.click(within(confirm).getByRole("button", { name: "Yes, start building" }));
    expect(await screen.findByRole("heading", { level: 1, name: "Building your agents" })).toBeTruthy();
    expect(posts[0].body.max_tokens).toBe(4500000);
  });

  it("scales the empty token limit with a larger spending limit", async () => {
    serve("/start", { "POST /api/swarms/builds": building, "/api/swarms/builds/b1": building });
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Your goal"), "Sort requests");
    await user.type(screen.getByLabelText(/Spending limit/), "225");
    expect(screen.getByText(/Leave it empty to use 27,000,000/)).toBeTruthy();
  });

  it("says what went wrong and keeps what was typed", async () => {
    serve("/start", { "POST /api/swarms/builds": "fails", "/api/status": { counts: {}, provider: "offline" } });
    const user = userEvent.setup();
    expect(await screen.findByText(/No AI model is connected/)).toBeTruthy();
    await user.upload(screen.getByLabelText("Choose a file"), new File(["a,b\n1\n"], "bad.csv"));
    expect(await screen.findByText("Example 1 has 1 cells, but there are 2 column names.")).toBeTruthy();
    await user.type(screen.getByLabelText("Your goal"), "Sort mail");
    await user.click(screen.getByRole("button", { name: "Build my agents" }));
    await user.click(screen.getByRole("button", { name: "Yes, start building" }));
    expect(await screen.findByText("Nothing was started: no model")).toBeTruthy();
    expect(screen.getByLabelText("Your goal")).toHaveValue("Sort mail");
  });

  it("says that nothing stops the spending when a person chose no limit", async () => {
    const { posts } = serve("/start", { "POST /api/swarms/builds": building, "/api/swarms/builds/b1": building });
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Your goal"), "Sort requests");
    await user.type(screen.getByLabelText(/^Spending limit/), "12.5");
    await user.click(screen.getByRole("switch", { name: /No spending limit/ }));
    expect(screen.queryByLabelText(/^Spending limit/)).toBeNull();
    await user.click(screen.getByRole("button", { name: "Build my agents" }));
    const confirm = screen.getByRole("region", { name: "Before it starts" });
    expect(confirm).toHaveTextContent("You chose no spending limit, so it stops only when its tests are finished, or when it has used about 3,000,000 tokens.");
    expect(confirm).not.toHaveTextContent("$25");
    await user.click(within(confirm).getByRole("button", { name: "Yes, start building" }));
    await screen.findByRole("heading", { level: 1, name: "Building your agents" });
    expect(posts).toHaveLength(1);
    expect(posts[0].body).toMatchObject({ unlimited_spending: true });
    expect(posts[0].body.spending_limit).toBeUndefined();
  });

  it("is only for an owner", async () => {
    serve("/start", {}, "expert");
    expect(await screen.findByText(/Only an owner can start a goal/)).toBeTruthy();
    cleanup();
    serve("/", {}, "expert");
    expect(await screen.findByText(/Ask the person who runs Agent Factory/)).toBeTruthy();
    expect(screen.queryByRole("button", { name: /Start a goal|Describe my own goal/ })).toBeNull();
  });
});

describe("following a build", () => {
  it("shows builds in progress on Home and opens one", async () => {
    serve("/", { "/api/swarms/builds": [building], "/api/swarms/builds/b1": building });
    const user = userEvent.setup();
    await user.click(await screen.findByRole("button", { name: /Sort requests Trying design 1 on 16 past examples/ }));
    expect(await screen.findByRole("list", { name: "Progress" })).toBeTruthy();
    expect(screen.getByText("Working on it now").closest("li")).toHaveAttribute("aria-current", "step");
  });

  it("shows the build's own test on Home, and does not call a goal untested when that could not be read", async () => {
    const goal = { id: "d", goal: "Sort requests", team_mode: "single" };
    const done = { ...building, domain_id: "d", status: "ready", single: { correct: 6, total: 8 } };
    serve("/", { "/api/domains": [goal], "/api/swarms/builds": [done] });
    await waitFor(() => expect(screen.getByRole("region", { name: "Test result" })).toHaveTextContent("6of 8 test requests answered correctly"));
    cleanup();
    serve("/", { "/api/domains": [goal], "/api/swarms/builds": "fails" });
    expect(await screen.findByText("Test results could not be loaded.")).toBeTruthy();
  });

  it("does not take unread builds for a first visit", async () => {
    serve("/", { "/api/swarms/builds": "fails" });
    expect(await screen.findByText(/could not be loaded: goals being built/)).toBeTruthy();
    expect(screen.queryByText("What should your agents do?")).toBeNull();
  });

  it("shows past answers the agents corrected, and lets an owner put one back", async () => {
    const check = { case_id: "past-1", input: { title: "Red mug" }, recorded: { color: "blue", size: "L" }, suggested: { color: "red", size: "L" }, answer: { color: "red", size: "L" }, status: "corrected", reason: "The title says red." };
    const { posts } = serve("/builds/b1", {
      "/api/swarms/builds/b1": { ...building, domain_id: "d", status: "ready", answer_checks: [check] },
      "/api/domains/d/past-answers": [check],
      "POST /api/domains/d/past-answers": { ...check, status: "settled", answer: check.recorded },
    });
    const list = await screen.findByRole("region", { name: "Past answers that looked wrong" });
    expect(list).toHaveTextContent("Color: old answer blue new answer red");
    expect(list).not.toHaveTextContent("Size");
    expect(list).toHaveTextContent("The new answer is in use.");
    await userEvent.setup().click(within(list).getByRole("button", { name: "Use the old answer for Red mug" }));
    expect(await within(list).findByText(/The old answer is in use/)).toBeTruthy();
    expect(posts).toEqual([{ url: "/api/domains/d/past-answers", body: { case_id: "past-1", choice: "restore" } }]);
  });

  it("says which examples were graded by what really happened", async () => {
    serve("/builds/b1", { "/api/swarms/builds/b1": { ...building, domain_id: "d", status: "ready", outcome_cases: 3, outcome_sources: [{ source: "sales ledger" }, { source: "sales ledger" }, { source: "scale" }] } });
    expect(await screen.findByText("3 examples were graded by what really happened, according to sales ledger, scale.")).toBeTruthy();
  });

  it("asks to settle a past answer that waits, and lets only an owner do it", async () => {
    const check = { case_id: "past-1", input: { title: "Red mug" }, recorded: "blue", suggested: "red", status: "waiting", reason: "The title says red." };
    const routes = { "/api/swarms/builds/b1": { ...building, domain_id: "d", status: "ready", answer_checks: [check] }, "/api/domains/d/past-answers": [check] };
    serve("/builds/b1", routes);
    expect(await screen.findByRole("heading", { name: "1 past answer to settle" })).toBeTruthy();
    expect(screen.getByRole("button", { name: "Use the new answer for Red mug" })).toBeEnabled();
    expect(screen.getByRole("button", { name: "Use the old answer for Red mug" })).toBeEnabled();
    cleanup();
    serve("/builds/b1", routes, "expert");
    expect(await screen.findByRole("heading", { name: "1 past answer to settle" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: /answer for Red mug/ })).toBeNull();
  });

  it("says when a change was dropped, without the score of the dropped design", async () => {
    const improve = { ...building, kind: "improve", assumptions: ["Late means 30 days"] };
    serve("/builds/b1", { "/api/swarms/builds/b1": { ...improve, status: "ready", reason: "unchanged: the new design did not do better on the held-back cases; past answers corrected because the evidence contradicts them: 1", single: { correct: 2, total: 8 } } });
    expect(await screen.findByRole("heading", { level: 1, name: "Nothing changed" })).toBeTruthy();
    expect(screen.getByText("The agents you had are still in use, because the new design did not do better on examples they had not seen.")).toBeTruthy();
    expect(screen.queryByText(/2 of 8|Late means/)).toBeNull();
    cleanup();
    serve("/builds/b1", { "/api/swarms/builds/b1": { ...improve, status: "failed", reason: "the model stopped" } });
    expect(await screen.findByRole("heading", { level: 1, name: "Your agents were not improved" })).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Try again" })).toBeNull();
  });

  it("keeps reading until the build ends, then says how good the agents are", async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const { routes } = serve("/builds/b1", { "/api/swarms/builds/b1": { ...building, spending_limit: 40, cost_usd: 1.25, max_tokens: 4000000, total_tokens: 1200 } });
    expect(await screen.findByRole("heading", { level: 1, name: "Building your agents" })).toBeTruthy();
    expect(screen.getByText("Spending limit $40, spent $1.25.")).toBeTruthy();
    expect(screen.getByText("Token limit 4,000,000, used 1,200.")).toBeTruthy();
    routes["/api/swarms/builds/b1"] = { ...building, status: "ready", team_kept: true, spending_limit: 40, cost_usd: 1.25, single: { correct: 5, total: 8 }, team: { correct: 7, total: 8 }, assumptions: ["Late means store_credit"] };
    await vi.advanceTimersByTimeAsync(4100);
    expect(await screen.findByRole("heading", { level: 1, name: "Your agents are built" })).toBeTruthy();
    expect(screen.getByText(/They got 7 of 8 right on examples they had not seen\. That is a small test/)).toBeTruthy();
    expect(screen.getByText("Late means store credit")).toBeTruthy();
  });

  it("answers the factory's questions with the same examples", async () => {
    const asks = { ...building, status: "needs_answers", questions: ["Who handles late bills?"] };
    const { posts, routes } = serve("/start", { "POST /api/swarms/builds": asks, "/api/swarms/builds/b1": asks });
    const user = userEvent.setup();
    await user.type(await screen.findByLabelText("Your goal"), "Sort requests");
    await user.upload(screen.getByLabelText("Choose a file"), new File(['[{"text":"a","answer":"x"}]'], "a.json"));
    await screen.findByText("1 example");
    await user.click(screen.getByRole("button", { name: "Build my agents" }));
    await user.click(screen.getByRole("button", { name: "Yes, start building" }));
    expect(await screen.findByRole("heading", { level: 1, name: "The factory has a question" })).toBeTruthy();
    const send = screen.getByRole("button", { name: "Answer and start building" });
    expect(send).toBeDisabled();
    expect(screen.getByRole("form", { name: "Questions" })).toHaveTextContent("spends money");
    await user.click(screen.getByRole("button", { name: /You decide/ }));
    routes["POST /api/swarms/builds"] = { ...building, id: "b2" };
    routes["/api/swarms/builds/b2"] = { ...building, id: "b2" };
    await user.click(send);
    await waitFor(() => expect(window.location.pathname).toBe("/builds/b2"));
    expect(posts[1].body).toMatchObject({ goal: "Sort requests", cases: [{ text: "a", answer: "x" }], answer_column: "answer" });
    expect(posts[1].body.answers).toEqual({ "Who handles late bills?": "Use your best judgment, and list it as an assumption." });
  });

  it("says when the examples are gone, and why a build failed", async () => {
    serve("/builds/b1", { "/api/swarms/builds/b1": { ...building, status: "needs_answers", questions: ["Who?"] } });
    const user = userEvent.setup();
    expect(await screen.findByText(/What you added was not kept/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Start again" }));
    expect(await screen.findByLabelText("Your goal")).toHaveValue("Sort requests");
    cleanup();
    serve("/builds/b1", { "/api/swarms/builds/b1": { ...building, status: "failed", reason: "no design loaded" } });
    expect(await screen.findByText("no design loaded")).toBeTruthy();
  });
});

describe("reading examples and builds", () => {
  it("reads CSV and JSON the way the command line does", () => {
    expect(csvCells('a,b\r\n"x\ny",2\r\n\r\n')).toEqual([["a", "b"], ["x\ny", "2"]]);
    expect(readExamples("a.csv", "\ufeffcode,n,ok,none\n00123,4.5,TRUE,\n")).toEqual([{ code: "00123", n: 4.5, ok: true, none: null }]);
    expect(readExamples("a.jsonl", '{"a":1}\n{"a":2}\n')).toEqual([{ a: 1 }, { a: 2 }]);
    expect(() => readExamples("a.csv", '"open')).toThrow("never ends");
    expect(() => readExamples("a.txt", "hello")).toThrow("could not be read");
    expect(() => readExamples("a.csv", " ")).toThrow("empty");
    expect(isLabeled({ input: { a: 1 }, expected: "x" })).toBe(true);
    expect(isLabeled({ evidence: [], expected: "x" })).toBe(true);
    expect(isLabeled({ a: 1, expected: "x" })).toBe(false);
    expect(readExamples("a.csv", "input,expected\nBroken item,returns\n").some(isLabeled)).toBe(false);
    expect(likelyAnswer(["input", "expected"])).toBe("expected");
    expect([likelyAnswer(["a", "label", "answer"]), likelyAnswer(["Answer"]), likelyAnswer(["a"])]).toEqual(["answer", "Answer", ""]);
  });

  it("puts each design and the final test in order", () => {
    const rounds = [{ round: 1, error: "bad" }, { round: 2, practice: { correct: 12, total: 16 }, change: "Added a photo check" }];
    expect(buildSteps({ ...building, rounds, step: "Testing on 8 past cases the steward has not seen" }).map((step) => [step.title, step.detail, step.state])).toEqual([
      ["First design", "It did not work, so it was not used.", "done"],
      ["Second design", "12 of 16 right in practice. Added a photo check", "done"],
      ["Final test", "On examples your agents have not seen", "now"],
    ]);
    expect(plainStep("Designing the agents, try 2 of 3")).toBe("Designing the agents, design 2 of at most 3");
  });

  it("does not praise a poor or missing test", () => {
    expect(buildResult({ single: { correct: 20, total: 40 } })).toContain("too many mistakes to rely on");
    expect(buildResult({})).toContain("not tested");
    expect(buildResult({ reason: "not finally tested: one agent answers and the team waits until a test shows that it helps, because the build was cancelled" })).toContain("not finally tested");
    expect(buildResult({ goal_met: false, single: { correct: 36, total: 40 } })).toContain("no better than always giving the most common answer");
    expect([goodEnough({ single: { correct: 20, total: 40 } }), goodEnough({ goal_met: true, single: { correct: 0, total: 40 } }), goodEnough({})]).toEqual([false, true, true]);
    expect(buildResult({ single: { correct: 39, total: 40 }, team: { correct: 10, total: 40 } })).toBe("They got 39 of 40 right on examples they had not seen.");
    expect(buildResult({ goal_met: false, single: { numbers: 8, closeness: 7.7, total: 8 }, baseline: { numbers: 8, closeness: 7.7, total: 8 }, design_rate: 0.96, baseline_rate: 0.96, skill: 0, min_skill: 0.1 })).toContain("no better than repeating today's value");
    expect(buildResult({ goal_met: false, single: { numbers: 8, closeness: 5, total: 8 }, baseline: { numbers: 8, closeness: 4, total: 8 }, design_rate: 0.62, baseline_rate: 0.5, skill: 0.24, min_skill: 0.1 })).toContain("too many mistakes to rely on");
    expect(buildResult({ goal_met: true, single: { numbers: 8, closeness: 8, total: 8 }, baseline: { numbers: 8, closeness: 7.7, total: 8 }, design_rate: 1, baseline_rate: 0.96, skill: 1, min_skill: 0.1 })).toContain("skill 100% (needs 10%)");
  });

  it("drops a question that a newer build answered", () => {
    const asks = { id: "a", goal: "g", status: "needs_answers", created_at: "1" };
    expect(openBuilds([asks])).toHaveLength(1);
    expect(openBuilds([asks, { id: "b", goal: "g", status: "ready", created_at: "2" }])).toEqual([]);
  });
});
