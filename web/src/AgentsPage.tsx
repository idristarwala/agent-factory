import { useEffect, useRef, useState } from "react";
import { agentJob, agentName, buildNews, countText, effortText, groupWorks, madeBy, numberWord, summary, type Summary } from "./agents";
import { asRows, getJSON } from "./api";
import type { Needs } from "./needs";
import { isPractice, plainAnswer, plainName } from "./plain";
import { Spending } from "./Spending";
import type { AgentView, DomainView, SpecialistTrace, SwarmBuildView } from "./types";

type Props = {
  domains: DomainView[];
  needs: Needs;
  focus: { domainId: string; agentId: string } | null;
  /** Changes when new work arrives, so the page loads again. */
  version: number;
  /** Only an owner changes what a goal may spend. */
  canChange: boolean;
  onOpenAgent: (domainId: string, agentId: string) => void;
  onOpenCase: (caseId: string) => void;
  onBack: () => void;
  /** Loads the test results again. */
  onRetry: () => Promise<void>;
};

/** Loads a list again when its address or the version changes. An older answer never replaces a newer one. */
function useRows<T>(path: string, version: number): { rows: T[]; loaded: boolean; error: string; retry: () => void } {
  const [state, setState] = useState<{ path: string; rows: T[]; error: string } | null>(null);
  const [again, setAgain] = useState(0);
  useEffect(() => {
    let current = true;
    getJSON(path).then(
      (data) => current && setState({ path, rows: asRows(data) as T[], error: "" }),
      (err) =>
        current &&
        setState((last) => ({ path, rows: last?.path === path ? last.rows : [], error: err instanceof Error ? err.message : String(err) })),
    );
    return () => {
      current = false;
    };
  }, [path, version, again]);
  const mine = state?.path === path ? state : null;
  return { rows: mine?.rows ?? [], loaded: mine !== null, error: mine?.error ?? "", retry: () => setAgain((count) => count + 1) };
}

function LoadProblem({ text, onRetry }: { text: string; onRetry: () => void }) {
  return (
    <div role="alert" className="notice notice-warning">
      {text}{" "}
      <button type="button" className="text-button" onClick={onRetry}>
        Try again
      </button>
    </div>
  );
}

export function AgentsPage({ domains, needs, focus, version, canChange, onOpenAgent, onOpenCase, onBack, onRetry }: Props) {
  const builds = useRows<SwarmBuildView>("/api/swarms/builds", version);

  if (focus) {
    const domain = domains.find((item) => item.id === focus.domainId);
    const agent = domain?.specialists?.find((item) => item.id === focus.agentId);
    return (
      <div className="column">
        <button type="button" className="text-button back" aria-label="Back to Agents" onClick={onBack}>
          Agents
        </button>
        {domain && agent ? (
          <AgentDetail key={`${domain.id}/${agent.id}`} domain={domain} agent={agent} version={version} onOpenCase={onOpenCase} />
        ) : (
          <header className="page-heading">
            <h1>This agent is no longer here</h1>
            <p>The factory may have replaced it with one that does better.</p>
          </header>
        )}
      </div>
    );
  }

  if (!builds.loaded) {
    return <p className="column">Loading…</p>;
  }

  const views = domains.map((domain) => ({ domain, view: summary(domain, builds.rows, needs.tests) }));
  const only = views.length === 1 ? views[0] : null;
  // Without these a tested group would read as untested.
  const unsure = builds.error !== "" || needs.problems.includes("test results");
  const lead = (view: Summary) => (unsure && !view.compared.one ? "Test results could not be loaded." : view.lead);
  return (
    <div className="column">
      <header className="page-heading">
        <h1>{only ? only.view.title : "Agents"}</h1>
        <p>{only ? lead(only.view) : domains.length === 0 ? "There are no agents yet, because no goal is set up." : "Who works on each of your goals."}</p>
      </header>
      {unsure && (
        <LoadProblem
          text="Some test results could not be loaded."
          onRetry={() => {
            builds.retry();
            void onRetry();
          }}
        />
      )}
      {views.map(({ domain, view }) => (
        <section key={String(domain.id)} className="stack" aria-label={domain.goal || String(domain.id)}>
          {!only && (
            <header className="section-heading">
              <h2>{domain.goal || domain.id}</h2>
              <p>
                {view.title}. {lead(view)}
              </p>
            </header>
          )}
          <Team domain={domain} view={view} news={buildNews(domain, builds.rows)} onOpenAgent={onOpenAgent} />
          <Spending key={version} domainId={String(domain.id)} canChange={canChange} />
        </section>
      ))}
    </div>
  );
}

function Team({ domain, view, news, onOpenAgent }: { domain: DomainView; view: Summary; news: string; onOpenAgent: Props["onOpenAgent"] }) {
  const agents = domain.specialists ?? [];
  const { one, group, effort, size } = view.compared;
  const practice = isPractice(domain) ? view.group ? " They are in practice only, so nothing is sent out." : " Practice only is on, so nothing is sent out." : "";
  return (
    <>
      {news && <p className="notice">{news}</p>}
      {!view.group && one && group && (
        <ul className="list" aria-label="One agent or a group">
          <li className="row">
            <span className="row-text">
              <span className="row-title">One agent</span> <span className="row-detail">In use</span>
            </span>{" "}
            <span className="row-value tone-good">{countText(one)}</span>
          </li>
          <li className="row">
            <span className="row-text">
              <span className="row-title">{size > 1 ? `A group of ${numberWord(size).toLowerCase()} agents` : "A group of agents"}</span>{" "}
              {effortText(effort) && <span className="row-detail">{effortText(effort)}</span>}
            </span>{" "}
            <span className="row-value">{countText(group)}</span>
          </li>
        </ul>
      )}
      {(view.group || agents.length > 0) && (
        <div>
          {!view.group && <h3 className="list-label">Not in use</h3>}
          <ul className="list" aria-label={view.group ? "Agents at work" : "Agents not in use"}>
            {agents.map((agent) => (
              <li key={String(agent.id)}>
                <button type="button" className="row" onClick={() => onOpenAgent(String(domain.id), String(agent.id))}>
                  <span className="row-text">
                    <span className="row-title">{agentName(agent)}</span> <span className="row-detail clamp">{agentJob(agent)}</span>
                  </span>
                  <span className="row-arrow" aria-hidden="true" />
                </button>
              </li>
            ))}
            {agents.length === 0 && (
              <li className="row">
                <span className="row-text">
                  <span className="row-title">Chosen for each request</span>{" "}
                  <span className="row-detail">The factory reads the request first, then picks the agents it needs.</span>
                </span>
              </li>
            )}
          </ul>
        </div>
      )}
      {domain.adversarial_verifier?.enabled && (
        <ul className="list" aria-label="Second opinion">
          <li className="row">
            <span className="row-text">
              <span className="row-title">Second opinion</span> <span className="row-detail">Tries to prove an answer wrong before you see it.</span>
            </span>
          </li>
        </ul>
      )}
      {(agents.length > 0 || practice) && (
        <p className="footnote">
          {agents.length > 0 && madeBy(domain)}
          {practice}
        </p>
      )}
    </>
  );
}

const recent = 5;

function AgentDetail({ domain, agent, version, onOpenCase }: { domain: DomainView; agent: AgentView; version: number; onOpenCase: Props["onOpenCase"] }) {
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.focus();
  }, []);
  const traces = useRows<SpecialistTrace>(`/api/specialists?domain_id=${encodeURIComponent(String(domain.id))}`, version);
  // The server records an agent's work under its role.
  const name = agent.role || agent.id;
  const work = [...traces.rows]
    .sort((a, b) => String(b.created_at ?? "").localeCompare(String(a.created_at ?? "")))
    .flatMap((trace) => (trace.runs ?? []).filter((run) => run.role === name).map((run) => ({ run, caseId: String(trace.case_id ?? ""), time: when(trace.created_at) })))
    .slice(0, recent);
  const tools = agent.tools ?? [];
  const facts = [
    ["Right now", groupWorks(domain) ? (isPractice(domain) ? "Working, practice only" : "Working") : "Not in use"],
    ["Created by", agent.created_by ? "The factory" : "The person who set up the goal"],
    ["Hands over", agent.reports === "finding" ? "One finding, which is combined with the others" : "A full answer, which is compared with the others"],
    ["Can look things up with", tools.length > 0 ? tools.map(plainName).join(", ") : "Nothing. It only reads the request."],
  ];
  return (
    <>
      <header className="page-heading">
        <h1 ref={heading} tabIndex={-1}>
          {agentName(agent)}
        </h1>
        {agentJob(agent) !== agent.prompt?.trim() && <p>{agentJob(agent)}</p>}
      </header>
      <dl className="list facts">
        {facts.map(([label, value]) => (
          <div key={label} className="row">
            <dt className="row-title">{label}</dt>
            <dd className="row-value">{value}</dd>
          </div>
        ))}
      </dl>
      <section aria-label="Its latest work">
        <h2 className="list-label">Its latest work</h2>
        {!traces.loaded && <p className="panel">Loading…</p>}
        {traces.error && <LoadProblem text="Its work could not be loaded." onRetry={traces.retry} />}
        {traces.loaded && !traces.error && work.length === 0 && <p className="panel">It has not worked on a request yet.</p>}
        {work.length > 0 && (
          <ul className="list">
            {work.map(({ run, caseId, time }, index) => (
              <li key={run.id || `${caseId}-${index}`}>
                <button type="button" className="row" onClick={() => onOpenCase(caseId)}>
                  <span className="row-text">
                    <span className="row-title clamp">{run.status === "completed" ? (run.finding ? findingText(run.finding) : plainAnswer(run.answer)) : unfinished(run.status)}</span>{" "}
                    {time && <span className="row-detail">{time}</span>}
                  </span>
                  <span className="row-arrow" aria-hidden="true" />
                </button>
              </li>
            ))}
          </ul>
        )}
      </section>
      {agent.prompt && (
        <details className="panel more">
          <summary>Its full instructions</summary>
          <p className="told">{agent.prompt.trim()}</p>
        </details>
      )}
    </>
  );
}

/** A finding can be a stored code such as `FAULTY_REFUND` instead of a sentence. */
function findingText(finding: string): string {
  return /\s/.test(finding.trim()) ? finding : plainName(finding.toLowerCase());
}

function when(stamp: string | undefined): string {
  const time = new Date(stamp ?? "");
  return Number.isNaN(time.getTime()) ? "" : time.toLocaleString(undefined, { dateStyle: "medium", timeStyle: "short" });
}

function unfinished(status: string | undefined): string {
  switch (status) {
    case "budget_exhausted":
      return "Stopped at its limit before it finished";
    case "cancelled":
      return "Stopped before it finished";
    case "failed":
      return "Did not finish because something went wrong";
    default:
      return plainName(status) || "Not recorded";
  }
}
