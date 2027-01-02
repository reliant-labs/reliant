import { CHAT_SORT_OPTIONS, type ChatSortOption } from "@reliantlabs/app-core";
import * as SecureStore from "expo-secure-store";
import { useEffect, useState } from "react";
import { Platform } from "react-native";

import { sessionKey } from "./auth/session-store";
import { apiBaseUrl } from "./connect";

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

const writes = new Map<string, Promise<void>>();

async function load(key: string): Promise<SidebarView> {
  if (Platform.OS === "web") return DEFAULT_SIDEBAR_VIEW;
  // A read after a write must see its result, even when SecureStore is slow.
  await writes.get(key);
  try {
    return parseSidebarView(await SecureStore.getItemAsync(key));
  } catch {
    return DEFAULT_SIDEBAR_VIEW;
  }
}

function save(key: string, { show, sort, folded }: SidebarView) {
  if (Platform.OS === "web") return;
  // The archive is a place to look something up, not one to reopen the app in.
  const value = JSON.stringify({ show: show === "archived" ? "all" : show, sort, folded });
  const write = (writes.get(key) ?? Promise.resolve())
    .then(() =>
      SecureStore.setItemAsync(key, value, {
        keychainAccessible: SecureStore.WHEN_UNLOCKED_THIS_DEVICE_ONLY,
      }),
    )
    .catch(() => {});
  writes.set(key, write);
}

/** The chat list's view, kept per person and organization on this phone. */
export function useSidebarView(subject: string, orgId?: string) {
  const key = subject
    ? `sidebar-view.${sessionKey(JSON.stringify([apiBaseUrl, subject, orgId ?? ""]))}`
    : null;
  const [state, setState] = useState<{ key: string | null; view: SidebarView; changed?: true }>({
    key,
    view: DEFAULT_SIDEBAR_VIEW,
  });
  const view = state.key === key ? state.view : DEFAULT_SIDEBAR_VIEW;
  useEffect(() => {
    if (!key) return;
    let cancelled = false;
    void load(key).then((stored) => {
      if (cancelled) return;
      // A choice made before the read came back is the newer one.
      setState((current) =>
        current.key === key && current.changed ? current : { key, view: stored },
      );
    });
    return () => {
      cancelled = true;
    };
  }, [key]);
  const change = (patch: Partial<SidebarView>) => {
    const next = { ...view, ...patch };
    setState({ key, view: next, changed: true });
    if (key) save(key, next);
  };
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
