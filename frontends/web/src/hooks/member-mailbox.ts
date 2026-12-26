// Copyright (c) 2025 Reliant Labs

/**
 * Keeps a chat member's own unread messages (queued, or never delivered) in
 * the transcript they are looking at; see store/memberMailbox.ts. It reads:
 *
 *   - when the chat's stream has caught up: the chat was opened, reloaded or
 *     reconnected, and a drain may have been missed;
 *   - when the server says a mailbox of the chat changed (`agent_mailbox`): the
 *     run ended without reading a message, or the owner withdrew it;
 *   - when the run stops, for a server that does not say so yet.
 */

import { useEffect, useRef } from "react";

import { useIsChatRunning } from "../store/activityStore";
import { useIsChatSyncing } from "../store/chatStoreHooks";
import { syncMemberMailbox } from "../store/memberMailbox";
import { subscribeToRefetch } from "../store/refetchStore";

export function useMemberMailbox(chatId: string | null | undefined, enabled: boolean): void {
  const syncing = useIsChatSyncing(chatId);
  const running = useIsChatRunning(chatId ?? "");
  const active = enabled && !!chatId;

  useEffect(() => {
    if (active && !syncing) void syncMemberMailbox(chatId!);
  }, [active, syncing, chatId]);

  const wasRunning = useRef(running);
  useEffect(() => {
    if (active && wasRunning.current && !running) void syncMemberMailbox(chatId!);
    wasRunning.current = running;
  }, [active, running, chatId]);

  useEffect(() => {
    if (!active) return;
    return subscribeToRefetch("agent_mailbox", (event) => {
      if (event.entityId && event.entityId !== chatId) return;
      void syncMemberMailbox(chatId!);
    });
  }, [active, chatId]);
}
