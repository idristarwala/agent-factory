import { getJSON, postJSON } from "../api";
import { AddonsPanel } from "../AddonsPanel";
import { BulkReview } from "../BulkReview";
import { CheckDraftsPanel } from "../CheckDraftsPanel";
import { ConflictsPanel } from "../ConflictsPanel";
import { DomainsPanel } from "../DomainsPanel";
import { DriftPanel } from "../DriftPanel";
import { EvalPanel } from "../EvalPanel";
import { ForecastingPanel } from "../ForecastingPanel";
import type { AppController } from "../hooks/useAppController";
import { IdentityPanel } from "../IdentityPanel";
import { InvestigationsPanel } from "../InvestigationsPanel";
import { MemoryHygienePanel } from "../MemoryHygienePanel";
import { Menu } from "../Menu";
import { needsCount } from "../needs";
import { OIDCPanel } from "../OIDCPanel";
import { PatternReview } from "../PatternReview";
import { PinsPanel } from "../PinsPanel";
import { PracticePanel } from "../PracticePanel";
import { QuorumPanel } from "../QuorumPanel";
import { navigateTo, patternPath } from "../route";
import { SetReview } from "../SetReview";
import { ShortcutSheet } from "../ShortcutSheet";
import { StandingPermissionsPanel } from "../StandingPermissionsPanel";
import { TeamPanel } from "../TeamPanel";
import { TriagePanel } from "../TriagePanel";
import { TriggersPanel } from "../TriggersPanel";
import { WikiPanel } from "../WikiPanel";
import type { Principal, Row } from "../types";
import { ActionsView } from "./ActionsView";
import { CasesView } from "./CasesView";
import { LessonsView } from "./LessonsView";
import { ProposalsView } from "./ProposalsView";

export function AdvancedLayout({ app, principal }: { app: AppController; principal: Principal }) {
  const {
    tab,
    needs,
    heading,
    inMenu,
    notice,
    liveNote,
    error,
    query,
    setQuery,
    shortcutsOpen,
    setShortcutsOpen,
    groups,
    bulkPreview,
    previewBulk,
    decideBulk,
    bulkItemErrors,
    busy,
    sets,
    setDetail,
    openSet,
    decideSet,
    pins,
    releasePin,
    conflicts,
    refresh,
    shadowRecords,
    shadowSummary,
    domains,
    traces,
    evalRuns,
    addons,
    addonPins,
    patterns,
    patternAlerts,
    patternLoading,
    patternDetail,
    setPatternDetail,
    driftMetrics,
    circuitBreakers,
    notifications,
    gaps,
    triggers,
    triggerRuns,
    memoryEnabled,
    generatedSecret,
    setGeneratedSecret,
    signOut,
    open,
    setError,
    setNotice,
  } = app;

  return (
    <div className="shell">
      <Menu principal={principal} tab={tab} waiting={needsCount(needs)} onOpen={open} onSignOut={() => void signOut()} />
      <main className="page">
        <header className="page-heading">
          {!inMenu && (
            <button type="button" className="text-button back" aria-label="Back to Advanced" onClick={() => open("advanced")}>
              Advanced
            </button>
          )}
          <h1>{heading?.title}</h1>
        </header>
        {notice && <p role="status">{notice}</p>}
        {liveNote && <p className="status">{liveNote}</p>}
        {error && <p role="alert">{error}</p>}
        <div className="filter-bar">
          <label>
            Filter and search
            <input value={query} onChange={(event) => setQuery(event.target.value)} placeholder="Search cases, proposals, lessons" />
          </label>
          <button type="button" onClick={() => setShortcutsOpen(true)}>
            Keyboard shortcuts
          </button>
        </div>
        <ShortcutSheet open={shortcutsOpen} onClose={() => setShortcutsOpen(false)} />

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

        {tab === "proposals" && <ProposalsView app={app} />}

        {tab === "lessons" && <LessonsView app={app} />}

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

        {tab === "cases" && <CasesView app={app} />}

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

        {tab === "actions" && <ActionsView app={app} />}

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

        {tab === "triage" && <TriagePanel />}

        {tab === "patterns" && (
          <PatternReview
            patterns={patterns}
            alerts={patternAlerts}
            loading={patternLoading}
            error={error}
            canReview={Boolean(principal?.authorities?.some((role) => role === "owner" || role === "policy" || role === "expert"))}
            selected={patternDetail}
            onOpen={(id) => {
              navigateTo(patternPath(id));
              void (async () => {
                const detail = (await getJSON(`/api/patterns/${id}`)) as Row;
                setPatternDetail(detail);
              })();
            }}
            onReview={(id, action, reason, note) => {
              void (async () => {
                setError("");
                try {
                  const detail = (await postJSON(`/api/patterns/${id}/review`, { action, reason, note })) as Row;
                  setPatternDetail(detail);
                  setNotice(`Pattern ${action} recorded.`);
                  await refresh("patterns");
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                }
              })();
            }}
            onAck={(id) => {
              void (async () => {
                try {
                  await postJSON(`/api/pattern-alerts/${id}/ack`, {});
                  await refresh("patterns");
                } catch (err) {
                  setError(err instanceof Error ? err.message : String(err));
                }
              })();
            }}
          />
        )}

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

        {tab === "identity" && <IdentityPanel />}
        {tab === "quorum" && <QuorumPanel />}
        {tab === "standing" && <StandingPermissionsPanel domains={domains} />}
        {tab === "drafts" && <CheckDraftsPanel />}
        {tab === "investigations" && <InvestigationsPanel />}
        {tab === "forecasting" && <ForecastingPanel mode="forecasting" />}
        {tab === "backtests" && <ForecastingPanel mode="backtests" />}
        {tab === "memory" && <MemoryHygienePanel domains={domains} />}
        {tab === "wiki" && <WikiPanel domains={domains} />}
        {tab === "sso" && <OIDCPanel />}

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
      </main>
    </div>
  );
}
