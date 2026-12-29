import { useEffect, useState } from "react";
import { getJSON, postJSON } from "./api";
import type { ForceOverrideView, Row } from "./types";

export function QuorumPanel() {
  const [actions, setActions] = useState<Row[]>([]);
  const [overrides, setOverrides] = useState<ForceOverrideView[]>([]);
  const [deferred, setDeferred] = useState<Row[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");

  async function refresh() {
    setError("");
    try {
      const nextActions = (await getJSON("/api/actions")) as Row[];
      setActions(Array.isArray(nextActions) ? nextActions : []);
      const nextOverrides = (await getJSON("/api/overrides")) as ForceOverrideView[];
      setOverrides(Array.isArray(nextOverrides) ? nextOverrides : []);
      const nextDeferred = (await getJSON("/api/deferred?status=pending")) as Row[];
      setDeferred(Array.isArray(nextDeferred) ? nextDeferred : []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  const pendingAuth = actions.filter((row) => String(row.state ?? "") === "pending_second_approval");
  const pendingOverrides = overrides.filter((row) => String(row.status ?? "") === "pending" || String(row.status ?? "") === "pending_second_approval");

  return (
    <section aria-label="Quorum and deferred-action governance">
      <h2>Quorum and deferred actions</h2>
      <p>A second distinct actor and session must cosign high-risk authorizations and force overrides. Deferred tools wait for a person.</p>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}

      <article className="card">
        <h3>Authorization cosign</h3>
        {pendingAuth.length === 0 && <p>No authorizations are waiting for a second person.</p>}
        {pendingAuth.map((row) => (
          <div key={String(row.id)} className="admin-row">
            <p>
              Action {String(row.id)} · case {String(row.case_id ?? "")} · {String(row.target ?? "target")}
            </p>
            <button
              type="button"
              className="primary"
              onClick={() => {
                void (async () => {
                  try {
                    const authorizationID = String(row.authorization_id ?? "");
                    if (!authorizationID) {
                      throw new Error("authorization_id is required to cosign");
                    }
                    await postJSON(`/api/authorizations/${authorizationID}/cosign`, {});
                    setNotice("Authorization cosigned.");
                    await refresh();
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Cosign authorization
            </button>
          </div>
        ))}
      </article>

      <article className="card">
        <h3>Force-override cosign</h3>
        {pendingOverrides.length === 0 && <p>No force overrides are waiting for a second person.</p>}
        {pendingOverrides.map((row) => (
          <div key={String(row.id)} className="admin-row">
            <p>
              {row.kind} · {row.subject_id} · {row.reason}
            </p>
            <button
              type="button"
              className="primary"
              onClick={() => {
                void (async () => {
                  try {
                    await postJSON(`/api/overrides/${row.id}/cosign`, {});
                    setNotice("Override cosigned.");
                    await refresh();
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Cosign override
            </button>
          </div>
        ))}
      </article>

      <article className="card">
        <h3>Deferred tool governance</h3>
        {deferred.length === 0 && <p>No deferred tool calls are waiting.</p>}
        {deferred.map((item) => (
          <div key={String(item.id)} className="admin-row">
            <p>
              {String(item.tool_name ?? "tool")} · {String(item.kind ?? "human_approval")} · case {String(item.case_id ?? "")}
            </p>
            <div className="actions">
              <button
                type="button"
                className="primary"
                onClick={() => {
                  void (async () => {
                    try {
                      const resolved = (await postJSON(`/api/deferred/${item.id}/resolve`, { approved: true, output: { approved: true } })) as {
                        status?: string;
                      };
                      setNotice(resolved.status === "pending_second_approval" ? "Quorum approval recorded; waiting for a second distinct actor." : "Deferred tool approved.");
                      await refresh();
                    } catch (err) {
                      setError(err instanceof Error ? err.message : String(err));
                    }
                  })();
                }}
              >
                Approve deferred tool
              </button>
              <button
                type="button"
                className="danger"
                onClick={() => {
                  void (async () => {
                    try {
                      await postJSON(`/api/deferred/${item.id}/resolve`, { approved: false, output: { approved: false } });
                      setNotice("Deferred tool rejected.");
                      await refresh();
                    } catch (err) {
                      setError(err instanceof Error ? err.message : String(err));
                    }
                  })();
                }}
              >
                Reject deferred tool
              </button>
            </div>
          </div>
        ))}
      </article>
    </section>
  );
}
