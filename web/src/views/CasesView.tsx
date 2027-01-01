import { getJSON, postJSON } from "../api";
import { CaseDetail } from "../CaseDetail";
import { caseConditionLabel } from "../format";
import type { AppController } from "../hooks/useAppController";
import { ImageGallery } from "../ImageGallery";
import { LineagePanel } from "../LineagePanel";
import { PreviewActionForm } from "../PreviewActionForm";
import { casePath, navigateTo } from "../route";
import type { ImageEvidence, LineageView, Row } from "../types";

export function CasesView({ app }: { app: AppController }) {
  const {
    admitDomain,
    setAdmitDomain,
    admitItem,
    setAdmitItem,
    domains,
    rows,
    visibleRows,
    caseLineage,
    setCaseLineage,
    streamReply,
    setStreamReply,
    caseDetail,
    setCaseDetail,
    questions,
    refresh,
    setError,
    setNotice,
    setTab,
  } = app;

  return (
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
      {visibleRows.map((row) => (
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
                navigateTo(casePath(id));
                const detail = (await getJSON(`/api/cases/${id}`)) as Row;
                const explain = (await getJSON(`/api/explain/${String(row.proposal_id ?? id)}`)) as { evidence?: Row[] };
                const evidence = Array.isArray(detail.evidence) ? (detail.evidence as Row[]) : (explain.evidence ?? []);
                setCaseDetail({ ...detail, evidence });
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
      {streamReply ? <p role="status">{streamReply}</p> : null}
      {caseDetail && String(caseDetail.condition ?? "") !== "waiting_for_person" && (
        <PreviewActionForm
          caseId={String(caseDetail.id ?? "")}
          onDone={(notice) => {
            setNotice(notice);
          }}
          onError={setError}
        />
      )}
      {caseDetail && (
        <CaseDetail
          detail={caseDetail}
          questions={questions}
          onAnswerQuestion={(id, choice) => {
            void (async () => {
              await postJSON(`/api/questions/${id}/answer`, { choice });
              setNotice("Clarification answered.");
            })();
          }}
          onClose={() => {
            setCaseDetail(null);
            navigateTo("/cases");
          }}
          onOpenCase={(caseId) => setNotice(`Opened lineage case ${caseId}`)}
          onTurn={(message) => {
            void (async () => {
              setError("");
              try {
                const caseId = String(caseDetail.id);
                const response = await fetch(`/api/cases/${caseId}/turns?stream=1`, {
                  method: "POST",
                  credentials: "include",
                  headers: { "Content-Type": "application/json", Accept: "text/event-stream" },
                  body: JSON.stringify({ message }),
                });
                if (!response.ok) {
                  throw new Error(`Turn failed (${response.status})`);
                }
                if (response.body) {
                  const reader = response.body.getReader();
                  const decoder = new TextDecoder();
                  let buffer = "";
                  let streamed = "";
                  while (true) {
                    const chunk = await reader.read();
                    if (chunk.done) {
                      break;
                    }
                    buffer += decoder.decode(chunk.value, { stream: true });
                    const parts = buffer.split("\n");
                    buffer = parts.pop() ?? "";
                    for (const line of parts) {
                      const trimmed = line.trim();
                      if (!trimmed.startsWith("data:")) {
                        continue;
                      }
                      const payload = trimmed.slice(5).trim();
                      if (!payload || payload === "[DONE]") {
                        continue;
                      }
                      try {
                        const event = JSON.parse(payload) as { token?: string; text?: string; delta?: string };
                        streamed += String(event.token ?? event.text ?? event.delta ?? "");
                      } catch {
                        streamed += payload;
                      }
                      setStreamReply(streamed);
                    }
                  }
                }
                setCaseDetail((await getJSON(`/api/cases/${caseId}`)) as Row);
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
  );
}
