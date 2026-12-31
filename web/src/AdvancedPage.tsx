import type { Principal } from "./types";
import { visibleMenu, visibleWorkspaces, type TabId } from "./workspaces";

/** Every specialist screen, under a plain name with its technical name below. */
export function AdvancedPage({ principal, onOpen }: { principal: Principal; onOpen: (tab: TabId) => void }) {
  const inMenu = new Set<string>(visibleMenu(principal.role, principal.authorities).map((item) => item.id));
  return (
    <div className="column">
      <header className="page-heading">
        <h1>Advanced</h1>
        <p>For the people who run the system.</p>
      </header>
      {visibleWorkspaces(principal.role, principal.authorities).map((workspace) => (
        <section key={workspace.id} aria-label={workspace.label}>
          <h2 className="list-label">{workspace.label}</h2>
          <ul className="list">
            {workspace.tabs
              .filter((item) => !inMenu.has(item.id))
              .map((item) => (
                <li key={item.id}>
                  <button type="button" className="row" onClick={() => onOpen(item.id)}>
                    <span className="row-text">
                      <span className="row-title">{item.title}</span>{" "}
                      {item.label !== item.title && <span className="row-detail">{item.label}</span>}
                    </span>
                    <span className="row-arrow" aria-hidden="true" />
                  </button>
                </li>
              ))}
          </ul>
        </section>
      ))}
    </div>
  );
}
