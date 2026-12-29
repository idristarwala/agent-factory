import { useEffect, useState } from "react";
import { getJSON } from "./api";
import type { DomainView } from "./types";

type WikiPageRow = {
  id: string;
  domain_id: string;
  path: string;
  title: string;
  body: string;
  status?: string;
  lint_status?: string;
};

type WikiLintRow = {
  id: string;
  page_id: string;
  status: string;
  findings?: Array<{ kind?: string; claim?: string; reason?: string; detail?: string }>;
};

export function WikiPanel({ domains }: { domains: DomainView[] }) {
  const [domainId, setDomainId] = useState(String(domains[0]?.id ?? ""));
  const [pages, setPages] = useState<WikiPageRow[]>([]);
  const [lint, setLint] = useState<WikiLintRow[]>([]);
  const [error, setError] = useState("");

  useEffect(() => {
    if (!domainId && domains[0]?.id) {
      setDomainId(String(domains[0].id));
    }
  }, [domainId, domains]);

  useEffect(() => {
    let cancelled = false;
    async function refresh() {
      setError("");
      try {
        const query = domainId ? `?domain_id=${encodeURIComponent(domainId)}` : "";
        const listed = (await getJSON(`/api/wiki/pages${query}`)) as WikiPageRow[];
        const findings = (await getJSON(`/api/wiki/lint${query}`)) as WikiLintRow[];
        if (!cancelled) {
          setPages(Array.isArray(listed) ? listed : []);
          setLint(Array.isArray(findings) ? findings : []);
        }
      } catch (err) {
        if (!cancelled) {
          setError(err instanceof Error ? err.message : String(err));
        }
      }
    }
    void refresh();
    return () => {
      cancelled = true;
    };
  }, [domainId]);

  const flagged = lint.filter((row) => row.status === "flagged" || (row.findings && row.findings.length > 0));

  return (
    <section aria-labelledby="wiki-heading">
      <h2 id="wiki-heading">Wiki memory</h2>
      <p>Cited summary pages over immutable raw sources. Flagged claims stay visible to reviewers and mark answers unverified.</p>
      <label>
        Domain
        <select value={domainId} onChange={(event) => setDomainId(event.target.value)} aria-label="Filter wiki pages by domain">
          <option value="">All domains</option>
          {domains.map((domain) => (
            <option key={String(domain.id)} value={String(domain.id)}>
              {String(domain.id)}
            </option>
          ))}
        </select>
      </label>
      {error ? <p role="alert">{error}</p> : null}
      {pages.length === 0 ? <p>No wiki pages yet.</p> : null}
      <ul>
        {pages.map((page) => (
          <li key={page.id}>
            <strong>{page.title || page.path}</strong> · {page.status || "published"} · lint {page.lint_status || "unknown"}
            {page.lint_status === "flagged" || page.status === "flagged" ? <span> · unverified claims</span> : null}
            <pre>{page.body}</pre>
          </li>
        ))}
      </ul>
      <h3>Flagged claims</h3>
      {flagged.length === 0 ? <p>No flagged wiki claims.</p> : null}
      <ul aria-label="Flagged wiki claims">
        {flagged.flatMap((row) =>
          (row.findings ?? []).map((finding, index) => (
            <li key={`${row.id}-${index}`}>
              {finding.kind} {finding.claim}: {finding.reason} {finding.detail}
            </li>
          )),
        )}
      </ul>
    </section>
  );
}
