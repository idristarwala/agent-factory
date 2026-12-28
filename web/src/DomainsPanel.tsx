import { PipelineEditor } from "./PipelineEditor";
import type { DomainView } from "./types";

export function DomainsPanel({ domains }: { domains: DomainView[] }) {
  return (
    <section aria-label="Loaded domains">
      <h2>Domains</h2>
      <p>Loaded domain packs, including inheritance lineage when a pack uses extends.</p>
      <PipelineEditor domains={domains} />
      {domains.length === 0 && <p>No domains are loaded.</p>}
      {domains.map((domain) => {
        const id = String(domain.id ?? "");
        const chain = domain.provenance?.chain ?? [];
        const sections = domain.provenance?.skill_sections ?? [];
        return (
          <article className="card" key={id}>
            <h3>{id}</h3>
            <p>Goal: {String(domain.goal ?? "")}</p>
            <p>Execution mode: {String(domain.execution_mode || "live")}</p>
            {domain.extends && domain.extends.length > 0 && <p>Extends: {domain.extends.join(", ")}</p>}
            {chain.length === 0 ? (
              <p>This domain does not inherit another pack.</p>
            ) : (
              <>
                <h4>Inheritance lineage</h4>
                <ol>
                  {chain.map((layer, index) => (
                    <li key={`${layer.id ?? "layer"}-${index}`}>
                      {layer.id || "pack"}
                      {layer.ref ? ` from ${layer.ref}` : ""}
                      {layer.commit ? ` @ ${layer.commit}` : ""}
                      {layer.digest ? ` digest ${layer.digest.slice(0, 12)}` : ""}
                    </li>
                  ))}
                </ol>
              </>
            )}
            {sections.length > 0 && (
              <>
                <h4>Prompt provenance</h4>
                <ul>
                  {sections.map((section, index) => (
                    <li key={`${section.source ?? "skill"}-${index}`}>
                      {section.mode || "inherit"} from {section.ref || section.source || "local pack"}
                    </li>
                  ))}
                </ul>
              </>
            )}
          </article>
        );
      })}
    </section>
  );
}
