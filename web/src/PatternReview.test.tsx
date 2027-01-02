import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PatternReview } from "./PatternReview";

afterEach(() => {
  cleanup();
});

const pattern = {
  id: "fnd-1",
  domain_id: "retail",
  statement: "Late deliveries cluster in the west slice",
  slice: "west",
  mechanism: "carrier delay",
  status: "validated",
  validation_status: "supports",
  verdict: "supports",
  external: true,
  untrusted: true,
  raw_p: 0.01,
  adjusted_p: 0.03,
  holdout: { partition: "validation" },
  match: { verdict: "supports" },
  claimed_statistics: { p_value: 0.001, verified: false },
  verified_statistics: { raw_p: 0.01, adjusted_p: 0.03 },
  supporting: [{ ref: "case-1", note: "token=SECRET" }],
  contradicting: [],
  hypotheses: [{ statement: "west delays", raw_p: 0.01, adjusted_p: 0.03, status: "tested" }],
  monitor: { state: "expired", history: [{ at: "t1", state: "expired", support: 4, effect_size: 0.1 }] },
  audit: [{ created_at: "t0", actor_id: "owner-1", action: "submit", reason: "external finding submitted" }],
};

describe("PatternReview", () => {
  it("marks an unverified finding", () => {
    const open = { ...pattern, verified: false, status: "unverified", validation_status: "inconclusive", verdict: "" };
    render(
      <PatternReview patterns={[open]} alerts={[]} loading={false} error="" canReview={false} onOpen={vi.fn()} onReview={vi.fn()} onAck={vi.fn()} selected={open} />,
    );
    expect(screen.getAllByText("Unverified").length).toBeGreaterThan(0);
  });

  it("says when a pattern is a past event and why it was confirmed", () => {
    const past = { ...pattern, event_over: true, reason: "the event started and ended before the holdout" };
    render(
      <PatternReview patterns={[past]} alerts={[]} loading={false} error="" canReview={false} onOpen={vi.fn()} onReview={vi.fn()} onAck={vi.fn()} selected={past} />,
    );
    expect(screen.getByText("Past event")).toBeTruthy();
    expect(screen.getByText("Past event, already over")).toBeTruthy();
    expect(screen.getByText(/started and ended before the holdout/)).toBeTruthy();
  });

  it("lists, filters, and shows evidence, stats, hypotheses, and review actions", async () => {
    const user = userEvent.setup();
    const onOpen = vi.fn();
    const onReview = vi.fn();
    const onAck = vi.fn();
    render(
      <PatternReview
        patterns={[pattern, { id: "fnd-2", domain_id: "other", statement: "Noise", status: "submitted", validation_status: "inconclusive" }]}
        alerts={[{ id: "pal-1", title: "Confirmed pattern expired", body: "original and current stats", acknowledged: false }]}
        loading={false}
        error=""
        canReview
        onOpen={onOpen}
        onReview={onReview}
        onAck={onAck}
        selected={pattern}
      />,
    );
    expect(screen.getAllByText(/Late deliveries cluster/).length).toBeGreaterThan(0);
    expect(screen.getAllByText(/Externally submitted/).length).toBeGreaterThan(0);
    expect(screen.getByText(/FDR-adjusted p/)).toBeTruthy();
    expect(screen.getByText(/Holdout/)).toBeTruthy();
    expect(screen.getByText(/Matched controls/)).toBeTruthy();
    expect(screen.getByText(/west delays/)).toBeTruthy();
    expect(screen.getByText(/Expired/)).toBeTruthy();
    expect(screen.getByText(/owner-1 submit/)).toBeTruthy();
    expect(screen.getByText(/\[redacted\]/)).toBeTruthy();
    expect(screen.getByRole("link", { name: "Open HTML report" })).toHaveAttribute("href", "/api/patterns/fnd-1/report");
    await user.click(screen.getByRole("button", { name: "Approve" }));
    expect(onReview).toHaveBeenCalledWith("fnd-1", "approve", "", "");
    await user.click(screen.getByRole("button", { name: "Reject" }));
    expect(onReview).toHaveBeenCalledWith("fnd-1", "reject", "rejected", "");
    await user.click(screen.getByRole("button", { name: "Annotate" }));
    expect(onReview).toHaveBeenCalledWith("fnd-1", "annotate", "", "annotation");
    await user.click(screen.getByRole("button", { name: "Acknowledge" }));
    expect(onAck).toHaveBeenCalledWith("pal-1");
    await user.type(screen.getByLabelText("Filter patterns by domain"), "retail");
    expect(screen.queryByText("Noise")).toBeNull();
  });

  it("handles loading, empty, error, and read-only states", () => {
    const { rerender } = render(
      <PatternReview patterns={[]} alerts={[]} loading error="" canReview={false} onOpen={() => undefined} onReview={() => undefined} onAck={() => undefined} selected={null} />,
    );
    expect(screen.getByText(/Loading discovered patterns/)).toBeTruthy();
    rerender(
      <PatternReview patterns={[]} alerts={[]} loading={false} error="tenant refused" canReview={false} onOpen={() => undefined} onReview={() => undefined} onAck={() => undefined} selected={null} />,
    );
    expect(screen.getByRole("alert").textContent).toMatch(/tenant refused/);
    expect(screen.getByRole("heading", { name: "Discovered patterns" })).toBeTruthy();
    rerender(
      <PatternReview patterns={[]} alerts={[]} loading={false} error="" canReview={false} onOpen={() => undefined} onReview={() => undefined} onAck={() => undefined} selected={pattern} />,
    );
    expect(screen.getByText(/No discovered patterns match/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Approve" })).toHaveProperty("disabled", true);
    expect(screen.getByRole("button", { name: "Annotate" })).toHaveProperty("disabled", true);
  });
});
