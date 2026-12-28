import { useEffect, useMemo, useState } from "react";
import { getJSON, postJSON } from "./api";
import type { DomainView, MemoryView } from "./types";

const contradictionPairs: Array<[string, string]> = [
  ["always", "never"],
  ["accept", "reject"],
  ["complete", "incomplete"],
  ["allow", "forbid"],
];

function tokens(text: string): Set<string> {
  return new Set(
    text
      .toLowerCase()
      .split(/[^a-z0-9]+/)
      .filter((item) => item.length > 2),
  );
}

function contradicts(a: string, b: string): boolean {
  const left = a.toLowerCase();
  const right = b.toLowerCase();
  const overlap = [...tokens(left)].filter((tok) => tokens(right).has(tok)).length;
  if (overlap < 2) {
    return false;
  }
  return contradictionPairs.some(
    ([first, second]) => (left.includes(first) && right.includes(second)) || (left.includes(second) && right.includes(first)),
  );
}

export function MemoryHygienePanel({ domains }: { domains: DomainView[] }) {
  const [domainId, setDomainId] = useState(String(domains[0]?.id ?? ""));
  const [rows, setRows] = useState<MemoryView[]>([]);
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [reason, setReason] = useState("contradicts an active memory");

  async function refresh(nextDomain = domainId) {
    if (!nextDomain) {
      setRows([]);
      return;
    }
    setError("");
    try {
      const listed = (await getJSON(`/api/memories?domain_id=${encodeURIComponent(nextDomain)}`)) as MemoryView[];
      setRows(Array.isArray(listed) ? listed : []);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }

  useEffect(() => {
    if (!domainId && domains[0]?.id) {
      setDomainId(String(domains[0].id));
    }
  }, [domains, domainId]);

  useEffect(() => {
    void refresh(domainId);
  }, [domainId]);

  const contradictions = useMemo(() => {
    const pairs: Array<{ left: MemoryView; right: MemoryView }> = [];
    for (let i = 0; i < rows.length; i += 1) {
      for (let j = i + 1; j < rows.length; j += 1) {
        if (rows[i].quarantined || rows[j].quarantined || rows[i].archived || rows[j].archived) {
          continue;
        }
        if (contradicts(String(rows[i].body ?? ""), String(rows[j].body ?? ""))) {
          pairs.push({ left: rows[i], right: rows[j] });
        }
      }
    }
    return pairs;
  }, [rows]);

  return (
    <section aria-label="Memory hygiene">
      <h2>Memory hygiene</h2>
      <p>Promote trusted memories, quarantine harmful or contradictory entries, and run the steward curator.</p>
      {notice && <p role="status">{notice}</p>}
      {error && <p role="alert">{error}</p>}
      <label>
        Domain
        <select value={domainId} onChange={(event) => setDomainId(event.target.value)}>
          {domains.map((domain) => (
            <option key={String(domain.id)} value={String(domain.id)}>
              {domain.id}
            </option>
          ))}
        </select>
      </label>
      <div className="actions">
        <button
          type="button"
          onClick={() => {
            void (async () => {
              try {
                await postJSON(`/api/domains/${domainId}/memory-curator`, {});
                setNotice("Memory curator finished.");
                await refresh();
              } catch (err) {
                setError(err instanceof Error ? err.message : String(err));
              }
            })();
          }}
        >
          Run memory curator
        </button>
      </div>
      <article className="card">
        <h3>Contradiction resolution</h3>
        {contradictions.length === 0 && <p>No contradictory active memories are visible.</p>}
        {contradictions.map((pair) => (
          <p key={`${pair.left.id}-${pair.right.id}`}>
            {pair.left.id} contradicts {pair.right.id}. Quarantine the harmful side.
          </p>
        ))}
      </article>
      {rows.length === 0 && <p>No memories are stored for this domain.</p>}
      {rows.map((row) => (
        <article className="card" key={String(row.id)}>
          <h3>
            {row.kind} · {row.path}
          </h3>
          <p>{row.body}</p>
          <p>
            Trust {row.trust_tier || "unspecified"} · {row.quarantined ? "quarantined" : "active"}
            {row.archived ? " · archived" : ""}
          </p>
          <div className="actions">
            <button
              type="button"
              className="primary"
              onClick={() => {
                void (async () => {
                  try {
                    await postJSON(`/api/memories/${row.id}/promote`, {});
                    setNotice("Memory promoted.");
                    await refresh();
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Promote memory
            </button>
            <button
              type="button"
              className="danger"
              onClick={() => {
                void (async () => {
                  try {
                    await postJSON(`/api/memories/${row.id}/quarantine`, { reason });
                    setNotice("Memory quarantined.");
                    await refresh();
                  } catch (err) {
                    setError(err instanceof Error ? err.message : String(err));
                  }
                })();
              }}
            >
              Quarantine memory
            </button>
          </div>
        </article>
      ))}
      <label>
        Quarantine reason
        <input value={reason} onChange={(event) => setReason(event.target.value)} />
      </label>
    </section>
  );
}
