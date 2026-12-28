import { FormEvent } from "react";

type Props = {
  token: string;
  error: string;
  onToken: (value: string) => void;
  onSubmit: (event: FormEvent) => void;
};

export function SignIn({ token, error, onToken, onSubmit }: Props) {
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
      {error && <p role="alert">{error}</p>}
    </div>
  );
}
