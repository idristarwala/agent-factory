import { useEffect, useState } from "react";
import { getJSON } from "./api";

type OIDCStatus = {
  enabled?: boolean;
  issuer?: string;
  client_id_set?: boolean;
  redirect_url?: string;
  authority_claim?: string;
  authority_mapped?: boolean;
  login_path?: string;
  callback_path?: string;
};

export function OIDCPanel() {
  const [status, setStatus] = useState<OIDCStatus>({});
  const [error, setError] = useState("");

  useEffect(() => {
    void (async () => {
      try {
        setStatus((await getJSON("/api/auth/oidc")) as OIDCStatus);
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      }
    })();
  }, []);

  return (
    <section aria-label="OIDC SSO configuration">
      <h2>OIDC SSO</h2>
      <p>Browser SSO is configured with operator environment variables. Secrets never appear in this panel.</p>
      {error && <p role="alert">{error}</p>}
      <article className="card">
        <h3>Configuration</h3>
        <p>Enabled: {status.enabled ? "yes" : "no"}</p>
        <p>Issuer: {status.issuer || "unset"}</p>
        <p>Client id set: {status.client_id_set ? "yes" : "no"}</p>
        <p>Redirect URL: {status.redirect_url || "unset"}</p>
        <p>Authority claim: {status.authority_claim || "groups"}</p>
        <p>Authority map present: {status.authority_mapped ? "yes" : "no"}</p>
        <p>Login path: {status.login_path || "/api/auth/oidc/login"}</p>
        <p>Callback path: {status.callback_path || "/api/auth/oidc/callback"}</p>
        <p className="hint">
          Set AGENT_FACTORY_OIDC_ISSUER, AGENT_FACTORY_OIDC_CLIENT_ID, AGENT_FACTORY_OIDC_CLIENT_SECRET,
          AGENT_FACTORY_OIDC_REDIRECT_URL, and AGENT_FACTORY_OIDC_AUTHORITY_MAP, then restart serve.
        </p>
        <a className="sso-button" href={status.login_path || "/api/auth/oidc/login"}>
          Sign in with SSO
        </a>
      </article>
    </section>
  );
}
