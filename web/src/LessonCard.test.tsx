import { cleanup, render, screen } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { afterEach, describe, expect, it, vi } from "vitest";
import { LessonCard } from "./LessonCard";

describe("lesson activation review", () => {
  afterEach(() => {
    cleanup();
  });

  it("does not approve until each changed case is shown and accepted", async () => {
    const user = userEvent.setup();
    const onApprove = vi.fn();
    const { rerender } = render(
      <LessonCard
        lesson={{ id: "les-1", statement: "Keep sale prices", state: "under_assessment", kind: "judgment" }}
        detail={null}
        preview={null}
        onInspect={() => undefined}
        onAssess={() => undefined}
        onApprove={onApprove}
        onReject={() => undefined}
        onPause={() => undefined}
        onConfirm={() => undefined}
        onClassify={() => undefined}
      />,
    );

    expect(screen.getByRole("button", { name: "Approve and activate" })).toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Approve and activate" }));
    expect(onApprove).not.toHaveBeenCalled();

    rerender(
      <LessonCard
        lesson={{ id: "les-1", statement: "Keep sale prices", state: "under_assessment", kind: "judgment" }}
        detail={null}
        preview={{
          delta: 0.2,
          harm: 0,
          h_max: 0.08,
          changed_settled_decisions: ["case-1"],
          changed_decisions: [
            {
              case_id: "case-1",
              before: { sale_price: 9, sku: "ABC-12" },
              after: { sale_price: 12, sku: "ABC-12" },
              outcome: "improved",
            },
          ],
        }}
        onInspect={() => undefined}
        onAssess={() => undefined}
        onApprove={onApprove}
        onReject={() => undefined}
        onPause={() => undefined}
        onConfirm={() => undefined}
        onClassify={() => undefined}
      />,
    );

    expect(screen.getByText("Before: sale_price 9, sku ABC-12")).toBeTruthy();
    expect(screen.getByText("After: sale_price 12, sku ABC-12")).toBeTruthy();
    expect(screen.getByText("Case case-1 · improved")).toBeTruthy();
    expect(screen.getByRole("button", { name: "Approve and activate" })).toBeDisabled();

    await user.click(screen.getByLabelText("Accept this change"));
    expect(screen.getByRole("button", { name: "Approve and activate" })).not.toBeDisabled();
    await user.click(screen.getByRole("button", { name: "Approve and activate" }));
    expect(onApprove).toHaveBeenCalledWith(false, "", ["case-1"]);
  });
});
