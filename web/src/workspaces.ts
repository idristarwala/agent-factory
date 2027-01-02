export type WorkspaceId = "review" | "learning" | "discovery" | "admin";

export type TabId =
  | "home"
  | "needs-you"
  | "advanced"
  | "rules"
  | "agents"
  | "findings"
  | "start"
  | "build"
  | "proposals"
  | "bulk"
  | "sets"
  | "pins"
  | "lessons"
  | "cases"
  | "conflicts"
  | "actions"
  | "practice"
  | "team"
  | "evaluate"
  | "triggers"
  | "addons"
  | "domains"
  | "drift"
  | "patterns"
  | "triage"
  | "identity"
  | "quorum"
  | "standing"
  | "drafts"
  | "memory"
  | "wiki"
  | "sso"
  | "investigations"
  | "forecasting"
  | "backtests";

export type Workspace = {
  id: WorkspaceId;
  label: string;
  tabs: { id: TabId; label: string; title: string }[];
  minRole: "clerk" | "expert" | "admin";
};

export const workspaces: Workspace[] = [
  {
    id: "review",
    label: "Answers and requests",
    minRole: "clerk",
    tabs: [
      { id: "proposals", label: "Review answers", title: "Check answers in detail" },
      { id: "bulk", label: "Bulk review", title: "Check many answers at once" },
      { id: "sets", label: "Sets", title: "Answers that belong together" },
      { id: "pins", label: "Pins", title: "Answers that must not change" },
      { id: "cases", label: "Cases", title: "All requests" },
      { id: "conflicts", label: "Conflicts", title: "Rules that disagree" },
      { id: "actions", label: "Actions", title: "Changes sent out" },
      { id: "triage", label: "Triage", title: "First sorting of requests" },
      { id: "practice", label: "Practice", title: "Practice mode" },
    ],
  },
  {
    id: "learning",
    label: "Rules and knowledge",
    minRole: "expert",
    tabs: [
      { id: "lessons", label: "Lessons", title: "Rules in detail" },
      { id: "patterns", label: "Patterns", title: "Patterns found" },
      { id: "drift", label: "Drift", title: "Quality warnings" },
      { id: "memory", label: "Memory", title: "What it remembers" },
      { id: "wiki", label: "Wiki", title: "Reference pages" },
      { id: "drafts", label: "Check drafts", title: "Suggested checks" },
    ],
  },
  {
    id: "discovery",
    label: "Quality and patterns",
    minRole: "expert",
    tabs: [
      { id: "investigations", label: "Investigations", title: "Investigations" },
      { id: "forecasting", label: "Forecasting", title: "Forecasts" },
      { id: "backtests", label: "Backtests", title: "Forecast tests" },
      { id: "evaluate", label: "Evaluate", title: "Test results" },
      { id: "team", label: "Specialists", title: "Agents in detail" },
      { id: "triggers", label: "Triggers", title: "Automatic starts" },
    ],
  },
  {
    id: "admin",
    label: "People and safety",
    minRole: "admin",
    tabs: [
      { id: "identity", label: "Identity", title: "People and access" },
      { id: "quorum", label: "Quorum", title: "Two-person approvals" },
      { id: "standing", label: "Standing", title: "What it may do alone" },
      { id: "domains", label: "Domains", title: "Goals" },
      { id: "addons", label: "Add-ons", title: "Add-ons" },
      { id: "sso", label: "SSO", title: "Company sign-in" },
    ],
  },
];

export const tabs = workspaces.flatMap((workspace) => workspace.tabs);

export const pages: TabId[] = ["home", "needs-you", "agents", "findings", "start", "rules", "advanced", ...tabs.map((tab) => tab.id)];

export type MenuId = "home" | "needs-you" | "agents" | "findings" | "rules" | "advanced";

const menu: { id: MenuId; label: string }[] = [
  { id: "home", label: "Home" },
  { id: "needs-you", label: "Needs you" },
  { id: "agents", label: "Agents" },
  { id: "findings", label: "Findings" },
  { id: "rules", label: "Rules" },
  { id: "advanced", label: "Advanced" },
];

/** The menu shows a screen only when the person's role can already open it. */
export function visibleMenu(role: string | undefined, authorities: string[] | undefined) {
  const open = new Set(visibleWorkspaces(role, authorities).flatMap((workspace) => workspace.tabs.map((tab) => tab.id)));
  return menu.filter((item) => (item.id !== "agents" || open.has("team")) && (item.id !== "findings" || open.has("investigations")));
}

export function menuForTab(tab: TabId): MenuId {
  if (tab === "start" || tab === "build") {
    return "home";
  }
  return menu.find((item) => item.id === tab)?.id ?? "advanced";
}

export function roleRank(role: string | undefined, authorities: string[] | undefined): number {
  const values = [role ?? "", ...(authorities ?? [])].map((item) => item.toLowerCase());
  if (values.some((item) => item === "owner" || item === "policy" || item === "admin")) {
    return 3;
  }
  if (values.some((item) => item === "expert")) {
    return 2;
  }
  return 1;
}

/** Building or improving agents defines a goal, which only an owner may do. */
export function isOwner(authorities: string[] | undefined): boolean {
  return (authorities ?? []).includes("owner");
}

/** The server lets only these authorities change modes and rules. An admin manages people and tokens instead. */
export function ownerOrPolicy(authorities: string[] | undefined): boolean {
  return (authorities ?? []).some((item) => item === "owner" || item === "policy");
}

export function visibleWorkspaces(role: string | undefined, authorities: string[] | undefined): Workspace[] {
  const rank = roleRank(role, authorities);
  return workspaces.filter((workspace) => {
    if (workspace.minRole === "admin") {
      return rank >= 3;
    }
    if (workspace.minRole === "expert") {
      return rank >= 2;
    }
    return rank >= 1;
  });
}
