import { useEffect, useState, type FormEvent } from "react";
import { getJSON, postJSON } from "./api";
import type { SpendingView } from "./types";

type Props = { domainId: string; canChange: boolean };

const dollars = (amount: number | undefined) => `$${(amount ?? 0).toFixed(2)}`;

/** What a goal has spent, its limit, and a way for an owner to change or lift it. */
export function Spending({ domainId, canChange }: Props) {
  const path = `/api/domains/${encodeURIComponent(domainId)}/spending`;
  const [spending, setSpending] = useState<SpendingView | null>(null);
  const [changing, setChanging] = useState(false);
  const [limit, setLimit] = useState("");
  const [unlimited, setUnlimited] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    let current = true;
    getJSON(path).then(
      (data) => current && setSpending(data as SpendingView),
      (err: unknown) => current && setError(`Spending could not be loaded: ${err instanceof Error ? err.message : String(err)}`),
    );
    return () => {
      current = false;
    };
  }, [path]);

  function open() {
    setLimit(spending?.spending_limit ? String(spending.spending_limit) : "");
    setUnlimited(spending?.unlimited_spending ?? false);
    setChanging(true);
  }

  async function save(event: FormEvent) {
    event.preventDefault();
    setBusy(true);
    setError("");
    try {
      setSpending((await postJSON(path, unlimited ? { unlimited_spending: true } : { spending_limit: Number(limit) })) as SpendingView);
      setChanging(false);
    } catch (err) {
      setError(`Nothing was changed: ${err instanceof Error ? err.message : String(err)}`);
    } finally {
      setBusy(false);
    }
  }

  const problem = error && (
    <p role="alert" className="row-warning">
      {error}
    </p>
  );
  if (!spending) {
    return problem || null;
  }
  return (
    <section className="stack" aria-label="Spending">
      <div className="row panel">
        <span className="row-text">
          <span className="row-title">Spending</span>{" "}
          <span className="row-detail">
            {spending.unlimited_spending ? `${dollars(spending.spent_usd)} so far. There is no limit.` : `${dollars(spending.spent_usd)} of ${dollars(spending.spending_limit)}`}
          </span>
        </span>
        {canChange && !changing && (
          <button type="button" className="text-button" onClick={open}>
            Change limit
          </button>
        )}
      </div>
      {problem}
      {changing && (
        <form className="change-form" onSubmit={(event) => void save(event)}>
          <NoLimitSwitch on={unlimited} onChange={setUnlimited} detail="Nothing will stop your agents from spending. You still see what they spent." />
          {!unlimited && (
            <label>
              Limit in dollars
              <input type="number" min="0.01" step="any" required value={limit} onChange={(event) => setLimit(event.target.value)} />
              <span className="row-detail">It covers everything this goal has spent so far.</span>
            </label>
          )}
          <div className="actions">
            <button type="submit" className="primary" disabled={busy || (!unlimited && !(Number(limit) > 0))}>
              Save
            </button>
            <button type="button" disabled={busy} onClick={() => setChanging(false)}>
              Cancel
            </button>
          </div>
        </form>
      )}
    </section>
  );
}

export function NoLimitSwitch({ on, onChange, detail }: { on: boolean; onChange: (on: boolean) => void; detail: string }) {
  return (
    <div className="row panel">
      <span className="row-text" id="no-limit">
        <span className="row-title">No spending limit</span> <span className="row-detail">{detail}</span>
      </span>
      <button type="button" role="switch" className="switch" aria-checked={on} aria-labelledby="no-limit" onClick={() => onChange(!on)} />
    </div>
  );
}
