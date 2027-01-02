import { FormEvent, useCallback, useEffect, useMemo, useRef, useState } from "react";
import { asRows, deleteJSON, getJSON, pageMeta, postJSON, setUnauthorizedHandler } from "../api";
import { loadNeeds, noNeeds, type Needs } from "../needs";
import { buildPath, navigateTo, parseRoute, type FindingsPlace } from "../route";
import { type BuildRequest } from "../builds";
import { clearOffsets, subscribeStream } from "../streams";
import { isOwner, menuForTab, ownerOrPolicy, pages, tabs, type TabId } from "../workspaces";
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
  SwarmBuildView,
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
} from "../types";

/** Screens in the simple layout. The rest open from Advanced. */
export const plainPages = new Set<TabId>(["home", "needs-you", "agents", "findings", "start", "build", "rules", "advanced"]);

export type VisitProps = {
  /** True when the page just loaded, so a session may already be open. */
  first: boolean;
  /** What went wrong while the last visit ended. */
  error: string;
  /** Ends the visit. The app mounts again with nothing of this person in it. */
  onEnd: (error: string) => void;
};

export function useAppController({ first, error: lastError, onEnd }: VisitProps) {

  const [tab, setTab] = useState<TabId>("home");
  const [focusAnswer, setFocusAnswer] = useState("");
  const [focusRule, setFocusRule] = useState("");
  const [focusAgent, setFocusAgent] = useState<{ domainId: string; agentId: string } | null>(null);
  const [findingsPlace, setFindingsPlace] = useState<FindingsPlace | null>(null);
  const [focusBuild, setFocusBuild] = useState("");
  const [firstGoal, setFirstGoal] = useState("");
  const [buildRequests, setBuildRequests] = useState<Record<string, BuildRequest>>({});
  const [version, setVersion] = useState(0);
  const [needs, setNeeds] = useState<Needs>(noNeeds);
  const [needsLoaded, setNeedsLoaded] = useState(false);
  const [status, setStatus] = useState<Row | null>(null);
  const [rows, setRows] = useState<Row[]>([]);
  const [error, setError] = useState(lastError);
  const [notice, setNotice] = useState("");
  const [principal, setPrincipal] = useState<Principal | null>(null);
  const signedIn = useRef(false);
  signedIn.current = principal !== null;
  const lastStreamRefresh = useRef(0);
  const [streamReply, setStreamReply] = useState("");
  const [token, setToken] = useState("");
  const [ready, setReady] = useState(!first);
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
  const [patterns, setPatterns] = useState<Row[]>([]);
  const [patternAlerts, setPatternAlerts] = useState<Row[]>([]);
  const [patternDetail, setPatternDetail] = useState<Row | null>(null);
  const [patternLoading, setPatternLoading] = useState(false);
  const [query, setQuery] = useState("");
  const [selectedIndex, setSelectedIndex] = useState(0);
  const [shortcutsOpen, setShortcutsOpen] = useState(false);
  const [liveNote, setLiveNote] = useState("");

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

  async function refreshNeeds() {
    const loaded = await loadNeeds(ownerOrPolicy(principal?.authorities));
    setNeeds(loaded);
    setNeedsLoaded(true);
  }

  async function refresh(next = tab) {
    setError("");
    void refreshNeeds();
    try {
      setStatus((await getJSON("/api/status")) as Row);
      const loadedDomains = (await getJSON("/api/domains")) as DomainView[];
      setDomains(Array.isArray(loadedDomains) ? loadedDomains : []);
      if (plainPages.has(next)) {
        setRows([]);
        return;
      }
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
        setQuestions(asRows(await getJSON("/api/questions?limit=50")));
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
      if (next === "patterns") {
        setPatternLoading(true);
        try {
          setPatterns(asRows(await getJSON("/api/patterns")));
          setPatternAlerts(asRows(await getJSON("/api/pattern-alerts")));
        } finally {
          setPatternLoading(false);
        }
        setRows([]);
        return;
      }
      if (next === "actions") {
        setRows(asRows(await getJSON("/api/actions?limit=50")));
        return;
      }
      if (next === "identity" || next === "quorum" || next === "standing" || next === "drafts" || next === "memory" || next === "sso" || next === "domains") {
        setRows([]);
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
    if (first) {
      void loadSession();
    }
  }, []);

  /** Leaves nothing of this person's for whoever signs in next. */
  const forgetPerson = useCallback((problem = "") => {
    clearOffsets();
    onEnd(problem);
  }, [onEnd]);

  useEffect(() => {
    setUnauthorizedHandler(() => {
      if (signedIn.current) {
        forgetPerson();
      } else {
        // Nobody is on screen. A refused sign-in keeps its form and message.
        clearOffsets();
      }
    });
    return () => setUnauthorizedHandler(null);
  }, [forgetPerson]);

  useEffect(() => {
    if (principal) {
      void refresh(tab);
    }
  }, [tab, principal]);

  useEffect(() => {
    const applyRoute = () => {
      const route = parseRoute(window.location.pathname);
      if (route.kind === "proposal") {
        setTab("proposals");
        void openProposal(route.proposalId);
      } else if (route.kind === "answer") {
        setFocusAnswer(route.proposalId);
        setTab("needs-you");
      } else if (route.kind === "rule") {
        setFocusRule(route.ruleId);
        setTab("rules");
      } else if (route.kind === "agent") {
        setFocusAgent({ domainId: route.domainId, agentId: route.agentId });
        setTab("agents");
      } else if (route.kind === "findings") {
        setFindingsPlace(route.place);
        setTab("findings");
      } else if (route.kind === "build") {
        setFocusBuild(route.buildId);
        setTab("build");
      } else if (route.kind === "case") {
        setTab("cases");
        void (async () => {
          const detail = (await getJSON(`/api/cases/${route.caseId}`)) as Row;
          setCaseDetail(detail);
        })();
      } else if (route.kind === "lesson") {
        setTab("lessons");
        void inspectLesson(route.lessonId);
      } else if (route.kind === "pattern") {
        setTab("patterns");
        void (async () => {
          const detail = (await getJSON(`/api/patterns/${route.patternId}`)) as Row;
          setPatternDetail(detail);
        })();
      } else if (route.kind === "tab" && pages.some((item) => item === route.tab)) {
        setFocusAnswer("");
        setFocusRule("");
        setFocusAgent(null);
        setFindingsPlace(null);
        setTab(route.tab as TabId);
      } else if (route.kind === "home") {
        setTab("home");
      }
    };
    if (!principal) {
      return;
    }
    applyRoute();
    window.addEventListener("popstate", applyRoute);
    return () => window.removeEventListener("popstate", applyRoute);
  }, [principal]);

  useEffect(() => {
    if (!principal) {
      return;
    }
    return subscribeStream("/api/v1/streams/events", (events) => {
      setLiveNote(`${events.length} live event${events.length === 1 ? "" : "s"} received.`);
      const now = Date.now();
      if (now - lastStreamRefresh.current < 750) {
        return;
      }
      lastStreamRefresh.current = now;
      setVersion((current) => current + 1);
      void refresh(tab);
    });
  }, [principal, tab]);

  const visibleRows = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) {
      return rows;
    }
    return rows.filter((row) => JSON.stringify(row).toLowerCase().includes(needle));
  }, [rows, query]);

  useEffect(() => {
    function onKey(event: KeyboardEvent) {
      const target = event.target as HTMLElement | null;
      if (target && (target.tagName === "INPUT" || target.tagName === "TEXTAREA" || target.tagName === "SELECT" || target.isContentEditable)) {
        return;
      }
      if (event.key === "?" && !plainPages.has(tab)) {
        event.preventDefault();
        setShortcutsOpen(true);
        return;
      }
      if (tab !== "proposals" || visibleRows.length === 0) {
        return;
      }
      if (event.key === "j") {
        event.preventDefault();
        setSelectedIndex((current) => Math.min(visibleRows.length - 1, current + 1));
      } else if (event.key === "k") {
        event.preventDefault();
        setSelectedIndex((current) => Math.max(0, current - 1));
      } else if (event.key === "a") {
        event.preventDefault();
        void decide(visibleRows[selectedIndex], "accept");
      } else if (event.key === "r") {
        event.preventDefault();
        void decide(visibleRows[selectedIndex], "reject");
      } else if (event.key === "e") {
        event.preventDefault();
        const selected = document.querySelector<HTMLElement>('.queue-item[aria-current="true"]');
        const field = selected?.querySelector<HTMLInputElement>('input[aria-label="Corrected answer"], input[name="corrected"]')
          ?? document.querySelector<HTMLInputElement>('input[aria-label="Corrected answer"], input[name="corrected"]');
        field?.focus();
      } else if (event.key === "p") {
        event.preventDefault();
        setPinOnDecide(true);
        const selected = document.querySelector<HTMLElement>('.queue-item[aria-current="true"]');
        selected?.querySelector<HTMLInputElement>('input[type="checkbox"]')?.focus();
      }
    }
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [tab, visibleRows, selectedIndex]);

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
    let problem = "";
    try {
      await postJSON("/api/auth/logout", {});
    } catch (err) {
      problem = err instanceof Error ? err.message : String(err);
    }
    // The address can name a record, and the next person would open it.
    window.history.replaceState({}, "", "/");
    forgetPerson(problem);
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

  async function approveLesson(lesson: LessonView, force = false, overrideReason = "", acceptedCaseIds: string[] = []) {
    setError("");
    setNotice("");
    const id = String(lesson.id ?? "");
    try {
      const preview = lessonPreviews[id] ?? ((lessonDetails[id]?.activation_preview as ActivationPreview | null) ?? null);
      if (!preview) {
        setError("Check what this would change before approving. Nothing is accepted until each changed case is shown.");
        return;
      }
      const shown = (preview.changed_decisions ?? []).map((item) => String(item.case_id ?? "")).filter(Boolean);
      const listed = shown.length > 0 ? shown : (preview.changed_settled_decisions ?? []);
      const accepted = new Set(acceptedCaseIds);
      if (listed.some((caseId) => !accepted.has(caseId))) {
        setError("Accept each shown changed decision before activating. Nothing unseen is accepted.");
        return;
      }
      await postJSON("/api/lessons/activate", {
        lesson_id: id,
        consented_case_ids: listed.filter((caseId) => accepted.has(caseId)),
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


  const counts = (status?.counts ?? {}) as Row;
  const heading = tabs.find((item) => item.id === tab);
  const inMenu = menuForTab(tab) !== "advanced";
  const open = (next: TabId) => {
    setNotice("");
    navigateTo(next === "home" ? "/" : `/${next}`);
  };

  const startGoal = (goal: string) => {
    setFirstGoal(goal);
    open("start");
  };
  const followBuild = (build: SwarmBuildView, request: BuildRequest) => {
    setBuildRequests((all) => ({ ...all, [String(build.id)]: request }));
    navigateTo(buildPath(String(build.id)));
  };
  const canBuild = isOwner(principal?.authorities);

  return {
    tab,
    setTab,
    focusAnswer,
    focusRule,
    focusAgent,
    findingsPlace,
    focusBuild,
    firstGoal,
    buildRequests,
    version,
    needs,
    needsLoaded,
    status,
    rows,
    setRows,
    error,
    setError,
    notice,
    setNotice,
    principal,
    streamReply,
    setStreamReply,
    token,
    setToken,
    ready,
    proposalDetails,
    lessonDetails,
    lessonPreviews,
    domains,
    shadowRecords,
    shadowSummary,
    traces,
    groups,
    bulkPreview,
    sets,
    setDetail,
    pins,
    pinOnDecide,
    setPinOnDecide,
    evalRuns,
    triggers,
    triggerRuns,
    memoryEnabled,
    addons,
    addonPins,
    caseLineage,
    setCaseLineage,
    questions,
    conflicts,
    caseDetail,
    setCaseDetail,
    generatedSecret,
    setGeneratedSecret,
    proposalCursor,
    setProposalCursor,
    busy,
    bulkItemErrors,
    admitDomain,
    setAdmitDomain,
    admitItem,
    setAdmitItem,
    driftMetrics,
    circuitBreakers,
    notifications,
    gaps,
    patterns,
    patternAlerts,
    patternDetail,
    setPatternDetail,
    patternLoading,
    query,
    setQuery,
    selectedIndex,
    setSelectedIndex,
    shortcutsOpen,
    setShortcutsOpen,
    liveNote,
    visibleRows,
    counts,
    heading,
    inMenu,
    canBuild,
    refresh,
    refreshNeeds,
    signIn,
    signOut,
    open,
    startGoal,
    followBuild,
    openProposal,
    decide,
    decideFields,
    correct,
    leaveFeedback,
    previewBulk,
    decideBulk,
    openSet,
    decideSet,
    releasePin,
    inspectLesson,
    assessLesson,
    approveLesson,
    rejectLesson,
  };
}

export type AppController = ReturnType<typeof useAppController>;
