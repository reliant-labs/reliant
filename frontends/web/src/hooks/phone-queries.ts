// Copyright (c) 2026 Reliant Labs

/**
 * The phone chats: every chat a call began, whatever its project. One more
 * chat list (chatKeys.list), so a new title, a deletion and a chat that was
 * just made reach it the way they reach the others.
 */

import { useMemo } from "react";
import { useQuery } from "@tanstack/react-query";

import { ChatState, type ChatActivity } from "../gen/reliant/v1/chat_pb";
import { PHONE_CHAT_SCOPE } from "../lib/chatProjectFilter";
import { orgQueryEnabled, useOrgScope, withOrgFailure } from "../lib/orgScope";
import { chatNeedsAttention } from "../store/chatNavigationStore";
import { useActivityStore } from "../store/activityStore";
import * as chatActions from "./chat-actions";
import { chatKeys, type ChatListEnvelope } from "./chat-queries";

export interface PhoneChatsEnvelope extends ChatListEnvelope {
  /** Whether the server tells phone chats apart; an older one does not. */
  known: boolean;
  /** Whether these are all of them, rather than the most recent ones. */
  complete: boolean;
}

/** `fresh`: read again on mount, however new the list is (the page, after a call). */
export function usePhoneChats({ fresh = false }: { fresh?: boolean } = {}) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      {
        queryKey: chatKeys.list(PHONE_CHAT_SCOPE, org.orgId),
        queryFn: async ({ signal }: { signal: AbortSignal }): Promise<PhoneChatsEnvelope> => {
          const list = await chatActions.listPhoneChats({ signal, orgId: org.orgId });
          // The other lists leave these chats out, so their activity comes with this one.
          useActivityStore.getState().applyListActivities(
            new Map(list.chats.map((c) => [c.id, (c.activity ?? 0) as ChatActivity])),
            list.lastUserUpdateSequence,
            new Map(list.chats.filter((c) => c.workingThreads > 0).map((c) => [c.id, c.workingThreads])),
          );
          return { ...list, mainWorktrees: [] };
        },
        enabled: orgQueryEnabled(org),
        refetchOnMount: fresh ? ("always" as const) : true,
      },
      org,
    ),
  );
}

/** How many phone chats wait on the person. */
export function usePhoneNeedsYou(): number {
  const { data } = usePhoneChats();
  const activities = useActivityStore((s) => s.activities);
  return useMemo(
    () => (data?.chats ?? []).filter((c) => c.state !== ChatState.ARCHIVED && chatNeedsAttention(c, activities)).length,
    [data?.chats, activities],
  );
}
