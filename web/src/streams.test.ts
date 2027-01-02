import { afterEach, describe, expect, it, vi } from "vitest";
import { setUnauthorizedHandler } from "./api";
import { catchUp, clearOffsets, loadOffset, reconnectDelay, saveOffset, subscribeStream } from "./streams";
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

describe("live stream recovery", () => {
  const path = "/api/v1/streams/events";
  const reply = (status: number, offset: string) =>
    vi.fn(async () => ({
      ok: status < 300,
      status,
      headers: { get: (name: string) => (name === "Stream-Next-Offset" ? offset : null) },
      text: async () => "",
    }));

  afterEach(() => {
    localStorage.clear();
    setUnauthorizedHandler(null);
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("signs out on 401, keeps the offset, and stops", async () => {
    vi.useFakeTimers();
    const signOut = vi.fn();
    setUnauthorizedHandler(signOut);
    saveOffset(path, "2");
    const fetchMock = reply(401, "9");
    vi.stubGlobal("fetch", fetchMock);
    await expect(catchUp(path)).rejects.toThrow();
    expect(signOut).toHaveBeenCalledTimes(1);
    expect(loadOffset(path)).toBe("2");

    subscribeStream(path, () => undefined);
    await vi.advanceTimersByTimeAsync(120_000);
    expect(fetchMock).toHaveBeenCalledTimes(2);
  });

  it("ignores a 401 that arrives after the visit ended", async () => {
    const signOut = vi.fn();
    setUnauthorizedHandler(signOut);
    vi.stubGlobal("fetch", reply(401, "9"));
    const late = catchUp(path);
    clearOffsets();
    await expect(late).rejects.toThrow("signed out");
    expect(signOut).not.toHaveBeenCalled();
  });

  it("does not save the offset of a failed response", async () => {
    saveOffset(path, "2");
    vi.stubGlobal("fetch", reply(500, "9"));
    await expect(catchUp(path)).rejects.toThrow("500");
    expect(loadOffset(path)).toBe("2");
  });

  it("caps the reconnect delay and adds jitter", () => {
    const random = vi.spyOn(Math, "random").mockReturnValue(1);
    expect([0, 1, 2, 3].map(reconnectDelay)).toEqual([250, 500, 1000, 2000]);
    expect(reconnectDelay(50)).toBe(30_000);
    random.mockReturnValue(0);
    expect(reconnectDelay(50)).toBe(15_000);
  });

  it("backs off while the stream fails and starts over after an event", async () => {
    vi.useFakeTimers();
    vi.spyOn(Math, "random").mockReturnValue(1);
    vi.stubGlobal("fetch", reply(200, "2"));
    const sources: FakeSource[] = [];
    class FakeSource {
      onerror: (() => void) | null = null;
      listeners: Record<string, (event: unknown) => void> = {};
      constructor() {
        sources.push(this);
      }
      addEventListener(name: string, fn: (event: unknown) => void) {
        this.listeners[name] = fn;
      }
      close() {}
    }
    vi.stubGlobal("EventSource", FakeSource);
    const stop = subscribeStream(path, () => undefined);
    await vi.advanceTimersByTimeAsync(0);
    const failThenExpect = async (delay: number) => {
      const before = sources.length;
      sources[before - 1].onerror?.();
      await vi.advanceTimersByTimeAsync(delay - 1);
      expect(sources).toHaveLength(before);
      await vi.advanceTimersByTimeAsync(1);
      expect(sources).toHaveLength(before + 1);
    };
    await failThenExpect(250);
    await failThenExpect(500);
    await failThenExpect(1000);
    sources[sources.length - 1].listeners.control({ data: "{}", lastEventId: "3" });
    await failThenExpect(250);

    sources[sources.length - 1].onerror?.();
    stop();
    const count = sources.length;
    await vi.advanceTimersByTimeAsync(60_000);
    expect(sources).toHaveLength(count);
  });
});
