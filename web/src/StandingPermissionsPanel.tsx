import { FormEvent, useEffect, useState } from "react";
import { getJSON, postJSON } from "./api";
import type { DomainView, StandingPermissionView } from "./types";

export function StandingPermissionsPanel({ domains }: { domains: DomainView[] }) {
  const [rows, setRows] = useState<StandingPermissionView[]>([]);
  const [budgets, setBudgets] = useState<Record<string, Record<string, unknown>>>({});
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [domainId, setDomainId] = useState(String(domains[0]?.id ?? ""));
  const [caseKind, setCaseKind] = useState("*");
  const [action, setAction] = useState("act");
  const [maxAmount, setMaxAmount] = useState("0");
  const [errorLimit, setErrorLimit] = useState("0.1");
  const [endsAt, setEndsAt] = useState("");

  async function refresh() {
    setError("");
    try {
      const listed = (await getJSON("/api/standing-permissions")) as StandingPermissionView[];
      const next = Array.isArray(listed) ? listed : [];
      setRows(next);
      const nextBudgets: Record<string, Record<string, unknown>> = {};
      for (const row of next) {
        if (!row.id) {
          continue;
        }
        nextBudgets[row.id] = (await getJSON(`/api/standing-permissions/${row.id}/budget`)) as Record<string, unknown>;
      }
      setBudgets(nextBudgets);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  useEffect(() => {
    if (!domainId && domains[0]?.id) {
      setDomainId(String(domains[0].id));
    }
  }, [domains, domainId]);

  async function currentConfigurationVersion(id: string): Promise<number> {
    const selected = domains.find((domain) => String(domain.id) === id);
    const configID = String(selected?.current_configuration_id ?? "");
    if (!configID) {
      return 1;
    }
    try {
      const cfg = (await getJSON(`/api/explain/${configID}`)) as { version?: number };
      const version = Number(cfg.version ?? 1);
      return version > 0 ? version : 1;
    } catch {
      return 1;
    }
  }

  async function grant(event: FormEvent) {
    event.preventDefault();
    setError("");
    try {
      const version = await currentConfigurationVersion(domainId);
      await postJSON("/api/standing-permissions", {
        domain_id: domainId,
        case_kind: caseKind,
        action,
        max_amount: Number(maxAmount),
        error_limit: Number(errorLimit),
        ends_at: endsAt,
        configuration_min: version,
        configuration_max: version,
      });
      setNotice("Standing permission granted.");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <section aria-label="Standing permissions">
      <h2>Standing permissions</h2>
      <p>Earned autonomy stays inside configuration, amount, and error-budget limits. Withdraw or extend a grant here.</p>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}
      {rows.length === 0 && <p>No standing permissions are granted.</p>}
      {rows.map((row) => {
        const budget = budgets[String(row.id)] ?? {};
        return (
          <article className="card" key={String(row.id)}>
            <h3>
              {row.domain_id} · {row.case_kind} · {row.action}
            </h3>
            <p>
              Grantor {row.grantor_id} · max {String(row.max_amount ?? 0)} · error limit {String(row.error_limit ?? "")} · ends {row.ends_at || "open"}
            </p>
            <p>
              Uses {String(budget.uses ?? row.uses ?? 0)} · errors {String(budget.errors ?? row.errors ?? 0)} · remaining{" "}
              {String(budget.remaining_budget ?? "")} · {row.withdrawn ? "withdrawn" : row.active === false ? "inactive" : "active"}
            </p>
            <div className="actions">
              {!row.withdrawn && (
                <button
                  type="button"
                  className="danger"
                  onClick={() => {
                    void (async () => {
                      try {
                        await postJSON(`/api/standing-permissions/${row.id}/withdraw`, {});
                        setNotice("Standing permission withdrawn.");
                        await refresh();
                      } catch (err) {
                        setError(err instanceof Error ? err.message : String(err));
                      }
                    })();
                  }}
                >
                  Withdraw
                </button>
              )}
              <button
                type="button"
                onClick={() => {
                  void (async () => {
                    try {
                      await postJSON(`/api/standing-permissions/${row.id}/extend`, {});
                      setNotice("Standing permission extended.");
                      await refresh();
                    } catch (err) {
                      setError(err instanceof Error ? err.message : String(err));
                    }
                  })();
                }}
              >
                Extend
              </button>
            </div>
          </article>
        );
      })}
      <form aria-label="Grant standing permission" onSubmit={(event) => void grant(event)}>
        <label>
          Domain
          <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
            {domains.map((domain) => (
              <option key={String(domain.id)} value={String(domain.id)}>
                {domain.id}
              </option>
            ))}
          </select>
        </label>
        <label>
          Case kind
          <input value={caseKind} onChange={(event) => setCaseKind(event.target.value)} />
        </label>
        <label>
          Action
          <input value={action} onChange={(event) => setAction(event.target.value)} />
        </label>
        <label>
          Max amount
          <input value={maxAmount} onChange={(event) => setMaxAmount(event.target.value)} />
        </label>
        <label>
          Error limit
          <input value={errorLimit} onChange={(event) => setErrorLimit(event.target.value)} />
        </label>
        <label>
          Ends at
          <input value={endsAt} onChange={(event) => setEndsAt(event.target.value)} placeholder="optional RFC3339" />
        </label>
        <button type="submit">Grant standing permission</button>
      </form>
    </section>
  );
}
