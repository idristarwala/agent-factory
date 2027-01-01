import { ActionLifecycle } from "../ActionLifecycle";
import { actionStateLabel } from "../format";
import type { AppController } from "../hooks/useAppController";

export function ActionsView({ app }: { app: AppController }) {
  const { rows, refresh, setNotice, setError } = app;
  return (
    <section aria-label="Outside actions">
      {rows.length === 0 && <p>No approved changes have been sent yet.</p>}
      {rows.map((row) => {
        const verification = row.verification as { state?: string; note?: string } | undefined;
        return (
          <article className="card" key={String(row.id)}>
            <h2>Change for {String(row.target ?? "unconfigured target")}</h2>
            <p>State: {actionStateLabel(row.state)}</p>
            <p>Readback: {verification?.state ? String(verification.state) : "not verified yet"}</p>
            {verification?.note && <p>{String(verification.note)}</p>}
            <ActionLifecycle
              action={row}
              onDone={async (notice) => {
                setNotice(notice);
                await refresh("actions");
              }}
              onError={setError}
            />
          </article>
        );
      })}
    </section>
  );
}
