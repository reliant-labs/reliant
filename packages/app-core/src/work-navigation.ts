// Shared identity for the Work destinations supported by both clients. Paths are
// canonical, org-free web paths; each client remains responsible for routing.
export type WorkDestination = "inbox" | "runs";
export type WorkIcon = "inbox" | "history";

type WorkNavigationItem = {
  destination: WorkDestination;
  path: `/${string}`;
  label: string;
  icon: WorkIcon;
};

export const workNavigation = {
  inbox: { destination: "inbox", path: "/inbox", label: "Inbox", icon: "inbox" },
  runs: { destination: "runs", path: "/workflows/runs", label: "Runs", icon: "history" },
} as const satisfies Record<WorkDestination, WorkNavigationItem>;
