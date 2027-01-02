import { CHAT_SORT_OPTIONS, type ChatSortOption } from "@reliantlabs/app-core";

import { useRememberedView } from "./remembered-view";

export type ChatShow = "all" | "active" | "archived";

/** How the person left the chat list on this phone. */
export type SidebarView = {
  show: ChatShow;
  sort: ChatSortOption;
  /** Keys of the folded sections, latest last. */
  folded: readonly string[];
};

/** Web's default order. */
export const DEFAULT_SIDEBAR_VIEW: SidebarView = { show: "all", sort: "newest_first", folded: [] };

// SecureStore holds small values: about 2 KB, and a key here is under 50 bytes.
const MAX_FOLDED = 35;

export function parseSidebarView(raw: string | null): SidebarView {
  try {
    const value = JSON.parse(raw ?? "null") as Partial<Record<keyof SidebarView, unknown>> | null;
    if (!value || typeof value !== "object") return DEFAULT_SIDEBAR_VIEW;
    return {
      show: value.show === "active" ? "active" : "all",
      sort:
        CHAT_SORT_OPTIONS.find((option) => option.value === value.sort)?.value ??
        DEFAULT_SIDEBAR_VIEW.sort,
      folded: Array.isArray(value.folded)
        ? value.folded.filter((key): key is string => typeof key === "string")
        : [],
    };
  } catch {
    return DEFAULT_SIDEBAR_VIEW;
  }
}

// The archive is a place to look something up, not one to reopen the app in.
const stored = (view: SidebarView): SidebarView => ({
  ...view,
  show: view.show === "archived" ? "all" : view.show,
});

/** The chat list's view, kept per person and organization on this phone. */
export function useSidebarView(subject: string, orgId?: string) {
  const { view, change } = useRememberedView(
    "sidebar-view",
    subject,
    orgId,
    parseSidebarView,
    stored,
  );
  return {
    view,
    setShow: (show: ChatShow) => change({ show }),
    setSort: (sort: ChatSortOption) => change({ sort }),
    toggleFolded: (section: string) =>
      change({
        folded: view.folded.includes(section)
          ? view.folded.filter((item) => item !== section)
          : [...view.folded, section].slice(-MAX_FOLDED),
      }),
  };
}
