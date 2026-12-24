// Copyright (c) 2026 Reliant Labs

/**
 * The chats the phone's URL shows, for both of its lists (MobileChatList, and
 * the drawer's MobileNavChatList): the scope's projects' and, for a group, the
 * chats started on it, whatever their primary project. The desktop sidebar
 * reads a group's the same way (ChatShellNav).
 */

import { useMemo } from "react";

import { useChatListWithWorkspaces, useGroupChatList } from "@/hooks/chat-queries";
import { chatListFailed } from "@/lib/chatListRecovery";
import type { GroupSectionScope } from "@/lib/sidebarGroups";
import { chatScopeOf, groupSectionScopeOf, lensGroupOf } from "@/lib/urlState/shellScopeStore";

import { useMobileView } from "./mobileScope";

function unionById<T extends { id: string }>(first: readonly T[], also: readonly T[]): T[] {
  const ids = new Set(first.map((item) => item.id));
  return [...first, ...also.filter((item) => !ids.has(item.id))];
}

export function useMobileChats() {
  const { scope: shown, lens, ready } = useMobileView();
  const groupId = lensGroupOf(shown, lens);
  const scope = chatScopeOf(shown);
  const listRead = useChatListWithWorkspaces(scope);
  const groupRead = useGroupChatList(groupId);
  const list = listRead.data;
  const groupList = groupId ? groupRead.data : undefined;
  const chats = useMemo(() => unionById(list?.chats ?? [], groupList?.chats ?? []), [list?.chats, groupList?.chats]);
  const mainWorktrees = useMemo(
    () => unionById(list?.mainWorktrees ?? [], groupList?.mainWorktrees ?? []),
    [list?.mainWorktrees, groupList?.mainWorktrees],
  );
  const sections = useMemo((): GroupSectionScope => groupSectionScopeOf(shown, lens), [shown, lens]);
  return {
    /** The chat-list cache scope: one id, a multi-project key, or null for every project. */
    scope,
    /** Which project groups' chats the scope lists (lib/sidebarGroups). */
    sections,
    chats,
    mainWorktrees,
    pending: !ready || !list || (!!groupId && !groupList),
    failed: chatListFailed(listRead) || (!!groupId && chatListFailed(groupRead)),
    retrying: listRead.isFetching || (!!groupId && groupRead.isFetching),
    retry: () => {
      void listRead.refetch();
      if (groupId) void groupRead.refetch();
    },
  };
}
