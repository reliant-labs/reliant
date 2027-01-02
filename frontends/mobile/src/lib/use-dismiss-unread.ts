import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useSyncExternalStore } from "react";
import { AppState } from "react-native";

import type { Chat } from "../gen/reliant/v1/chat_pb";
import { chats } from "./chats";

function subscribeForeground(changed: () => void) {
  const listener = AppState.addEventListener("change", changed);
  return () => listener.remove();
}
const inForeground = () => AppState.currentState === "active";

/**
 * Marks a chat read once the person is looking at it, as web does when a chat
 * is open. It clears only the unread flag: a chat waiting on input or stopped
 * on an error still needs attention. A failed call says nothing, and the next
 * look at the chat asks again.
 *
 * `showing` is true while this owner's unread chat is on screen, uncovered,
 * with its messages loaded.
 */
export function useDismissUnread(chatId: string, showing: boolean) {
  const client = useQueryClient();
  const foreground = useSyncExternalStore(subscribeForeground, inForeground);
  const dismiss = showing && foreground;
  useEffect(() => {
    if (!dismiss) return;
    void chats
      .dismissChat({ chatId })
      .then(() => {
        const read = (chat: Chat) => (chat.id === chatId ? { ...chat, unread: false } : chat);
        client.setQueryData<Chat>(["chat-detail", chatId], (chat) => chat && read(chat));
        client.setQueriesData<{ chats: Chat[] }>(
          { queryKey: ["recent-chats"] },
          (data) => data && { ...data, chats: data.chats.map(read) },
        );
      })
      .catch(() => {});
  }, [dismiss, chatId, client]);
}
