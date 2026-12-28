import { FormEvent, useEffect, useState } from "react";
import { getJSON } from "./api";

type Props = {
  token: string;
  error: string;
  onToken: (value: string) => void;
  onSubmit: (event: FormEvent) => void;
};

type OIDCStatus = {
  enabled?: boolean;
  issuer?: string;
  login_path?: string;
};

export function SignIn({ token, error, onToken, onSubmit }: Props) {
  const [oidc, setOidc] = useState<OIDCStatus>({});

  useEffect(() => {
    void (async () => {
      try {
        setOidc((await getJSON("/api/auth/oidc")) as OIDCStatus);
      } catch {
        setOidc({});
      }
    })();
  }, []);

  const loginPath = oidc.login_path || "/api/auth/oidc/login";

  return (
    <div className="page">
      <header>
        <h1>Agent Factory</h1>
        <p>Sign in to review proposed answers, leave feedback, and approve lessons.</p>
      </header>
      <form onSubmit={onSubmit}>
        <label>
          Access token
          <input
            type="password"
            autoComplete="current-password"
            value={token}
            onChange={(e) => onToken(e.target.value)}
            aria-label="Access token"
          />
        </label>
        <p className="hint">Paste the token from the operator. It stays on this browser as a signed-in session.</p>
        <button type="submit">Sign in</button>
      </form>
      <p className="sso-row">
        <a className="sso-button" href={loginPath} aria-disabled={oidc.enabled === false}>
          Sign in with SSO
        </a>
      </p>
      {oidc.enabled ? (
        <p className="hint">SSO is configured{oidc.issuer ? ` for ${oidc.issuer}` : ""}.</p>
      ) : (
        <p className="hint">SSO uses the operator OIDC settings. If SSO is not configured, use an access token.</p>
      )}
      {error && <p role="alert">{error}</p>}
    </div>
  );
}
