import { render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { DriftPanel } from "./DriftPanel";

describe("DriftPanel", () => {
  it("shows live harm, circuit-breaker events, and mined gaps", async () => {
    const user = userEvent.setup();
    const onMine = vi.fn();
    const onDraft = vi.fn();
    render(
      <DriftPanel
        metrics={[{ id: "d:lesson:les-1", lesson_id: "les-1", harm: 0.4, h_max: 0.05, samples: 5 }]}
        breakers={[{ id: "brk-1", lesson_id: "les-1", harm: 0.4, reason: "rolling live harm breached the domain h_max" }]}
        notifications={[{ id: "ntf-1", title: "Lesson paused by the live harm circuit-breaker", body: "Lesson les-1 was paused" }]}
        gaps={[{ id: "gap-1", kind: "rejected_proposal", suspected_missing: "a policy decision by people", example_case_ids: ["c1", "c2"] }]}
        domains={[{ id: "product-grouping" }]}
        onMine={onMine}
        onDraft={onDraft}
      />,
    );
    expect(screen.getByText(/les-1: harm 0.4/)).toBeTruthy();
    expect(screen.getByText(/rolling live harm breached the domain h_max/)).toBeTruthy();
    expect(screen.getByText(/Lesson paused by the live harm circuit-breaker/)).toBeTruthy();
    expect(screen.getByText(/rejected_proposal/)).toBeTruthy();
    await user.click(screen.getByRole("button", { name: "Mine failure gaps" }));
    expect(onMine).toHaveBeenCalledWith("product-grouping");
    await user.click(screen.getByRole("button", { name: "Draft lesson" }));
    expect(onDraft).toHaveBeenCalledWith("gap-1", "lesson");
  });
});
