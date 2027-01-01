import { SignIn } from "./SignIn";
import { plainPages, useAppController } from "./hooks/useAppController";
import { AdvancedLayout } from "./views/AdvancedLayout";
import { PlainLayout } from "./views/PlainLayout";

export function App() {
  const app = useAppController();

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
