import { FormEvent, useEffect, useState } from "react";
import { getJSON, postJSON } from "./api";
import type { DomainView } from "./types";

type Link = { domain_id: string; when?: string; max_hop_depth?: number };

export function PipelineEditor({ domains }: { domains: DomainView[] }) {
  const [domainId, setDomainId] = useState(String(domains[0]?.id ?? ""));
  const [links, setLinks] = useState<Link[]>([]);
  const [target, setTarget] = useState("");
  const [notice, setNotice] = useState("");
  const [error, setError] = useState("");

  useEffect(() => {
    if (!domainId && domains[0]?.id) {
      setDomainId(String(domains[0].id));
    }
  }, [domainId, domains]);

  useEffect(() => {
    if (!domainId) {
      return;
    }
    void (async () => {
      try {
        const payload = (await getJSON(`/api/domains/${domainId}/pipelines`)) as { pipeline_links?: Link[] };
        setLinks(Array.isArray(payload.pipeline_links) ? payload.pipeline_links : []);
      } catch (err) {
        setError(err instanceof Error ? err.message : String(err));
      }
    })();
  }, [domainId]);

  function addLink(event: FormEvent) {
    event.preventDefault();
    if (!target.trim()) {
      return;
    }
    setLinks((current) => [...current, { domain_id: target.trim(), when: "approved", max_hop_depth: 3 }]);
    setTarget("");
  }

  return (
    <section aria-label="Domain pipeline editor">
      <h2>Domain pipeline DAG</h2>
      <label>
        Domain
        <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
          {domains.map((domain) => (
            <option key={String(domain.id)} value={String(domain.id)}>
              {String(domain.id)}
            </option>
          ))}
        </select>
      </label>
      <ol className="pipeline-dag">
        <li>{domainId || "domain"}</li>
        {links.map((link, index) => (
          <li key={`${link.domain_id}-${index}`}>
            → {link.domain_id} ({link.when || "approved"})
            <button type="button" onClick={() => setLinks((current) => current.filter((_, i) => i !== index))}>
              Remove
            </button>
          </li>
        ))}
      </ol>
      <form onSubmit={addLink}>
        <label>
          Downstream domain
          <input value={target} onChange={(event) => setTarget(event.target.value)} />
        </label>
        <button type="submit">Add pipeline link</button>
      </form>
      <button
        type="button"
        className="primary"
        onClick={() => {
          void (async () => {
            setError("");
            try {
              await postJSON(`/api/domains/${domainId}/pipelines`, { pipeline_links: links });
              setNotice("Pipeline links saved.");
            } catch (err) {
              setError(err instanceof Error ? err.message : String(err));
            }
          })();
        }}
      >
        Save pipeline
      </button>
      {notice && <p className="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}
    </section>
  );
}
