import { asRows, getJSON, pageMeta } from "../api";
import type { AppController } from "../hooks/useAppController";
import { ReviewCard } from "../ReviewCard";
import { casePath, navigateTo, proposalPath } from "../route";

export function ProposalsView({ app }: { app: AppController }) {
  const {
    visibleRows,
    proposalCursor,
    setRows,
    setProposalCursor,
    selectedIndex,
    setSelectedIndex,
    proposalDetails,
    domains,
    busy,
    pinOnDecide,
    setPinOnDecide,
    openProposal,
    decide,
    correct,
    decideFields,
    leaveFeedback,
    releasePin,
    setTab,
    setNotice,
  } = app;

  return (
    <section aria-label="Proposed answers" className="workbench">
      <div className="workbench-list">
        {visibleRows.length === 0 && <p>No proposed answers are waiting.</p>}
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
        {visibleRows.map((row, index) => {
          const id = String(row.id ?? "");
          return (
            <div key={id} className="queue-item" aria-current={index === selectedIndex}>
              <ReviewCard
                proposal={row}
                detail={proposalDetails[id] ?? null}
                onOpen={() => {
                  setSelectedIndex(index);
                  navigateTo(proposalPath(String(row.domain_id ?? domains[0]?.id ?? "domain"), id));
                  void openProposal(id);
                }}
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
                  navigateTo(casePath(caseId));
                  setNotice(`Opened lineage case ${caseId}`);
                }}
              />
            </div>
          );
        })}
      </div>
      <div className="split-detail">
        <p>Select a proposal to review it in this pane. Deep links stay shareable.</p>
        {visibleRows[selectedIndex] && proposalDetails[String(visibleRows[selectedIndex].id ?? "")] && (
          <p>Open proposal {String(visibleRows[selectedIndex].id ?? "")}</p>
        )}
      </div>
    </section>
  );
}
