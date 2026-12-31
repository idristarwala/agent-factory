import type { Principal } from "./types";
import { menuForTab, visibleMenu, type MenuId, type TabId } from "./workspaces";

export function Menu({
  principal,
  tab,
  waiting,
  onOpen,
  onSignOut,
}: {
  principal: Principal;
  tab: TabId;
  waiting: number;
  onOpen: (id: MenuId) => void;
  onSignOut: () => void;
}) {
  const current = menuForTab(tab);
  return (
    <aside className="menu">
      <p className="brand">Agent Factory</p>
      <nav aria-label="Main">
        {visibleMenu(principal.role, principal.authorities).map((item) => (
          <button
            key={item.id}
            type="button"
            className={item.id === "advanced" ? "menu-item menu-last" : "menu-item"}
            aria-current={current === item.id ? "page" : undefined}
            onClick={() => onOpen(item.id)}
          >
            <span>{item.label}</span>{" "}
            {item.id === "needs-you" && waiting > 0 && <span className="menu-count">{waiting}</span>}
          </button>
        ))}
      </nav>
      <div className="menu-person">
        <span>{principal.name}</span>
        <button type="button" className="text-button" onClick={onSignOut}>
          Sign out
        </button>
      </div>
    </aside>
  );
}
