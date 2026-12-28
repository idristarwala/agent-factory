import { FormEvent, useEffect, useState } from "react";
import { deleteJSON, getJSON, postJSON } from "./api";
import type { ActorView, SessionView, TokenView } from "./types";

export function IdentityPanel() {
  const [actors, setActors] = useState<ActorView[]>([]);
  const [tokens, setTokens] = useState<TokenView[]>([]);
  const [sessions, setSessions] = useState<SessionView[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [issuedSecret, setIssuedSecret] = useState("");
  const [actorId, setActorId] = useState("");
  const [actorName, setActorName] = useState("");
  const [authorities, setAuthorities] = useState("decide");
  const [tokenName, setTokenName] = useState("operator");
  const [tokenActor, setTokenActor] = useState("");
  const [tokenScopes, setTokenScopes] = useState("decide");

  async function refresh() {
    setError("");
    try {
      const nextActors = (await getJSON("/api/actors")) as ActorView[];
      setActors(Array.isArray(nextActors) ? nextActors : []);
      const nextTokens = (await getJSON("/api/tokens")) as TokenView[];
      setTokens(Array.isArray(nextTokens) ? nextTokens : []);
      const nextSessions = (await getJSON("/api/sessions")) as SessionView[];
      setSessions(Array.isArray(nextSessions) ? nextSessions : []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void refresh();
  }, []);

  async function createActor(event: FormEvent) {
    event.preventDefault();
    setError("");
    try {
      await postJSON("/api/actors", {
        id: actorId,
        name: actorName,
        authorities: authorities.split(",").map((item) => item.trim()).filter(Boolean),
      });
      setNotice("Actor saved.");
      setActorId("");
      setActorName("");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function issueToken(event: FormEvent) {
    event.preventDefault();
    setError("");
    try {
      const created = (await postJSON("/api/tokens", {
        actor_id: tokenActor || undefined,
        name: tokenName,
        scopes: tokenScopes.split(",").map((item) => item.trim()).filter(Boolean),
      })) as TokenView;
      setIssuedSecret(String(created.token ?? ""));
      setNotice("Named token issued. Copy the secret now; it is not shown again.");
      await refresh();
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  return (
    <section aria-label="Identity and named API tokens">
      <h2>Identity, tokens, and sessions</h2>
      <p>Named actors, scoped API tokens, and browser sessions stay under owner control.</p>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}
      {issuedSecret && (
        <p className="banner" role="status">
          New token secret: <code>{issuedSecret}</code>
        </p>
      )}

      <article className="card">
        <h3>Actors</h3>
        {actors.length === 0 && <p>No named actors are stored.</p>}
        {actors.map((actor) => (
          <p key={String(actor.id)}>
            {actor.name || actor.id} · {actor.id} · {(actor.authorities ?? []).join(", ") || "no authorities"}
          </p>
        ))}
        <form aria-label="Create actor" onSubmit={(event) => void createActor(event)}>
          <label>
            Actor id
            <input value={actorId} onChange={(event) => setActorId(event.target.value)} required />
          </label>
          <label>
            Name
            <input value={actorName} onChange={(event) => setActorName(event.target.value)} required />
          </label>
          <label>
            Authorities
            <input value={authorities} onChange={(event) => setAuthorities(event.target.value)} />
          </label>
          <button type="submit">Save actor</button>
        </form>
      </article>

      <article className="card">
        <h3>Named API tokens</h3>
        {tokens.length === 0 && <p>No named tokens are stored.</p>}
        {tokens.map((token) => (
          <div key={String(token.id)} className="admin-row">
            <p>
              {token.name || token.id} · actor {token.actor_id} · scopes {(token.scopes ?? []).join(", ") || "default"}
              {token.revoked_at ? " · revoked" : ""}
            </p>
            {!token.revoked_at && (
              <button
                type="button"
                className="danger"
                onClick={() => {
                  void (async () => {
                    try {
                      await deleteJSON(`/api/tokens/${token.id}`);
                      setNotice("Token revoked.");
                      await refresh();
                    } catch (err) {
                      setError(err instanceof Error ? err.message : String(err));
                    }
                  })();
                }}
              >
                Revoke token
              </button>
            )}
          </div>
        ))}
        <form aria-label="Issue named token" onSubmit={(event) => void issueToken(event)}>
          <label>
            Token name
            <input value={tokenName} onChange={(event) => setTokenName(event.target.value)} required />
          </label>
          <label>
            Actor id
            <input value={tokenActor} onChange={(event) => setTokenActor(event.target.value)} placeholder="defaults to you" />
          </label>
          <label>
            Scopes
            <input value={tokenScopes} onChange={(event) => setTokenScopes(event.target.value)} />
          </label>
          <button type="submit">Issue token</button>
        </form>
      </article>

      <article className="card">
        <h3>Active sessions</h3>
        {sessions.length === 0 && <p>No browser sessions are active.</p>}
        {sessions.map((session) => (
          <div key={String(session.id)} className="admin-row">
            <p>
              {session.id} · actor {session.actor_id} · expires {session.expires_at}
            </p>
            <button
              type="button"
              className="danger"
              onClick={() => {
                void (async () => {
                  try {
                    await deleteJSON(`/api/sessions/${session.id}`);
                    setNotice("Session revoked.");
                    await refresh();
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Revoke session
            </button>
          </div>
        ))}
      </article>
    </section>
  );
}
