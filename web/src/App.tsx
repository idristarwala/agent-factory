import { FormEvent, useEffect, useState } from "react";

type Row = Record<string, unknown>;

type Principal = {
  id: string;
  name: string;
  role: string;
  authorities: string[];
};

async function getJSON(path: string): Promise<unknown> {
  const res = await fetch(path, { credentials: "include" });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(String((data as Row).error ?? res.statusText));
  }
  return data;
}

async function postJSON(path: string, body: unknown): Promise<unknown> {
  const res = await fetch(path, {
    method: "POST",
    credentials: "include",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify(body),
  });
  const data = await res.json();
  if (!res.ok) {
    throw new Error(String((data as Row).error ?? res.statusText));
  }
  return data;
}

export function App() {
  const [tab, setTab] = useState("proposals");
  const [status, setStatus] = useState<Row | null>(null);
  const [rows, setRows] = useState<Row[]>([]);
  const [detail, setDetail] = useState<Row | null>(null);
  const [error, setError] = useState("");
  const [principal, setPrincipal] = useState<Principal | null>(null);
  const [token, setToken] = useState("");
  const [ready, setReady] = useState(false);

  async function loadSession() {
    try {
      const me = (await getJSON("/api/auth/me")) as Principal;
      setPrincipal(me);
    } catch {
      setPrincipal(null);
    } finally {
      setReady(true);
    }
  }

  async function refresh(next = tab) {
    setError("");
    try {
      setStatus((await getJSON("/api/status")) as Row);
      const path =
        next === "cases" ? "/api/cases" : next === "lessons" ? "/api/lessons" : next === "actions" ? "/api/actions" : "/api/proposals";
      const data = await getJSON(path);
      setRows(Array.isArray(data) ? (data as Row[]) : []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void loadSession();
  }, []);

  useEffect(() => {
    if (principal) {
      void refresh(tab);
    }
  }, [tab, principal]);

  async function signIn(event: FormEvent) {
    event.preventDefault();
    setError("");
    try {
      const me = (await postJSON("/api/auth/login", { token })) as Principal;
      setPrincipal(me);
      setToken("");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function signOut() {
    setError("");
    try {
      await postJSON("/api/auth/logout", {});
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
    setPrincipal(null);
    setStatus(null);
    setRows([]);
    setDetail(null);
  }

  async function openProposal(id: string) {
    setDetail((await getJSON(`/api/explain/${id}`)) as Row);
  }

  async function lessonAction(kind: "pause" | "withdraw" | "activate", lessonId: string) {
    const path = kind === "activate" ? "/api/lessons/activate" : `/api/lessons/${kind}`;
    await postJSON(path, { lesson_id: lessonId, LessonID: lessonId });
    await refresh("lessons");
  }

  if (!ready) {
    return (
      <div className="page">
        <p>Checking session…</p>
      </div>
    );
  }

  if (!principal) {
    return (
      <div className="page">
        <header>
          <h1>Agent Factory</h1>
          <p>Sign in with an API token. Authority stays on the server.</p>
        </header>
        <form onSubmit={(event) => void signIn(event)}>
          <label>
            API token
            <input
              type="password"
              autoComplete="current-password"
              value={token}
              onChange={(e) => setToken(e.target.value)}
            />
          </label>
          <button type="submit">Sign in</button>
        </form>
        {error && <p role="alert">{error}</p>}
      </div>
    );
  }

  return (
    <div className="page">
      <header>
        <h1>Agent Factory</h1>
        <p>Review proposals, inspect evidence, and govern lessons. Authority stays on the server.</p>
        <p>
          Signed in as {principal.name} ({principal.id}), role {principal.role || "none"}
        </p>
        <button type="button" onClick={() => void signOut()}>
          Sign out
        </button>
      </header>
      <nav aria-label="Primary">
        {["proposals", "cases", "lessons", "actions"].map((name) => (
          <button key={name} type="button" aria-pressed={tab === name} onClick={() => setTab(name)}>
            {name}
          </button>
        ))}
      </nav>
      {status && <pre aria-live="polite">{JSON.stringify(status, null, 2)}</pre>}
      {error && <p role="alert">{error}</p>}
      <ul>
        {rows.map((row) => {
          const id = String(row.id ?? "");
          return (
            <li key={id}>
              <button type="button" onClick={() => void openProposal(id)}>
                {id}
              </button>
              {tab === "actions" && <span className={`state state-${String(row.state)}`}>{String(row.state)}</span>}
              {tab === "lessons" && (
                <span>
                  <button type="button" onClick={() => void lessonAction("activate", id)}>
                    Approve
                  </button>
                  <button type="button" onClick={() => void lessonAction("pause", id)}>
                    Pause
                  </button>
                  <button type="button" onClick={() => void lessonAction("withdraw", id)}>
                    Withdraw
                  </button>
                </span>
              )}
            </li>
          );
        })}
      </ul>
      {detail && (
        <section aria-label="Explanation">
          <h2>Evidence</h2>
          <ul>
            {Array.isArray(detail.evidence) &&
              (detail.evidence as Row[]).map((fact) => (
                <li key={String(fact.id)} className={`evidence evidence-${String(fact.status)}`}>
                  {String(fact.name)}: {String(fact.status)}
                  {fact.status === "present" ? ` = ${JSON.stringify(fact.value)}` : ""}
                </li>
              ))}
          </ul>
          <h2>Record</h2>
          <pre>{JSON.stringify(detail, null, 2)}</pre>
        </section>
      )}
    </div>
  );
}
