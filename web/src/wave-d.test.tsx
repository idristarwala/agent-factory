import { cleanup, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { CaseDetail } from "./CaseDetail";
import { ConflictsPanel } from "./ConflictsPanel";
import { LessonCard } from "./LessonCard";
import { subscribeStream } from "./streams";

describe("wave D UI contracts", () => {
  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    localStorage.clear();
  });

  it("settles a conflict when the record id is present", async () => {
    const settled: string[] = [];
    render(
      <ConflictsPanel
        conflicts={[{ id: "les-1", rule: "ask the people who own the lessons", winner: "les-1" }]}
        onSettle={(id) => settled.push(id)}
      />,
    );
    expect(screen.getByRole("button", { name: "Settle conflict" })).not.toBeDisabled();
  });

  it("reads case evidence from the explain payload shape", () => {
    render(
      <CaseDetail
        detail={{
          id: "case-1",
          condition: "waiting_for_outside",
          domain_id: "catalog",
          evidence: [{ id: "ev-1", name: "barcode", status: "present", value: "123" }],
        }}
        onClose={() => undefined}
        onTurn={() => undefined}
        onObserve={() => undefined}
      />,
    );
    expect(screen.getByText("barcode: Found = 123")).toBeTruthy();
  });

  it("links a case to its trace only when a viewer is set", () => {
    const detail = { id: "case-1", condition: "waiting_for_outside", domain_id: "catalog", trace_id: "0af7651916cd43dd8448eb211c80319c" };
    const props = { onClose: () => undefined, onTurn: () => undefined, onObserve: () => undefined };
    const view = render(<CaseDetail detail={detail} {...props} />);
    expect(screen.getByText(detail.trace_id)).toBeTruthy();
    expect(screen.queryByRole("link", { name: "Open trace" })).toBeNull();
    view.rerender(<CaseDetail detail={{ ...detail, trace_url: `http://localhost:16686/trace/${detail.trace_id}` }} {...props} />);
    expect(screen.getByRole("link", { name: "Open trace" })).toHaveAttribute("href", `http://localhost:16686/trace/${detail.trace_id}`);
  });

  it("does not offer the invalid preference lesson kind", () => {
    render(
      <LessonCard
        lesson={{ id: "les-1", statement: "Split widths", state: "understood", kind: "judgment" }}
        detail={null}
        preview={null}
        onInspect={() => undefined}
        onAssess={() => undefined}
        onApprove={() => undefined}
        onReject={() => undefined}
        onPause={() => undefined}
        onConfirm={() => undefined}
        onClassify={() => undefined}
      />,
    );
    expect(screen.queryByRole("option", { name: "Preference" })).toBeNull();
    expect(screen.getByRole("option", { name: "Judgment" })).toBeTruthy();
  });

  it("reconnects EventSource from the saved offset after an error", async () => {
    localStorage.setItem("af.stream.offset./api/v1/streams/events", "0002");
    const urls: string[] = [];
    class FakeEventSource {
      url: string;
      onerror: ((event: Event) => void) | null = null;
      constructor(url: string) {
        this.url = url;
        urls.push(url);
        queueMicrotask(() => this.onerror?.(new Event("error")));
      }
      addEventListener() {}
      close() {}
    }
    vi.stubGlobal("EventSource", FakeEventSource);
    vi.stubGlobal(
      "fetch",
      vi.fn(async () => ({
        ok: true,
        headers: { get: () => "0002" },
        text: async () => "",
      })),
    );
    const stop = subscribeStream("/api/v1/streams/events", () => undefined);
    await vi.waitFor(() => expect(urls.length).toBeGreaterThan(1));
    expect(urls[0]).toContain("offset=0002");
    expect(urls[1]).toContain("offset=0002");
    expect(urls.some((url) => url.includes("offset=0") && !url.includes("offset=0002"))).toBe(false);
    stop();
  });
});
