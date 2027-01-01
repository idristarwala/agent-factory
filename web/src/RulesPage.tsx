import { FormEvent, useCallback, useEffect, useRef, useState } from "react";
import { asRows, getJSON, postJSON } from "./api";
import { isHarmful, measured, openConflict, rivals, ruleCount, ruleFrom, ruleReview, ruleScore, ruleSource, ruleSources, ruleState, ruleWhy, type Rule, type RuleConflict } from "./rules";
import type { DomainView } from "./types";

type Props = {
  domains: DomainView[];
  focusId: string;
  canChange: boolean;
  /** Changes when new work arrives, so the list loads again. */
  version: number;
  onOpenRule: (id: string) => void;
  onBack: () => void;
  onChanged: () => Promise<void>;
};

function message(err: unknown): string {
  return err instanceof Error ? err.message : String(err);
}

const stale = "Saved, but this page could not refresh. Try again to see what the rule does now.";

function outcome(now: Rule | undefined, on: string): string {
  if (!now?.state) {
    return stale;
  }
  if (now.state === "on") {
    return on;
  }
  return `Saved, but your agents do not follow it yet. ${ruleWhy(now)}`.trim();
}

export function RulesPage({ domains, focusId, canChange, version, onOpenRule, onBack, onChanged }: Props) {
  const [rules, setRules] = useState<Rule[]>([]);
  const [conflicts, setConflicts] = useState<RuleConflict[]>([]);
  const [loaded, setLoaded] = useState(false);
  const [loadError, setLoadError] = useState("");
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [source, setSource] = useState("");
  const [adding, setAdding] = useState(false);
  const domainKey = domains.map((domain) => String(domain.id)).join("|");

  const newest = useRef(0);
  /** Null when the rules could not be read, which says nothing about what they do now. */
  const load = useCallback(async (): Promise<Rule[] | null> => {
    const turn = ++newest.current;
    let found: Rule[] | null = null;
    const ids = domainKey.split("|").filter(Boolean);
    try {
      const [open, ...lists] = await Promise.all([
        // Without these the page still works: it asks the person to pause one rule first.
        getJSON("/api/conflicts?limit=100").then((data) => asRows(data) as RuleConflict[], () => []),
        ...ids.map(async (id) => asRows(await getJSON(`/api/domains/${id}/rules`)) as Rule[]),
      ]);
      found = (lists as Rule[][]).flatMap((list, index) => list.map((rule) => ({ ...rule, domain_id: rule.domain_id ?? ids[index] })));
      // A slow, older answer must not replace a newer one.
      if (turn === newest.current) {
        setRules(found);
        setConflicts(open as RuleConflict[]);
        setLoadError("");
      }
    } catch (err) {
      if (turn === newest.current) {
        setLoadError(message(err));
      }
    }
    setLoaded(true);
    return found;
  }, [domainKey]);

  useEffect(() => {
    void load();
  }, [load, version]);

  useEffect(() => {
    setError("");
    setNotice("");
  }, [focusId]);

  /** Says what the rule is doing now, because the server can save a change and still hold the rule back. */
  async function send(path: string, body: unknown, done: (now: Rule | undefined, fresh: Rule[] | null) => string): Promise<boolean> {
    setError("");
    setNotice("");
    setBusy(true);
    try {
      const changed = (await postJSON(path, body)) as Rule | null;
      const [fresh] = await Promise.all([load(), onChanged()]);
      setNotice(done(fresh?.find((rule) => rule.id === changed?.id) ?? changed ?? undefined, fresh));
      return true;
    } catch (err) {
      setError(message(err));
      // A refusal can still move the rule, such as to waiting when it disagrees with another.
      await Promise.all([load(), onChanged()]);
      return false;
    } finally {
      setBusy(false);
    }
  }

  const approve = (rule: Rule, reason: string) => send(`/api/rules/${rule.id}/approve`, { reason }, (now) => outcome(now, "This rule is on."));
  const pause = (rule: Rule) => send(`/api/rules/${rule.id}/pause`, {}, () => "This rule is paused. Your agents no longer follow it.");

  const settle = (conflict: RuleConflict, winner: Rule, loser: Rule) =>
    send(`/api/conflicts/${conflict.id}/settle`, { winner: winner.id, reason: "" }, (_, fresh) => {
      if (!fresh) {
        return stale;
      }
      const state = (rule: Rule) => fresh.find((item) => item.id === rule.id)?.state;
      return state(winner) === "on" && !["on", "waiting"].includes(state(loser) ?? "")
        ? "Saved. Your agents follow the rule you chose, and not the other one."
        : "Your choice is saved, but it has not changed what your agents follow yet.";
    });

  if (!loaded) {
    return <p className="column">Loading…</p>;
  }

  const messages = (
    <>
      {notice && (
        <p role="status" className="notice">
          {notice}
        </p>
      )}
      {error && (
        <p role="alert" className="notice notice-warning">
          This was not saved: {error}
        </p>
      )}
      {loadError && (
        <div role="alert" className="notice notice-warning">
          The rules could not be loaded, so this list may be out of date: {loadError}{" "}
          <button type="button" className="text-button" onClick={() => void load()}>
            Try again
          </button>
        </div>
      )}
    </>
  );

  if (focusId) {
    const rule = rules.find((item) => item.id === focusId);
    return (
      <div className="column">
        <button type="button" className="text-button back" aria-label="Back to Rules" onClick={onBack}>
          Rules
        </button>
        {messages}
        {rule ? (
          <RuleDetail
            key={rule.id}
            rule={rule}
            others={rivals(rule, rules)}
            conflicts={conflicts}
            canChange={canChange}
            busy={busy}
            onApprove={(reason) => void approve(rule, reason)}
            onPause={() => void pause(rule)}
            onSettle={(conflict, winner, loser) => void settle(conflict, winner, loser)}
            onOpenRule={onOpenRule}
          />
        ) : (
          !loadError && (
            <header className="page-heading">
              <h1>This rule is no longer here</h1>
            </header>
          )
        )}
      </div>
    );
  }

  const shown = rules.filter((rule) => !source || rule.source === source);
  // What needs a person comes first, then rules in use, then the rest.
  const order = ["waiting", "on", "testing", "paused", "off"];
  const rank = (rule: Rule) => (order.indexOf(rule.state ?? "") + order.length + 1) % (order.length + 1);
  const groups = domains.map((domain) => ({
    domain,
    rules: shown.filter((rule) => rule.domain_id === domain.id).sort((a, b) => rank(a) - rank(b)),
  }));

  return (
    <div className="column">
      <header className="page-heading">
        <h1>Rules</h1>
        <p>What your agents follow. Each one is tested to see if it helps.</p>
      </header>
      {messages}
      {rules.length > 0 && (
        <div className="choices" role="group" aria-label="Where rules came from">
          {[{ id: "", label: "All" }, ...ruleSources].map((item) => (
            <button key={item.id} type="button" className="choice" aria-pressed={source === item.id} onClick={() => setSource(item.id)}>
              {item.label}
            </button>
          ))}
        </div>
      )}
      {shown.length === 0 && !loadError && (
        <p className="panel">{rules.length === 0 ? "There are no rules yet. Add one you already know, or correct an answer and say why." : "There are no rules from here yet."}</p>
      )}
      {groups
        .filter((group) => group.rules.length > 0)
        .map((group) => (
          <section key={String(group.domain.id)} aria-label={domains.length > 1 ? group.domain.goal || String(group.domain.id) : "All rules"}>
            {domains.length > 1 && <h2 className="list-label">{group.domain.goal || group.domain.id}</h2>}
            <ul className="list">
              {group.rules.map((rule) => (
                <RuleRow
                  key={rule.id}
                  rule={rule}
                  canChange={canChange}
                  busy={busy}
                  onOpen={() => onOpenRule(String(rule.id))}
                  onSwitch={() => {
                    if (rule.state === "on") {
                      void pause(rule);
                    } else if (isHarmful(rule)) {
                      onOpenRule(String(rule.id));
                    } else {
                      void approve(rule, "");
                    }
                  }}
                />
              ))}
            </ul>
          </section>
        ))}
      {canChange && domains.length > 0 && (
        <div>
          {adding ? (
            <AddRule
              domains={domains}
              busy={busy}
              onCancel={() => setAdding(false)}
              onAdd={async (domainId, statement) => {
                if (await send(`/api/domains/${domainId}/rules`, { statement }, (now) => outcome(now, "Your rule is on."))) {
                  setAdding(false);
                }
              }}
            />
          ) : (
            <button type="button" className="primary" onClick={() => setAdding(true)}>
              Add a rule
            </button>
          )}
        </div>
      )}
    </div>
  );
}

function RuleRow({
  rule,
  canChange,
  busy,
  onOpen,
  onSwitch,
}: {
  rule: Rule;
  canChange: boolean;
  busy: boolean;
  onOpen: () => void;
  onSwitch: () => void;
}) {
  const score = ruleScore(rule);
  const switchable = canChange && (rule.state === "on" || rule.state === "paused");
  const waiting = rule.state === "waiting";
  const detail = [ruleSource(rule), waiting ? ruleWhy(rule) : ruleCount(rule)].filter(Boolean).join(". ");
  return (
    <li className="rule-row">
      <button type="button" className="row" onClick={onOpen}>
        <span className="row-text">
          <span className="row-title">{rule.statement}</span> <span className="row-detail">{detail}</span>
        </span>{" "}
        <span className={`row-value ${waiting ? "tone-good" : `tone-${score.tone}`}`}>
          {waiting ? "Review" : score.label}
          {!switchable && !waiting && <span className="row-detail"> {ruleState(rule)}</span>}
        </span>
        {!switchable && <span className="row-arrow" aria-hidden="true" />}
      </button>
      {switchable && (
        <button
          type="button"
          role="switch"
          className="switch"
          aria-checked={rule.state === "on"}
          aria-label={`Follow this rule: ${rule.statement}`}
          disabled={busy}
          onClick={onSwitch}
        />
      )}
    </li>
  );
}

function RuleDetail({
  rule,
  others,
  conflicts,
  canChange,
  busy,
  onApprove,
  onPause,
  onSettle,
  onOpenRule,
}: {
  rule: Rule;
  others: Rule[];
  conflicts: RuleConflict[];
  canChange: boolean;
  busy: boolean;
  onApprove: (reason: string) => void;
  onPause: () => void;
  onSettle: (conflict: RuleConflict, winner: Rule, loser: Rule) => void;
  onOpenRule: (id: string) => void;
}) {
  const [reason, setReason] = useState("");
  const [forcing, setForcing] = useState(false);
  const heading = useRef<HTMLHeadingElement>(null);
  useEffect(() => {
    heading.current?.focus();
  }, []);

  const impact = measured(rule);
  const harmful = isHarmful(rule);
  const conflict = others.length > 0;
  const pair = others.length === 1 ? openConflict(conflicts, rule, others[0]) : undefined;
  const canTurnOn = rule.state === "waiting" || rule.state === "paused" || (rule.state === "testing" && (impact !== null || !!rule.impact?.error));
  const facts = [
    ["Where it came from", ruleFrom(rule)],
    rule.outside ? ["Based on", "Information from outside the factory"] : null,
    ["Right now", ruleState(rule)],
    ruleReview(rule) ? ["Who decided", ruleReview(rule)] : null,
    rule.words && rule.words !== rule.statement ? ["What was said", `“${rule.words}”`] : null,
    impact ? ["Result", `${ruleScore(rule).label}. ${ruleCount(rule)} It fixed ${impact.fixed ?? 0} and broke ${impact.broken ?? 0}.`] : null,
    rule.about === "team" ? ["What it is about", "Who works on a request, not the answer"] : null,
  ].filter((item): item is string[] => item !== null);

  function submit(event: FormEvent) {
    event.preventDefault();
    if (reason.trim()) {
      onApprove(reason.trim());
    }
  }

  return (
    <>
      <header className="page-heading">
        <h1 ref={heading} tabIndex={-1}>
          {rule.statement}
        </h1>
        {ruleWhy(rule) && <p>{ruleWhy(rule)}</p>}
      </header>

      {impact ? (
        <section className="score-pair" aria-label="Does it help">
          <div className="panel">
            <strong className="big-number tone-plain">{impact.right_without ?? 0}</strong>
            <p>of {impact.compared} right without it</p>
          </div>
          <div className="panel">
            <strong className={`big-number tone-${ruleScore(rule).tone}`}>{impact.right_with ?? 0}</strong>
            <p>of {impact.compared} right with it</p>
          </div>
        </section>
      ) : (
        <section className="panel" aria-label="Does it help">
          <p>Not measured yet.</p>
          <p className="row-detail">
            {rule.impact?.error ? `The last test did not finish: ${rule.impact.error}` : "We do not know yet whether this rule helps."}
          </p>
        </section>
      )}

      <dl className="list facts">
        {facts.map(([name, value]) => (
          <div key={name} className="row">
            <dt className="row-title">{name}</dt>
            <dd className="row-value">{value}</dd>
          </div>
        ))}
      </dl>

      {!canChange && <p className="row-detail">Only an owner can change rules.</p>}

      {canChange && conflict && !pair && (
        <section aria-label="Rules to pause first">
          <h2 className="list-label">
            {others.length === 1 ? "This disagrees with a rule in use. To follow this one, pause the other first." : "This disagrees with rules in use. To follow this one, pause them first."}
          </h2>
          <ul className="list">
            {others.map((item) => (
              <li key={item.id}>
                <button type="button" className="row" onClick={() => onOpenRule(String(item.id))}>
                  <span className="row-text">
                    <span className="row-title">{item.statement}</span> <span className="row-detail">{ruleSource(item)}</span>
                  </span>
                  <span className="row-arrow" aria-hidden="true" />
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}

      {canChange && pair && (
        <section aria-label="Choose one rule">
          <h2 className="list-label">These rules disagree. Which one should your agents follow?</h2>
          <ul className="list">
            {[rule, ...others].map((item) => (
              <li key={item.id}>
                <button type="button" className="row" disabled={busy} onClick={() => onSettle(pair, item, item === rule ? others[0] : rule)}>
                  <span className="row-text">
                    <span className="row-title">{item.statement}</span> <span className="row-detail">{ruleSource(item)}</span>
                  </span>
                </button>
              </li>
            ))}
          </ul>
        </section>
      )}

      {canChange && rule.state === "off" && <p className="row-detail">This rule cannot be turned back on. Add it again if you need it.</p>}

      {canChange && (rule.state === "waiting" || rule.state === "testing") && (
        <div className="actions">
          <button type="button" disabled={busy} onClick={onPause}>
            Keep this rule off
          </button>
        </div>
      )}

      {canChange && !conflict && (
        <div className="actions">
          {rule.state === "on" && (
            <button type="button" className={harmful ? "primary" : undefined} disabled={busy} onClick={onPause}>
              Pause this rule
            </button>
          )}
          {canTurnOn && !harmful && (
            <button type="button" className="primary" disabled={busy} onClick={() => onApprove("")}>
              {rule.state === "paused" ? "Turn it back on" : "Approve"}
            </button>
          )}
          {canTurnOn && harmful && !forcing && (
            <button type="button" onClick={() => setForcing(true)}>
              Turn it on anyway
            </button>
          )}
        </div>
      )}
      {canChange && !conflict && canTurnOn && harmful && forcing && (
        <form className="change-form" onSubmit={submit}>
          <label>
            This rule made results worse. Why should your agents follow it?
            <textarea rows={2} value={reason} onChange={(event) => setReason(event.target.value)} />
          </label>
          <div className="actions">
            <button type="button" className="primary" onClick={() => setForcing(false)}>
              Leave it off
            </button>
            <button type="submit" className="quiet" disabled={busy || !reason.trim()}>
              Turn it on anyway
            </button>
          </div>
        </form>
      )}
    </>
  );
}

function AddRule({
  domains,
  busy,
  onAdd,
  onCancel,
}: {
  domains: DomainView[];
  busy: boolean;
  onAdd: (domainId: string, statement: string) => Promise<void>;
  onCancel: () => void;
}) {
  const [statement, setStatement] = useState("");
  const [domainId, setDomainId] = useState(String(domains[0]?.id ?? ""));
  return (
    <form
      className="change-form stack"
      onSubmit={(event) => {
        event.preventDefault();
        if (statement.trim()) {
          void onAdd(domainId, statement.trim());
        }
      }}
    >
      {domains.length > 1 && (
        <label>
          Which goal is it for?
          <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
            {domains.map((domain) => (
              <option key={String(domain.id)} value={String(domain.id)}>
                {domain.goal || domain.id}
              </option>
            ))}
          </select>
        </label>
      )}
      <label>
        What should your agents always do?
        <textarea rows={2} value={statement} onChange={(event) => setStatement(event.target.value)} />
        <span className="row-detail">Your agents follow it straight away, unless it disagrees with another rule.</span>
      </label>
      <div className="actions">
        <button type="submit" className="primary" disabled={busy || !statement.trim()}>
          Save rule
        </button>
        <button type="button" className="text-button" onClick={onCancel}>
          Cancel
        </button>
      </div>
    </form>
  );
}
