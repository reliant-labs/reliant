// Copyright (c) 2026 Reliant Labs

/**
 * How many chats wait on the person, per project and per project group,
 * across every project: the scope switcher's dots, so a list filtered to one
 * scope never hides that another needs you.
 *
 * A group chat counts toward its group, never its primary project (owner,
 * 2026-12-16: a group chat lives under its group); a chat of a group the
 * viewer does not see counts toward its project (lib/sidebarGroups
 * needsYouCounts). Read from the all-projects chat list the nav already
 * keeps (ChatShellNav reads it for general chats, and keeps it current) and
 * the live activity: never fetched here, so opening the switcher sends no
 * request, and with no list loaded there are no dots.
 */

import { useMemo } from "react";

import { ChatState } from "@/gen/reliant/v1/chat_pb";
import { needsYouCounts, type NeedsYouCounts } from "@/lib/sidebarGroups";
import { useActivityStore } from "@/store/activityStore";
import { chatNeedsAttention } from "@/store/chatNavigationStore";

import { useChatListWithWorkspaces } from "./chat-queries";
import { useProjectGroups } from "./project-group-queries";

export function useNeedsYouCounts(): NeedsYouCounts {
  const { data } = useChatListWithWorkspaces(null, { enabled: false });
  const activities = useActivityStore((state) => state.activities);
  const { groups } = useProjectGroups();
  return useMemo(
    () =>
      needsYouCounts(
        (data?.chats ?? []).filter((chat) => chat.state !== ChatState.ARCHIVED && !chat.generalChat),
        groups,
        (chat) => chatNeedsAttention(chat, activities),
      ),
    [data?.chats, groups, activities],
  );
}
