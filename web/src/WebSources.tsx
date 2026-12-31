import type { Proposal } from "./types";

/**
 * The web pages an answer cites. Google asks for its search suggestions to be
 * shown with them. They are outside HTML, so they stay in a sandbox that runs
 * no scripts and opens links in a new tab.
 */
export function WebSources({ proposal }: { proposal: Proposal }) {
  const sources = (proposal.web_sources ?? []).filter((source) => /^https?:\/\//i.test(source.url));
  if (sources.length === 0) {
    return null;
  }
  return (
    <section>
      <h3>From the web</h3>
      <ul>
        {sources.map((source) => (
          <li key={source.id}>
            <a href={source.url} target="_blank" rel="noopener noreferrer">
              {source.title || source.url}
            </a>
            {(source.passages ?? []).map((passage) => (
              <p key={passage}>{passage}</p>
            ))}
          </li>
        ))}
      </ul>
      {(proposal.web_suggestions ?? []).map((html) => (
        <iframe
          key={html}
          title="Google search suggestions"
          sandbox="allow-popups allow-popups-to-escape-sandbox"
          srcDoc={`<base target="_blank">${html}`}
          style={{ border: 0, width: "100%", height: 64 }}
        />
      ))}
    </section>
  );
}
