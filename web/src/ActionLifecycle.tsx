import { postJSON } from "./api";
import type { Row } from "./types";

export function ActionLifecycle({
  action,
  onDone,
  onError,
}: {
  action: Row;
  onDone: (notice: string) => Promise<void>;
  onError: (message: string) => void;
}) {
  const state = String(action.state ?? "");
  const id = String(action.id ?? "");
  async function run(path: string, body: unknown, notice: string) {
    try {
      await postJSON(path, body);
      await onDone(notice);
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    }
  }
  return (
    <div className="actions">
      {(state === "" || state === "previewed" || state === "draft" || state === "proposed") && (
        <button type="button" onClick={() => void run("/api/preview", { case_id: action.case_id, target: action.target, content: action.content ?? {} }, "Preview recorded.")}>
          Preview
        </button>
      )}
      {(state === "proposed" || state === "previewed" || state === "pending_authorization") && (
        <button type="button" className="primary" onClick={() => void run("/api/authorize", { preview_id: action.preview_id ?? id }, "Authorization recorded.")}>
          Authorize
        </button>
      )}
      {state === "pending_second_approval" && (
        <button type="button" className="primary" onClick={() => void run(`/api/authorizations/${String(action.authorization_id ?? id)}/cosign`, {}, "Cosign recorded.")}>
          Cosign
        </button>
      )}
      {(state === "authorized" || state === "approved") && (
        <button type="button" className="primary" onClick={() => void run("/api/execute", { action_id: id }, "Action executed.")}>
          Execute
        </button>
      )}
      {(state === "sent" || state === "unknown" || state === "executed") && (
        <button type="button" onClick={() => void run("/api/settle", { action_id: id, outcome: "confirmed" }, "Action settled.")}>
          Settle
        </button>
      )}
      <button
        type="button"
        onClick={() => void run(`/api/deliveries/${id}/verify`, {}, "Readback verification recorded.")}
      >
        Verify delivery
      </button>
      <button type="button" className="danger" onClick={() => void run(`/api/deliveries/${id}/undo`, { reason: "operator undo" }, "Delivery undone.")}>
        Undo delivery
      </button>
    </div>
  );
}
