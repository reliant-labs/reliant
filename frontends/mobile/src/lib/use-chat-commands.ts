import { useQueryClient } from "@tanstack/react-query";
import { useEffect, useRef, useState } from "react";
import { AccessibilityInfo, Alert, Platform } from "react-native";

import type { MenuItem } from "../components/action-menu";
import { useChatPlacement } from "../components/chat-placement";
import { ChatState, WorkflowState, type Chat } from "../gen/reliant/v1/chat_pb";
import { failure } from "./chat-failure";
import { chats } from "./chats";
import { runControl } from "./run-controls";

export type ChatNotice = {
  message: string;
  failed?: boolean;
  pending?: boolean;
  action?: { label: string; onPress: () => void };
};

/** Long enough to read and reach Undo; an archived chat can be restored later too. */
const NOTICE_SHOWN_FOR = 8000;

/** Whether archiving would stop an agent that is working or waiting. */
const stopsAgent = (chat: Chat) =>
  chat.workflowState === WorkflowState.PENDING || runControl(chat) === "stop";

/**
 * What the owner of a chat can do to it, from the list or from the chat itself.
 * As on web, archiving offers Undo, and only an archived chat can be deleted.
 */
export function useChatCommands({
  orgId,
  isOpen,
  place,
  leave,
  show,
}: {
  orgId?: string;
  /** Whether this chat is the one on screen now. */
  isOpen: (chatId: string) => boolean;
  /** What is on screen now, to tell whether the person has moved on. */
  place: () => string;
  /** Take a chat off screen. `gone` also forgets it, along with its unsent draft. */
  leave: (chatId: string, gone: boolean) => void;
  show: (chat: Chat) => void;
}) {
  const client = useQueryClient();
  const [notice, setNotice] = useState<ChatNotice>();
  // Timed here, not by the bar, which moves between the list and the chat.
  useEffect(() => {
    if (!notice) return;
    if (Platform.OS === "ios") AccessibilityInfo.announceForAccessibility(notice.message);
    // A failure waits to be read, and work in progress is replaced by its result.
    if (notice.failed || notice.pending) return;
    const timer = setTimeout(() => setNotice(undefined), NOTICE_SHOWN_FOR);
    return () => clearTimeout(timer);
  }, [notice]);
  // One change to a chat at a time: a second tap must not race the first.
  const busy = useRef(new Set<string>());

  function refresh(chatId: string) {
    for (const key of ["recent-chats", "archived-chats", "search-chats", "chat-inbox"])
      void client.invalidateQueries({ queryKey: [key] });
    void client.invalidateQueries({ queryKey: ["chat-detail", chatId] });
  }
  function patchRecent(change: (list: Chat[]) => Chat[]) {
    client.setQueriesData<{ chats: Chat[] }>(
      { queryKey: ["recent-chats"] },
      (data) => data && { ...data, chats: change(data.chats) },
    );
  }
  async function run(
    chatId: string,
    problem: string | ((error: unknown) => string),
    change: () => Promise<void>,
    /** Says a failure where the change was asked for, instead of in the notice bar. */
    report?: (message: string) => void,
  ) {
    if (busy.current.has(chatId)) {
      report?.("Another change to this chat is still being made. Try again in a moment.");
      return;
    }
    busy.current.add(chatId);
    try {
      await change();
    } catch (error) {
      const message = typeof problem === "string" ? failure(error, problem) : problem(error);
      if (report) report(message);
      else setNotice({ message, failed: true });
    } finally {
      busy.current.delete(chatId);
      refresh(chatId);
    }
  }

  const restore = (chat: Chat, reopen = false) =>
    run(chat.id, "Couldn’t restore the chat. Try again.", async () => {
      const from = place();
      await chats.updateChatState({ chatId: chat.id, state: ChatState.IDLE });
      const restored = { ...chat, state: ChatState.IDLE };
      const moved = place() !== from;
      if (reopen && !moved) show(restored);
      setNotice({
        message: "Chat restored",
        action: reopen && moved ? { label: "Open", onPress: () => show(restored) } : undefined,
      });
    });
  const archiveNow = (chat: Chat) =>
    run(chat.id, "Couldn’t archive the chat. Try again.", async () => {
      await chats.updateChatState({ chatId: chat.id, state: ChatState.ARCHIVED });
      const wasOpen = isOpen(chat.id);
      leave(chat.id, true);
      patchRecent((list) => list.filter(({ id }) => id !== chat.id));
      setNotice({
        message: "Chat archived",
        action: { label: "Undo", onPress: () => void restore(chat, wasOpen) },
      });
    });
  function archive(chat: Chat) {
    if (!stopsAgent(chat)) {
      void archiveNow(chat);
      return;
    }
    Alert.alert(
      "Stop the agent and archive?",
      "An agent is still at work in this chat. Archiving stops it, and restoring the chat won’t start it again.",
      [
        { text: "Cancel", style: "cancel" },
        { text: "Stop and archive", style: "destructive", onPress: () => void archiveNow(chat) },
      ],
    );
  }
  function remove(chat: Chat) {
    Alert.alert(
      `Delete “${chat.title || "Untitled chat"}” permanently?`,
      "The conversation is deleted for good. This can’t be undone. Some files and records connected to it can stay. Restore the chat instead to keep it.",
      [
        { text: "Cancel", style: "cancel" },
        {
          text: "Delete permanently",
          style: "destructive",
          onPress: () =>
            void run(chat.id, "Couldn’t delete the chat. Try again.", async () => {
              await chats.deleteChat({ chatId: chat.id });
              leave(chat.id, true);
              setNotice({ message: "Chat deleted" });
            }),
        },
      ],
    );
  }
  const markUnread = (chat: Chat) =>
    run(chat.id, "Couldn’t mark the chat unread. Try again.", async () => {
      // A chat on screen is marked read as soon as it is unread, so leave it first.
      leave(chat.id, false);
      await chats.markUnreadChat({ chatId: chat.id });
      patchRecent((list) =>
        list.map((item) => (item.id === chat.id ? { ...item, unread: true } : item)),
      );
      setNotice({ message: "Marked unread" });
    });
  const branchInPlace = (chatId: string, messageId: string) =>
    run(chatId, "Couldn’t branch this chat. Try again.", async () => {
      setNotice({ message: "Creating a branch…", pending: true });
      const { chat } = await chats.branchChat({ chatId, messageId });
      if (!chat) throw new Error("Branch unavailable");
      if (isOpen(chatId)) {
        show(chat);
        setNotice({ message: "You’re in a new branch. The original chat is unchanged." });
      } else {
        // The person moved on while it was being made.
        setNotice({
          message: "Branch created",
          action: { label: "Open", onPress: () => show(chat) },
        });
      }
    });

  const placement = useChatPlacement(
    { orgId, isOpen, show, run, notify: setNotice },
    branchInPlace,
  );

  /** The changes its owner can make to a chat as it is now. */
  function manageItems(chat: Chat): MenuItem[] {
    if (chat.state === ChatState.ARCHIVED)
      return [
        {
          label: "Restore chat",
          icon: "arrow.uturn.backward",
          onPress: () => void restore(chat),
        },
        { label: "Delete permanently", icon: "trash", danger: true, onPress: () => remove(chat) },
      ];
    return [
      ...(chat.unread
        ? []
        : [
            {
              label: "Mark unread",
              icon: "envelope.badge" as const,
              onPress: () => void markUnread(chat),
            },
          ]),
      ...placement.items(chat),
      { label: "Archive chat", icon: "archivebox", onPress: () => archive(chat) },
    ];
  }
  return {
    notice,
    dismissNotice: () => setNotice(undefined),
    manageItems,
    branch: placement.branch,
    /** The sheets these commands open. */
    sheets: placement.element,
  };
}
