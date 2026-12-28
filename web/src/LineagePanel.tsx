import type { LineageView } from "./types";

export function LineagePanel({
  lineage,
  onOpenCase,
}: {
  lineage?: LineageView | null;
  onOpenCase?: (id: string) => void;
}) {
  if (!lineage || (!lineage.edges?.length && !lineage.parent_case_id && !lineage.root_case_id)) {
    return null;
  }
  const nodes = lineage.nodes ?? [];
  return (
    <section aria-label="Case lineage">
      <h3>End-to-end lineage</h3>
      <p>
        Root case {lineage.root_case_id || "this case"}
        {typeof lineage.hop_depth === "number" ? ` · hop ${lineage.hop_depth}` : ""}
      </p>
      <ol className="lineage-list">
        {nodes.map((node) => (
          <li key={String(node.id)}>
            <button type="button" onClick={() => node.id && onOpenCase?.(String(node.id))}>
              {String(node.domain_id ?? "domain")} · {String(node.id)}
            </button>
            {node.condition ? ` — ${String(node.condition)}` : ""}
          </li>
        ))}
      </ol>
      {(lineage.edges ?? []).length > 0 && (
        <ul>
          {(lineage.edges ?? []).map((edge) => (
            <li key={String(edge.id)}>
              {edge.from_domain_id} → {edge.to_domain_id} via {edge.link_id}
              {edge.shadow ? " (practice)" : ""}
            </li>
          ))}
        </ul>
      )}
    </section>
  );
}
