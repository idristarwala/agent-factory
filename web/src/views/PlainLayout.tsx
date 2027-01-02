import { AdvancedPage } from "../AdvancedPage";
import { AgentsPage } from "../AgentsPage";
import { BuildPage } from "../BuildPage";
import { factoryBuildLimit, factoryBuildTokens } from "../builds";
import { FindingsPage } from "../FindingsPage";
import { HomePage } from "../HomePage";
import type { AppController } from "../hooks/useAppController";
import { Menu } from "../Menu";
import { needsCount } from "../needs";
import { NeedsYouPage } from "../NeedsYouPage";
import { postJSON } from "../api";
import { agentPath, answerPath, buildPath, casePath, findingsPath, navigateTo, patternPath, proposalPath, rulePath } from "../route";
import { RulesPage } from "../RulesPage";
import { StartPage } from "../StartPage";
import type { Principal } from "../types";
import { ownerOrPolicy } from "../workspaces";

export function PlainLayout({ app, principal }: { app: AppController; principal: Principal }) {
  const {
    tab,
    needs,
    needsLoaded,
    status,
    domains,
    counts,
    version,
    notice,
    error,
    focusAnswer,
    focusRule,
    focusAgent,
    findingsPlace,
    focusBuild,
    firstGoal,
    buildRequests,
    canBuild,
    refresh,
    refreshNeeds,
    signOut,
    open,
    startGoal,
    followBuild,
    setNotice,
    setError,
  } = app;

  return (
    <div className="shell">
      <Menu principal={principal} tab={tab} waiting={needsCount(needs)} onOpen={open} onSignOut={() => void signOut()} />
      <main>
        {notice && (
          <p role="status" className="column notice">
            {notice}
          </p>
        )}
        {error && (
          <p role="alert" className="column notice notice-warning">
            {error}
          </p>
        )}
        {tab === "home" && (
          <HomePage
            needs={needs}
            loaded={needsLoaded && status !== null}
            domains={domains}
            finished={Number(counts.completed ?? 0)}
            canChangeMode={ownerOrPolicy(principal.authorities)}
            onOpenAnswer={(id) => navigateTo(answerPath(id))}
            onOpen={open}
            onStart={startGoal}
            onOpenBuild={(id) => navigateTo(buildPath(id))}
            version={version}
            onMode={(domainId, mode) => {
              void (async () => {
                try {
                  await postJSON(`/api/domains/${domainId}/mode`, { mode });
                  await refresh("home");
                  setNotice(mode === "practice" ? "Practice only is on. Nothing is sent out." : "Your agents are live. Approved changes can be sent out.");
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                }
              })();
            }}
          />
        )}
        {tab === "needs-you" && (
          <NeedsYouPage
            needs={needs}
            loaded={needsLoaded}
            domains={domains}
            focusId={focusAnswer}
            onChanged={refreshNeeds}
            onOpenRule={(id) => navigateTo(rulePath(id))}
            onOpenChange={(id) => navigateTo(findingsPath({ section: "change", id }))}
            onOpen={open}
            onOpenDetail={(row) => navigateTo(proposalPath(String(row.domain_id ?? domains[0]?.id ?? "domain"), String(row.id ?? "")))}
          />
        )}
        {tab === "rules" && status === null && <p className="column">Loading…</p>}
        {tab === "rules" && status !== null && (
          <RulesPage
            domains={domains}
            focusId={focusRule}
            canChange={ownerOrPolicy(principal.authorities)}
            version={version}
            onOpenRule={(id) => navigateTo(rulePath(id))}
            onBack={() => open("rules")}
            onChanged={refreshNeeds}
          />
        )}
        {tab === "agents" && (status === null || !needsLoaded) && <p className="column">Loading…</p>}
        {tab === "agents" && status !== null && needsLoaded && (
          <AgentsPage
            domains={domains}
            needs={needs}
            focus={focusAgent}
            version={version}
            canChange={canBuild}
            onOpenAgent={(domainId, agentId) => navigateTo(agentPath(domainId, agentId))}
            onOpenCase={(id) => navigateTo(casePath(id))}
            onBack={() => open("agents")}
            onRetry={refreshNeeds}
          />
        )}
        {tab === "findings" && status === null && <p className="column">Loading…</p>}
        {tab === "findings" && status !== null && (
          <FindingsPage
            domains={domains}
            place={findingsPlace}
            canChange={ownerOrPolicy(principal.authorities)}
            connected={status.provider !== "offline"}
            version={version}
            onOpen={(place) => navigateTo(findingsPath(place))}
            onNumbers={(id) => navigateTo(patternPath(id))}
            onChanged={refreshNeeds}
          />
        )}
        {tab === "start" &&
          (canBuild ? (
            <StartPage
              key={firstGoal}
              first={firstGoal}
              connected={status?.provider !== "offline"}
              defaultLimit={factoryBuildLimit(status)}
              defaultTokens={factoryBuildTokens(status)}
              onStarted={followBuild}
            />
          ) : (
            <p className="column">Only an owner can start a goal, because it spends money.</p>
          ))}
        {tab === "build" && (
          <BuildPage
            key={focusBuild}
            id={focusBuild}
            request={buildRequests[focusBuild]}
            canBuild={canBuild}
            onStarted={followBuild}
            onStartOver={startGoal}
            onAgents={() => open("agents")}
            onFinished={() => void refresh("build")}
          />
        )}
        {tab === "advanced" && <AdvancedPage principal={principal} onOpen={open} />}
      </main>
    </div>
  );
}
