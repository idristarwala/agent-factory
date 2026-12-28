import { FormEvent, useEffect, useState } from "react";
import { asRows, deleteJSON, getJSON, pageMeta, postJSON, setUnauthorizedHandler } from "./api";
import { CaseDetail } from "./CaseDetail";
import { ConflictsPanel } from "./ConflictsPanel";
import { QuestionsPanel } from "./QuestionsPanel";
import { BulkReview } from "./BulkReview";
import { EvalPanel } from "./EvalPanel";
import { LessonCard } from "./LessonCard";
import { TriggersPanel } from "./TriggersPanel";
import { AddonsPanel } from "./AddonsPanel";
import { DomainsPanel } from "./DomainsPanel";
import { DriftPanel } from "./DriftPanel";
import { ImageGallery } from "./ImageGallery";
import { LineagePanel } from "./LineagePanel";
import { PinsPanel } from "./PinsPanel";
import { PracticePanel } from "./PracticePanel";
import { ReviewCard } from "./ReviewCard";
import { SetReview } from "./SetReview";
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
  ReviewGroup,
  BulkPreview,
  ProposalSetView,
  PinView,
  ExplainView as SetMemberView,
  EvalRunView,
  TriggerView,
  TriggerRunView,
  InstalledAddon,
  AddonPin,
  LineageView,
  ImageEvidence,
} from "./types";

const tabs = [
  { id: "proposals", label: "Review answers" },
  { id: "bulk", label: "Bulk review" },
  { id: "sets", label: "Sets" },
  { id: "pins", label: "Pins" },
  { id: "lessons", label: "Lessons" },
  { id: "cases", label: "Cases" },
  { id: "conflicts", label: "Conflicts" },
  { id: "actions", label: "Actions" },
  { id: "practice", label: "Practice" },
  { id: "team", label: "Specialists" },
  { id: "evaluate", label: "Evaluate" },
  { id: "triggers", label: "Triggers" },
  { id: "addons", label: "Add-ons" },
  { id: "domains", label: "Domains" },
  { id: "drift", label: "Drift" },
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
  const [groups, setGroups] = useState<ReviewGroup[]>([]);
  const [bulkPreview, setBulkPreview] = useState<BulkPreview | null>(null);
  const [sets, setSets] = useState<ProposalSetView[]>([]);
  const [setDetail, setSetDetail] = useState<{ set?: ProposalSetView; members?: SetMemberView[] } | null>(null);
  const [pins, setPins] = useState<PinView[]>([]);
  const [pinOnDecide, setPinOnDecide] = useState(false);
  const [evalRuns, setEvalRuns] = useState<EvalRunView[]>([]);
  const [triggers, setTriggers] = useState<TriggerView[]>([]);
  const [triggerRuns, setTriggerRuns] = useState<TriggerRunView[]>([]);
  const [memoryEnabled, setMemoryEnabled] = useState<Record<string, boolean>>({});
  const [addons, setAddons] = useState<InstalledAddon[]>([]);
  const [addonPins, setAddonPins] = useState<AddonPin[]>([]);
  const [caseLineage, setCaseLineage] = useState<Record<string, LineageView>>({});
  const [questions, setQuestions] = useState<Row[]>([]);
  const [conflicts, setConflicts] = useState<Row[]>([]);
  const [caseDetail, setCaseDetail] = useState<Row | null>(null);
  const [generatedSecret, setGeneratedSecret] = useState("");
  const [proposalCursor, setProposalCursor] = useState("");
  const [busy, setBusy] = useState(false);
  const [bulkItemErrors, setBulkItemErrors] = useState<Record<string, string>>({});
  const [admitDomain, setAdmitDomain] = useState("");
  const [admitItem, setAdmitItem] = useState("");
  const [driftMetrics, setDriftMetrics] = useState<Row[]>([]);
  const [circuitBreakers, setCircuitBreakers] = useState<Row[]>([]);
  const [notifications, setNotifications] = useState<Row[]>([]);
  const [gaps, setGaps] = useState<Row[]>([]);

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
      if (next === "bulk") {
        const nextGroups = (await getJSON("/api/approvals/groups")) as ReviewGroup[];
        setGroups(Array.isArray(nextGroups) ? nextGroups : []);
        setRows([]);
        return;
      }
      if (next === "sets") {
        const nextSets = (await getJSON("/api/proposal-sets")) as ProposalSetView[];
        setSets(Array.isArray(nextSets) ? nextSets : []);
        setRows([]);
        return;
      }
      if (next === "pins") {
        const nextPins = (await getJSON("/api/pins")) as PinView[];
        setPins(Array.isArray(nextPins) ? nextPins : []);
        setRows([]);
        return;
      }
      if (next === "evaluate") {
        const nextRuns = (await getJSON("/api/evaluations")) as EvalRunView[];
        setEvalRuns(Array.isArray(nextRuns) ? nextRuns : []);
        setRows([]);
        return;
      }
      if (next === "addons") {
        const listed = (await getJSON("/api/addons")) as InstalledAddon[];
        setAddons(Array.isArray(listed) ? listed : []);
        const loaded = (await getJSON("/api/domains")) as DomainView[];
        const domainRows = Array.isArray(loaded) ? loaded : [];
        setDomains(domainRows);
        const pins: AddonPin[] = [];
        for (const domain of domainRows) {
          const id = String(domain.id ?? "");
          if (!id) {
            continue;
          }
          const nextPins = (await getJSON(`/api/domains/${id}/addons`)) as AddonPin[];
          if (Array.isArray(nextPins)) {
            pins.push(...nextPins);
          }
        }
        setAddonPins(pins);
        setRows([]);
        return;
      }
      if (next === "triggers") {
        const loaded = (await getJSON("/api/domains")) as DomainView[];
        const domainRows = Array.isArray(loaded) ? loaded : [];
        const nextTriggers: TriggerView[] = [];
        const nextRuns: TriggerRunView[] = [];
        const memory: Record<string, boolean> = {};
        for (const domain of domainRows) {
          const id = String(domain.id ?? "");
          if (!id) {
            continue;
          }
          memory[id] = Boolean((domain as { decision_memory?: { enabled?: boolean } }).decision_memory?.enabled);
          const listed = (await getJSON(`/api/domains/${id}/triggers`)) as TriggerView[];
          if (Array.isArray(listed)) {
            nextTriggers.push(...listed);
          }
          const runs = (await getJSON(`/api/domains/${id}/triggers/runs`)) as TriggerRunView[];
          if (Array.isArray(runs)) {
            nextRuns.push(...runs);
          }
        }
        setMemoryEnabled(memory);
        setTriggers(nextTriggers);
        setTriggerRuns(nextRuns);
        setRows([]);
        return;
      }
      if (next === "lessons") {
        const nextRows = asRows(await getJSON("/api/lessons"));
        setRows(nextRows);
        setQuestions(asRows(await getJSON("/api/questions?limit=50")));
        setConflicts(asRows(await getJSON("/api/conflicts?limit=50")));
        return;
      }
      if (next === "conflicts") {
        setConflicts(asRows(await getJSON("/api/conflicts?limit=50")));
        setRows([]);
        return;
      }
      if (next === "cases") {
        const nextRows = asRows(await getJSON("/api/cases?limit=50"));
        setRows(nextRows);
        return;
      }
      if (next === "drift") {
        setDriftMetrics(asRows(await getJSON("/api/drift")));
        setCircuitBreakers(asRows(await getJSON("/api/circuit-breakers")));
        setNotifications(asRows(await getJSON("/api/notifications")));
        setGaps(asRows(await getJSON("/api/gaps")));
        setRows([]);
        return;
      }
      if (next === "actions") {
        setRows(asRows(await getJSON("/api/actions?limit=50")));
        return;
      }
      const payload = await getJSON("/api/proposals?status=pending&limit=50");
      const nextRows = asRows(payload);
      setRows(nextRows);
      setProposalCursor(String(pageMeta(payload).next_cursor ?? ""));
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    void loadSession();
  }, []);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      setPrincipal(null);
      setStatus(null);
      setRows([]);
    });
    return () => setUnauthorizedHandler(null);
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
    setBusy(true);
    try {
      const id = String(proposal.id ?? "");
      await postJSON("/api/decide", {
        proposal_id: id,
        verdict,
        comment: verdict === "accept" ? "Accepted in review" : "Rejected in review",
        pin: pinOnDecide && verdict === "accept",
      });
      setNotice(verdict === "accept" ? "Answer accepted." : "Answer rejected.");
      await refresh("proposals");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setBusy(false);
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
        pin: pinOnDecide,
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
        pin: pinOnDecide,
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

  async function previewBulk(ids: string[], groupKey?: string) {
    setError("");
    try {
      const preview = (await postJSON("/api/approvals/bulk-preview", { proposal_ids: ids, group_key: groupKey })) as BulkPreview;
      setBulkPreview(preview);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function decideBulk(verdict: "accept" | "reject", reason: string) {
    if (!bulkPreview) {
      setError("Preview every change before a bulk decision.");
      return;
    }
    setError("");
    try {
      const result = (await postJSON("/api/approvals/bulk-decide", {
        preview_id: bulkPreview.id,
        preview_hash: bulkPreview.content_hash,
        verdict,
        reason,
        items: (bulkPreview.items ?? []).map((item) => ({
          proposal_id: item.proposal_id,
          expected_version: item.expected_version,
        })),
      })) as Row;
      const errors: Record<string, string> = {};
      const items = Array.isArray(result.items) ? (result.items as Row[]) : [];
      for (const item of items) {
        if (item.error) {
          errors[String(item.proposal_id ?? "")] = String(item.error);
        }
      }
      setBulkItemErrors(errors);
      setNotice(verdict === "accept" ? "Previewed changes approved." : "Previewed changes rejected.");
      if (Object.keys(errors).length === 0) {
        setBulkPreview(null);
      }
      await refresh("bulk");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function openSet(id: string) {
    setError("");
    try {
      setSetDetail((await getJSON(`/api/proposal-sets/${id}`)) as { set?: ProposalSetView; members?: SetMemberView[] });
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function decideSet(id: string, verdict: "accept" | "reject" | "hold", version?: number) {
    setError("");
    try {
      await postJSON(`/api/proposal-sets/${id}/decide`, { verdict, comment: `${verdict} the set`, expected_version: version });
      setNotice(`Set ${verdict} recorded.`);
      setSetDetail(null);
      await refresh("sets");
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  async function releasePin(id: string) {
    setError("");
    try {
      await deleteJSON(`/api/pins/${id}`);
      setNotice("Pin released.");
      await refresh(tab);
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

  async function approveLesson(lesson: LessonView, force = false, overrideReason = "") {
    setError("");
    setNotice("");
    const id = String(lesson.id ?? "");
    try {
      const preview = lessonPreviews[id] ?? (await assessLesson(lesson));
      if (!preview && !force) {
        return;
      }
      await postJSON("/api/lessons/activate", {
        lesson_id: id,
        consented_case_ids: preview?.changed_settled_decisions ?? [],
        force,
        override_reason: overrideReason,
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

      {tab === "bulk" && (
        <BulkReview
          groups={groups}
          preview={bulkPreview}
          onPreviewGroup={(group) => void previewBulk(group.proposal_ids ?? [], group.key)}
          onPreviewSelected={(ids) => void previewBulk(ids)}
          onDecide={(verdict, reason) => void decideBulk(verdict, reason)}
          itemErrors={bulkItemErrors}
          busy={busy}
        />
      )}

      {tab === "sets" && (
        <SetReview
          sets={sets}
          detail={setDetail}
          onOpen={(id) => void openSet(id)}
          onDecide={(id, verdict, version) => void decideSet(id, verdict, version)}
        />
      )}

      {tab === "pins" && <PinsPanel pins={pins} onRelease={(id) => void releasePin(id)} />}

      {tab === "proposals" && (
        <section aria-label="Proposed answers">
          {rows.length === 0 && <p>No proposed answers are waiting.</p>}
          {proposalCursor && (
            <button
              type="button"
              onClick={() => {
                void (async () => {
                  const payload = await getJSON(`/api/proposals?status=pending&limit=50&cursor=${encodeURIComponent(proposalCursor)}`);
                  setRows((current) => [...current, ...asRows(payload)]);
                  setProposalCursor(String(pageMeta(payload).next_cursor ?? ""));
                })();
              }}
            >
              Load more proposals
            </button>
          )}
          {rows.map((row) => {
            const id = String(row.id ?? "");
            return (
              <ReviewCard
                key={id}
                proposal={row}
                detail={proposalDetails[id] ?? null}
                onOpen={() => void openProposal(id)}
                busy={busy}
                onAccept={() => void decide(row, "accept")}
                onReject={() => void decide(row, "reject")}
                onCorrect={(answer, words) => void correct(row, answer, words)}
                onFieldDecide={(decisions, comment) => void decideFields(row, decisions, comment)}
                onFeedback={(words) => void leaveFeedback(row, words)}
                pinOnDecide={pinOnDecide}
                onPinChange={setPinOnDecide}
                onReleasePin={(id) => void releasePin(id)}
                onOpenCase={(caseId) => {
                  setTab("cases");
                  setNotice(`Opened lineage case ${caseId}`);
                }}
              />
            );
          })}
        </section>
      )}

      {tab === "lessons" && (
        <>
          <QuestionsPanel
            questions={questions}
            onAnswer={(id, choice) => {
              void (async () => {
                setError("");
                try {
                  await postJSON(`/api/questions/${id}/answer`, { choice });
                  setNotice("Clarification answered.");
                  await refresh("lessons");
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                }
              })();
            }}
          />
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
                  busy={busy}
                  onInspect={() => void inspectLesson(id)}
                  onAssess={() => void assessLesson(lesson)}
                  onApprove={(force, reason) => void approveLesson(lesson, force, reason)}
                  onReject={() => void rejectLesson(id)}
                  onPause={() => {
                    void (async () => {
                      setError("");
                      try {
                        await postJSON("/api/lessons/pause", { lesson_id: id });
                        setNotice("Lesson paused.");
                        await refresh("lessons");
                      } catch (err) {
                        setError(err instanceof Error ? err.message : String(err));
                      }
                    })();
                  }}
                  onConfirm={(statement, scopeText) => {
                    void (async () => {
                      setError("");
                      try {
                        const scope = JSON.parse(scopeText) as Record<string, unknown>;
                        await postJSON("/api/lessons/confirm-understanding", { lesson_id: id, statement, scope });
                        setNotice("Lesson understanding confirmed.");
                        await refresh("lessons");
                      } catch (err) {
                        setError(err instanceof Error ? err.message : String(err));
                      }
                    })();
                  }}
                  onClassify={(kind) => {
                    void (async () => {
                      setError("");
                      try {
                        await postJSON("/api/lessons/classify", { lesson_id: id, kind });
                        setNotice("Lesson classified.");
                        await refresh("lessons");
                      } catch (err) {
                        setError(err instanceof Error ? err.message : String(err));
                      }
                    })();
                  }}
                />
              );
            })}
          </section>
        </>
      )}

      {tab === "conflicts" && (
        <ConflictsPanel
          conflicts={conflicts}
          onSettle={(id, winner, reason) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/conflicts/${id}/settle`, { winner, reason });
                setNotice("Conflict settled.");
                await refresh("conflicts");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}

      {tab === "cases" && (
        <section aria-label="Cases">
          <form
            onSubmit={(event) => {
              event.preventDefault();
              void (async () => {
                setError("");
                try {
                  await postJSON("/api/admit", { domain_id: admitDomain || domains[0]?.id, item_id: admitItem, auto_advance: false });
                  setNotice("Case admitted.");
                  setAdmitItem("");
                  await refresh("cases");
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                }
              })();
            }}
          >
            <label>
              Domain
              <select value={admitDomain || String(domains[0]?.id ?? "")} onChange={(event) => setAdmitDomain(event.target.value)}>
                {domains.map((domain) => (
                  <option key={String(domain.id)} value={String(domain.id)}>
                    {String(domain.id)}
                  </option>
                ))}
              </select>
            </label>
            <label>
              Item id
              <input value={admitItem} onChange={(event) => setAdmitItem(event.target.value)} />
            </label>
            <button type="submit">Admit case</button>
          </form>
          {rows.length === 0 && <p>No cases are open.</p>}
          {rows.map((row) => (
            <article className="card" key={String(row.id)}>
              <h2>{String(row.kind ?? "Case")}</h2>
              <p>Status: {caseConditionLabel(row.condition)}</p>
              <p>Items: {Array.isArray(row.members) ? row.members.join(", ") : "none"}</p>
              <ImageGallery images={row.images as ImageEvidence[] | undefined} />
              <button
                type="button"
                onClick={() => {
                  void (async () => {
                    const id = String(row.id ?? "");
                    const detail = (await getJSON(`/api/cases/${id}`)) as Row;
                    const evidence = asRows(await getJSON(`/api/explain/${String(row.proposal_id ?? id)}`));
                    setCaseDetail({ ...detail, evidence: (detail.evidence as unknown) ?? evidence });
                    if (!caseLineage[id]) {
                      const lineage = (await getJSON(`/api/cases/${id}/lineage`)) as LineageView;
                      setCaseLineage((current) => ({ ...current, [id]: lineage }));
                      setCaseDetail((current) => (current ? { ...current, lineage } : current));
                    }
                  })();
                }}
              >
                Open case detail
              </button>
              <LineagePanel
                lineage={caseLineage[String(row.id)] ?? (row.lineage as LineageView | undefined)}
                onOpenCase={(caseId) => {
                  setTab("cases");
                  setNotice(`Opened lineage case ${caseId}`);
                }}
              />
            </article>
          ))}
          {caseDetail && (
            <CaseDetail
              detail={caseDetail}
              onClose={() => setCaseDetail(null)}
              onOpenCase={(caseId) => setNotice(`Opened lineage case ${caseId}`)}
              onTurn={(message) => {
                void (async () => {
                  setError("");
                  try {
                    await postJSON(`/api/cases/${String(caseDetail.id)}/turns`, { message });
                    setCaseDetail((await getJSON(`/api/cases/${String(caseDetail.id)}`)) as Row);
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
              onObserve={() => {
                void (async () => {
                  setError("");
                  try {
                    await postJSON("/api/observe", { case_id: caseDetail.id });
                    setCaseDetail((await getJSON(`/api/cases/${String(caseDetail.id)}`)) as Row);
                    setNotice("Observation recorded.");
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            />
          )}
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
          {rows.map((row) => {
            const verification = row.verification as { state?: string; note?: string } | undefined;
            return (
              <article className="card" key={String(row.id)}>
                <h2>Change for {String(row.target ?? "unconfigured target")}</h2>
                <p>State: {actionStateLabel(row.state)}</p>
                <p>Readback: {verification?.state ? String(verification.state) : "not verified yet"}</p>
                {verification?.note && <p>{String(verification.note)}</p>}
                <ActionLifecycle
                  action={row}
                  onDone={async (notice) => {
                    setNotice(notice);
                    await refresh("actions");
                  }}
                  onError={setError}
                />
              </article>
            );
          })}
        </section>
      )}

      {tab === "evaluate" && (
        <EvalPanel
          domains={domains}
          runs={evalRuns}
          onRun={(domainId, casesText) => {
            void (async () => {
              setError("");
              try {
                const trimmed = casesText.trim();
                const cases = trimmed.startsWith("[")
                  ? (JSON.parse(trimmed) as unknown[])
                  : trimmed
                      .split("\n")
                      .map((line) => line.trim())
                      .filter(Boolean)
                      .map((line) => JSON.parse(line) as unknown);
                await postJSON(`/api/domains/${domainId}/evaluate`, { cases });
                setNotice("Evaluation scorecard is ready.");
                await refresh("evaluate");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}

      {tab === "addons" && (
        <AddonsPanel
          addons={addons}
          pins={addonPins}
          domains={domains}
          onInstall={(path) => {
            void (async () => {
              setError("");
              try {
                await postJSON("/api/addons", { path });
                setNotice("Add-on installed. Review it before pinning.");
                await refresh("addons");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onReview={(name, version) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/addons/${name}/review`, { version });
                setNotice("Add-on reviewed.");
                await refresh("addons");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onPin={(name, version, domainId) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/addons/${name}/pin`, { version, domain_id: domainId });
                setNotice("Add-on pinned to the domain.");
                await refresh("addons");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onRemove={(name, version, domainId) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/addons/${name}/remove`, { version, domain_id: domainId });
                setNotice(domainId ? "Add-on unpinned." : "Add-on removed.");
                await refresh("addons");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}

      {tab === "domains" && <DomainsPanel domains={domains} />}

      {tab === "drift" && (
        <DriftPanel
          metrics={driftMetrics}
          breakers={circuitBreakers}
          notifications={notifications}
          gaps={gaps}
          domains={domains}
          onMine={(domainId) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/domains/${domainId}/diagnose`, { window: "24h" });
                setNotice("Failure gaps mined.");
                await refresh("drift");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onDraft={(gapId, kind) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/gaps/${gapId}/draft`, { kind });
                setNotice(kind === "check" ? "Steward check draft captured." : "Steward lesson draft captured.");
                await refresh("drift");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}

      {tab === "triggers" && (
        <TriggersPanel
          domains={domains}
          triggers={triggers}
          runs={triggerRuns}
          memoryEnabled={memoryEnabled}
          generatedSecret={generatedSecret}
          onDismissSecret={() => setGeneratedSecret("")}
          onToggleMemory={(domainId, enabled) => {
            void (async () => {
              setError("");
              try {
                await postJSON(`/api/domains/${domainId}/decision-memory`, { enabled });
                setNotice(enabled ? "Decision memory enabled." : "Decision memory disabled.");
                await refresh("triggers");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
          onCreate={(domainId, kind, extra) => {
            void (async () => {
              setError("");
              try {
                const created = (await postJSON(`/api/domains/${domainId}/triggers`, { kind, ...extra })) as Row;
                if (created.secret) {
                  setGeneratedSecret(String(created.secret));
                }
                setNotice("Trigger saved.");
                await refresh("triggers");
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        />
      )}
    </div>
  );
}

function ActionLifecycle({
  action,
  onDone,
  onError,
}: {
  action: Row;
  onDone: (notice: string) => Promise<void>;
  onError: (message: string) => void;
}) {
  const state = String(action.state ?? "");
  const id = String(action.id ?? "");
  async function run(path: string, body: unknown, notice: string) {
    try {
      await postJSON(path, body);
      await onDone(notice);
    } catch (err) {
      onError(err instanceof Error ? err.message : String(err));
    }
  }
  return (
    <div className="actions">
      {(state === "" || state === "previewed" || state === "draft") && (
        <button type="button" onClick={() => void run("/api/preview", { case_id: action.case_id, target: action.target, content: action.content ?? {} }, "Preview recorded.")}>
          Preview
        </button>
      )}
      {(state === "previewed" || state === "pending_authorization") && (
        <button type="button" className="primary" onClick={() => void run("/api/authorize", { preview_id: action.preview_id ?? id }, "Authorization recorded.")}>
          Authorize
        </button>
      )}
      {(state === "authorized" || state === "approved") && (
        <button type="button" className="primary" onClick={() => void run("/api/execute", { action_id: id }, "Action executed.")}>
          Execute
        </button>
      )}
      {(state === "sent" || state === "unknown" || state === "executed") && (
        <button type="button" onClick={() => void run("/api/settle", { action_id: id, outcome: "confirmed" }, "Action settled.")}>
          Settle
        </button>
      )}
      <button
        type="button"
        onClick={() => void run(`/api/deliveries/${id}/verify`, {}, "Readback verification recorded.")}
      >
        Verify delivery
      </button>
      <button type="button" className="danger" onClick={() => void run(`/api/deliveries/${id}/undo`, { reason: "operator undo" }, "Delivery undone.")}>
        Undo delivery
      </button>
    </div>
  );
}
