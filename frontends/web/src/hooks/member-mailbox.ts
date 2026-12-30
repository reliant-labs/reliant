// Copyright (c) 2025 Reliant Labs

/**
 * Keeps a chat member's own unread messages (queued, or never delivered) in
 * the transcript they are looking at; see store/memberMailbox.ts. It reads:
 *
 *   - when the chat's stream has caught up: the chat was opened or reloaded;
 *   - when that stream reconnects: a long outage is made up for with a snapshot,
 *     which carries neither the drains nor the signals missed meanwhile;
 *   - when the server says a mailbox of the chat changed (`agent_mailbox`): the
 *     run ended without reading a message, or the owner withdrew it;
 *   - when the run stops, for a server that does not say so yet.
 */

import { useEffect, useRef } from "react";

import { useIsChatRunning } from "../store/activityStore";
import { useIsChatSyncing } from "../store/chatStoreHooks";
import { useGlobalUpdatesStore } from "../store/globalUpdatesStore";
import { syncMemberMailbox } from "../store/memberMailbox";
import { subscribeToRefetch } from "../store/refetchStore";

export function useMemberMailbox(chatId: string | null | undefined, enabled: boolean): void {
  const syncing = useIsChatSyncing(chatId);
  const running = useIsChatRunning(chatId ?? "");
  const connected = useGlobalUpdatesStore((s) => s.subscribedChatId === chatId && s.chatConnectionStatus === "connected");
  const active = enabled && !!chatId;

  useEffect(() => {
    if (active && !syncing) void syncMemberMailbox(chatId!);
  }, [active, syncing, chatId]);

  // An open connects before it has caught up, and is read then.
  const wasConnected = useRef(connected);
  useEffect(() => {
    if (active && connected && !wasConnected.current && !syncing) void syncMemberMailbox(chatId!);
    wasConnected.current = connected;
  }, [active, connected, syncing, chatId]);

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
