import {
  activeWorkspaceChats,
  isProjectHiddenFromSidebar,
} from "@reliantlabs/app-core/chat-visibility";
import {
  parseSidebarProjectSettings,
  SIDEBAR_PROJECTS_KEY,
  sidebarProjectPrefsFor,
} from "@reliantlabs/app-core/sidebar-project-prefs";
import { useQuery } from "@tanstack/react-query";
import { useMemo } from "react";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import type { WorktreeSummary } from "../gen/reliant/v1/worktree_pb";
import { settings } from "./chats";

/** The person's pinned and hidden projects, chosen on web. */
export function useSidebarProjectPrefs({ enabled, orgId }: { enabled: boolean; orgId?: string }) {
  const stored = useQuery({
    queryKey: ["sidebar-projects"],
    // False where settings cannot be read (the read-only preview).
    enabled,
    queryFn: ({ signal }) => settings.getSetting({ key: SIDEBAR_PROJECTS_KEY }, { signal }),
    refetchOnWindowFocus: true,
    refetchInterval: 60_000,
  });
  const value = stored.data?.setting?.value;
  return useMemo(
    () => sidebarProjectPrefsFor(parseSidebarProjectSettings(value), orgId),
    [value, orgId],
  );
}

/**
 * The chats the phone lists, by web's rules: none on a closed workspace, and,
 * across every project, none of a hidden project. Which projects are hidden is
 * the person's setting, made on web; until it is read, or if it cannot be,
 * every chat shows.
 */
export function useListedChats({
  chats,
  mainWorktrees,
  enabled,
  orgId,
  projectId,
  currentProjectId,
}: {
  chats: Chat[];
  mainWorktrees?: readonly WorktreeSummary[];
  enabled: boolean;
  orgId?: string;
  /** The project or group the list is narrowed to: its chats show even if a project is hidden. */
  projectId?: string;
  /** The project of the open chat: never hidden. */
  currentProjectId?: string;
}) {
  const prefs = useSidebarProjectPrefs({ enabled, orgId });
  return useMemo(() => {
    const active = activeWorkspaceChats(chats, mainWorktrees);
    if (projectId) return active;
    const listing = { ...prefs, currentProjectId };
    // As on web, a general chat has no project to hide, and a project group's
    // chat is its group's, not its primary project's.
    return active.filter(
      (chat) =>
        chat.generalChat ||
        !!chat.projectGroupId ||
        !isProjectHiddenFromSidebar(chat.projectId, listing),
    );
  }, [chats, mainWorktrees, prefs, projectId, currentProjectId]);
}
