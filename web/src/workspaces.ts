export type WorkspaceId = "review" | "learning" | "discovery" | "admin";

export type TabId =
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
  tabs: { id: TabId; label: string }[];
  minRole: "clerk" | "expert" | "admin";
};

export const workspaces: Workspace[] = [
  {
    id: "review",
    label: "Review & Triage",
    minRole: "clerk",
    tabs: [
      { id: "proposals", label: "Review answers" },
      { id: "bulk", label: "Bulk review" },
      { id: "sets", label: "Sets" },
      { id: "pins", label: "Pins" },
      { id: "cases", label: "Cases" },
      { id: "conflicts", label: "Conflicts" },
      { id: "actions", label: "Actions" },
      { id: "triage", label: "Triage" },
      { id: "practice", label: "Practice" },
    ],
  },
  {
    id: "learning",
    label: "Learning & Patterns",
    minRole: "expert",
    tabs: [
      { id: "lessons", label: "Lessons" },
      { id: "patterns", label: "Patterns" },
      { id: "drift", label: "Drift" },
      { id: "memory", label: "Memory" },
      { id: "wiki", label: "Wiki" },
      { id: "drafts", label: "Check drafts" },
    ],
  },
  {
    id: "discovery",
    label: "Discovery & Forecasting",
    minRole: "expert",
    tabs: [
      { id: "investigations", label: "Investigations" },
      { id: "forecasting", label: "Forecasting" },
      { id: "backtests", label: "Backtests" },
      { id: "evaluate", label: "Evaluate" },
      { id: "team", label: "Specialists" },
      { id: "triggers", label: "Triggers" },
    ],
  },
  {
    id: "admin",
    label: "Admin & Security",
    minRole: "admin",
    tabs: [
      { id: "identity", label: "Identity" },
      { id: "quorum", label: "Quorum" },
      { id: "standing", label: "Standing" },
      { id: "domains", label: "Domains" },
      { id: "addons", label: "Add-ons" },
      { id: "sso", label: "SSO" },
    ],
  },
];

export const tabs = workspaces.flatMap((workspace) => workspace.tabs);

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

export function workspaceForTab(tab: string): WorkspaceId {
  for (const workspace of workspaces) {
    if (workspace.tabs.some((item) => item.id === tab)) {
      return workspace.id;
    }
  }
  return "review";
}
