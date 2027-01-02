import { useCallback, useState } from "react";
import { SignIn } from "./SignIn";
import { plainPages, useAppController, type VisitProps } from "./hooks/useAppController";
import { AdvancedLayout } from "./views/AdvancedLayout";
import { PlainLayout } from "./views/PlainLayout";

/**
 * Each visit, from sign-in to sign-out or an expired session, is its own mount.
 * Ending it drops every state value at once, and late answers to the previous
 * person's requests have nowhere to land.
 */
export function App() {
  const [visit, setVisit] = useState({ number: 0, error: "" });
  const endVisit = useCallback((error: string) => setVisit((last) => ({ number: last.number + 1, error })), []);
  return <Visit key={visit.number} first={visit.number === 0} error={visit.error} onEnd={endVisit} />;
}

function Visit(props: VisitProps) {
  const app = useAppController(props);

  if (!app.ready) {
    return (
      <div className="page">
        <p>Checking session…</p>
      </div>
    );
  }

  if (!app.principal) {
    return <SignIn token={app.token} error={app.error} onToken={app.setToken} onSubmit={(event) => void app.signIn(event)} />;
  }

  if (plainPages.has(app.tab)) {
    return <PlainLayout app={app} principal={app.principal} />;
  }

  return <AdvancedLayout app={app} principal={app.principal} />;
}
