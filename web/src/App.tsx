import { FormEvent, useEffect, useState } from "react";
import { asRows, getJSON, postJSON } from "./api";
import { LessonCard } from "./LessonCard";
import { PracticePanel } from "./PracticePanel";
import { ReviewCard } from "./ReviewCard";
import { SignIn } from "./SignIn";
import { TeamPanel } from "./TeamPanel";
import { actionStateLabel, caseConditionLabel } from "./format";
import type {
  ActivationPreview,
  DomainView,
  ExplainView,
  FieldDecision,
  LessonExplain,
  LessonView,
  Principal,
  Row,
  ShadowRecord,
  ShadowSummary,
  SpecialistTrace,
} from "./types";

const tabs = [
  { id: "proposals", label: "Review answers" },
  { id: "lessons", label: "Lessons" },
  { id: "cases", label: "Cases" },
  { id: "actions", label: "Actions" },
  { id: "practice", label: "Practice" },
  { id: "team", label: "Specialists" },
] as const;

export function App() {
  const [tab, setTab] = useState<(typeof tabs)[number]["id"]>("proposals");
  const [status, setStatus] = useState<Row | null>(null);
  const [rows, setRows] = useState<Row[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [principal, setPrincipal] = useState<Principal | null>(null);
  const [token, setToken] = useState("");
  const [ready, setReady] = useState(false);
  const [proposalDetails, setProposalDetails] = useState<Record<string, ExplainView>>({});
  const [lessonDetails, setLessonDetails] = useState<Record<string, LessonExplain>>({});
  const [lessonPreviews, setLessonPreviews] = useState<Record<string, ActivationPreview>>({});
  const [domains, setDomains] = useState<DomainView[]>([]);
  const [shadowRecords, setShadowRecords] = useState<ShadowRecord[]>([]);
  const [shadowSummary, setShadowSummary] = useState<ShadowSummary | null>(null);
  const [traces, setTraces] = useState<SpecialistTrace[]>([]);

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
      const loadedDomains = (await getJSON("/api/domains")) as DomainView[];
      setDomains(Array.isArray(loadedDomains) ? loadedDomains : []);
      if (next === "practice") {
        const records = asRows(await getJSON("/api/shadow"));
        setShadowRecords(records as ShadowRecord[]);
        setShadowSummary((await getJSON("/api/shadow/summary")) as ShadowSummary);
        setRows(records);
        return;
      }
      if (next === "team") {
        const nextTraces = asRows(await getJSON("/api/specialists"));
        setTraces(nextTraces as SpecialistTrace[]);
        setRows(nextTraces);
        return;
      }
      const path =
        next === "cases" ? "/api/cases" : next === "lessons" ? "/api/lessons" : next === "actions" ? "/api/actions" : "/api/proposals";
      const nextRows = asRows(await getJSON(path));
      setRows(nextRows);
      if (next === "proposals") {
        const details: Record<string, ExplainView> = {};
        for (const row of nextRows) {
          const id = String(row.id ?? "");
          if (!id) {
            continue;
          }
          details[id] = (await getJSON(`/api/explain/${id}`)) as ExplainView;
        }
        setProposalDetails(details);
      }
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
    setProposalDetails({});
    setLessonDetails({});
    setLessonPreviews({});
  }

  async function openProposal(id: string) {
    const detail = (await getJSON(`/api/explain/${id}`)) as ExplainView;
    setProposalDetails((current) => ({ ...current, [id]: detail }));
    return detail;
  }

  async function decide(proposal: Row, verdict: "accept" | "reject") {
    setError("");
    setNotice("");
    try {
      const id = String(proposal.id ?? "");
      if (!proposalDetails[id]) {
        await openProposal(id);
      }
      await postJSON("/api/decide", { proposal_id: id, verdict, comment: verdict === "accept" ? "Accepted in review" : "Rejected in review" });
      setNotice(verdict === "accept" ? "Answer accepted." : "Answer rejected.");
      await refresh("proposals");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function decideFields(proposal: Row, decisions: FieldDecision[], comment: string) {
    setError("");
    setNotice("");
    try {
      await postJSON("/api/decide", {
        proposal_id: proposal.id,
        verdict: "accept",
        comment,
        field_decisions: decisions,
      });
      setNotice("Field decisions submitted.");
      await refresh("proposals");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function correct(proposal: Row, answer: string, words: string) {
    setError("");
    setNotice("");
    try {
      await postJSON("/api/corrections", {
        case_id: proposal.case_id,
        proposal_id: proposal.id,
        correction: answer,
        words,
      });
      setNotice("Corrected answer submitted.");
      await refresh("proposals");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function leaveFeedback(proposal: Row, words: string) {
    setError("");
    setNotice("");
    try {
      await postJSON("/api/feedback", {
        words,
        case_id: proposal.case_id,
        proposal_id: proposal.id,
        looking_at: { proposal_id: proposal.id, case_id: proposal.case_id },
      });
      setNotice("Feedback recorded.");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function inspectLesson(id: string) {
    const detail = (await getJSON(`/api/explain/${id}`)) as LessonExplain;
    setLessonDetails((current) => ({ ...current, [id]: detail }));
  }

  async function assessLesson(lesson: LessonView): Promise<ActivationPreview | null> {
    setError("");
    setNotice("");
    const id = String(lesson.id ?? "");
    try {
      await postJSON("/api/lessons/prepare-activation", { lesson_id: id, kind: lesson.kind || "judgment" });
      await postJSON("/api/lessons/assess", { lesson_id: id, held_out: true });
      const preview = (await postJSON("/api/lessons/preview-activation", { lesson_id: id })) as ActivationPreview;
      setLessonPreviews((current) => ({ ...current, [id]: preview }));
      await inspectLesson(id);
      setNotice("Lesson assessment is ready to review.");
      await refresh("lessons");
      return preview;
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
      return null;
    }
  }

  async function approveLesson(lesson: LessonView) {
    setError("");
    setNotice("");
    const id = String(lesson.id ?? "");
    try {
      const preview = lessonPreviews[id] ?? (await assessLesson(lesson));
      if (!preview) {
        return;
      }
      await postJSON("/api/lessons/activate", {
        lesson_id: id,
        consented_case_ids: preview.changed_settled_decisions ?? [],
      });
      setNotice("Lesson approved and activated.");
      await refresh("lessons");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function rejectLesson(id: string) {
    setError("");
    setNotice("");
    try {
      await postJSON("/api/lessons/withdraw", { lesson_id: id });
      setNotice("Lesson rejected.");
      await refresh("lessons");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  if (!ready) {
    return (
      <div className="page">
        <p>Checking session…</p>
      </div>
    );
  }

  if (!principal) {
    return <SignIn token={token} error={error} onToken={setToken} onSubmit={(event) => void signIn(event)} />;
  }

  const counts = (status?.counts ?? {}) as Row;
  const waiting = counts.waiting_for_person ?? counts.waiting ?? "";

  return (
    <div className="page">
      <header>
        <h1>Agent Factory</h1>
        <p>Review proposed answers in plain language, correct them, and decide which lessons to keep.</p>
        <p>
          Signed in as {principal.name} ({principal.role || "reviewer"})
        </p>
        <button type="button" onClick={() => void signOut()}>
          Sign out
        </button>
      </header>
      <nav aria-label="Primary">
        {tabs.map((item) => (
          <button key={item.id} type="button" aria-pressed={tab === item.id} onClick={() => setTab(item.id)}>
            {item.label}
          </button>
        ))}
      </nav>
      {status && (
        <p className="status" aria-live="polite">
          {waiting === ""
            ? "Review queue loaded."
            : `${String(waiting)} ${Number(waiting) === 1 ? "case" : "cases"} waiting for a person.`}
        </p>
      )}
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}

      {tab === "proposals" && (
        <section aria-label="Proposed answers">
          {rows.length === 0 && <p>No proposed answers are waiting.</p>}
          {rows.map((row) => {
            const id = String(row.id ?? "");
            return (
              <ReviewCard
                key={id}
                proposal={row}
                detail={proposalDetails[id] ?? null}
                onOpen={() => void openProposal(id)}
                onAccept={() => void decide(row, "accept")}
                onReject={() => void decide(row, "reject")}
                onCorrect={(answer, words) => void correct(row, answer, words)}
                onFieldDecide={(decisions, comment) => void decideFields(row, decisions, comment)}
                onFeedback={(words) => void leaveFeedback(row, words)}
              />
            );
          })}
        </section>
      )}

      {tab === "lessons" && (
        <section aria-label="Candidate lessons">
          {rows.length === 0 && <p>No lessons have been captured yet.</p>}
          {rows.map((row) => {
            const lesson = row as LessonView;
            const id = String(lesson.id ?? "");
            return (
              <LessonCard
                key={id}
                lesson={lesson}
                detail={lessonDetails[id] ?? null}
                preview={lessonPreviews[id] ?? null}
                onInspect={() => void inspectLesson(id)}
                onAssess={() => void assessLesson(lesson)}
                onApprove={() => void approveLesson(lesson)}
                onReject={() => void rejectLesson(id)}
              />
            );
          })}
        </section>
      )}

      {tab === "cases" && (
        <section aria-label="Cases">
          {rows.length === 0 && <p>No cases are open.</p>}
          {rows.map((row) => (
            <article className="card" key={String(row.id)}>
              <h2>{String(row.kind ?? "Case")}</h2>
              <p>Status: {caseConditionLabel(row.condition)}</p>
              <p>Items: {Array.isArray(row.members) ? row.members.join(", ") : "none"}</p>
            </article>
          ))}
        </section>
      )}

      {tab === "practice" && (
        <PracticePanel
          domains={domains}
          records={shadowRecords}
          summary={shadowSummary}
          onToggle={(domainId, mode) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/domains/${domainId}/mode`, { mode });
                setNotice(mode === "practice" ? "Domain switched to practice mode." : "Domain switched to live mode.");
                await refresh("practice");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onCompare={(shadowId, observed) => {
            void (async () => {
              setError("");
              try {
                await postJSON("/api/shadow/outcomes", { shadow_id: shadowId, observed });
                setNotice("Shadow proposal compared with the real outcome.");
                await refresh("practice");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}

      {tab === "team" && (
        <TeamPanel
          domains={domains}
          traces={traces}
          onEvaluate={(domainId) => {
            void (async () => {
              setError("");
              try {
                await postJSON("/api/specialists/baseline", { domain_id: domainId });
                setNotice("Baseline gate report is ready.");
                await refresh("team");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onPromote={(domainId) => {
            void (async () => {
              setError("");
              try {
                await postJSON("/api/specialists/promote", { domain_id: domainId });
                setNotice("Specialist-team mode promoted.");
                await refresh("team");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onOverride={(domainId, reason) => {
            void (async () => {
              setError("");
              try {
                await postJSON("/api/specialists/promote", { domain_id: domainId, force: true, override_reason: reason });
                setNotice("Owner override recorded and specialists enabled.");
                await refresh("team");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onDisable={(domainId) => {
            void (async () => {
              setError("");
              try {
                await postJSON("/api/specialists/disable", { domain_id: domainId });
                setNotice("Domain returned to single-agent mode.");
                await refresh("team");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}

      {tab === "actions" && (
        <section aria-label="Outside actions">
          {rows.length === 0 && <p>No approved changes have been sent yet.</p>}
          {rows.map((row) => (
            <article className="card" key={String(row.id)}>
              <h2>Change for {String(row.target ?? "unconfigured target")}</h2>
              <p>State: {actionStateLabel(row.state)}</p>
            </article>
          ))}
        </section>
      )}
    </div>
  );
}
