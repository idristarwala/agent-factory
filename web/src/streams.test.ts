import { afterEach, describe, expect, it, vi } from "vitest";
import { catchUp, loadOffset, saveOffset } from "./streams";
import { casePath, lessonPath, parseRoute, proposalPath } from "./route";

describe("operator routes", () => {
  it("parses shareable workbench URLs", () => {
    expect(parseRoute("/domains/catalog/proposals/prop-1")).toEqual({
      kind: "proposal",
      domainId: "catalog",
      proposalId: "prop-1",
    });
    expect(parseRoute("/cases/case-9")).toEqual({ kind: "case", caseId: "case-9" });
    expect(parseRoute("/lessons/les-2")).toEqual({ kind: "lesson", lessonId: "les-2" });
    expect(proposalPath("catalog", "prop-1")).toBe("/domains/catalog/proposals/prop-1");
    expect(casePath("case-9")).toBe("/cases/case-9");
    expect(lessonPath("les-2")).toBe("/lessons/les-2");
  });
});

describe("durable stream offsets", () => {
  afterEach(() => {
    localStorage.clear();
    vi.unstubAllGlobals();
  });

  it("persists offsets and resumes catch-up without missing events", async () => {
    saveOffset("/api/v1/streams/events", "00000000000000000002");
    expect(loadOffset("/api/v1/streams/events")).toBe("00000000000000000002");
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: true,
        headers: {
          get: (name: string) => (name === "Stream-Next-Offset" ? "00000000000000000003" : name === "Stream-Closed" ? null : null),
        },
        text: async () => JSON.stringify([{ kind: "proposal", id: "prop-2" }]),
      })),
    );
    const caught = await catchUp("/api/v1/streams/events");
    expect(caught.events).toHaveLength(1);
    expect(loadOffset("/api/v1/streams/events")).toBe("00000000000000000003");
  });
});
