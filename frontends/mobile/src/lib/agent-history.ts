import { MOBILE_CHAT_SEARCH_POLICY, titleMatches } from "@reliantlabs/app-core/chat-search";

import { ChatActivity, type Chat } from "../gen/reliant/v1/chat_pb";

export const activityLabel: Partial<Record<ChatActivity, string>> = {
  [ChatActivity.RUNNING]: "Running",
  [ChatActivity.AWAITING_INPUT]: "Needs your input",
  [ChatActivity.ERROR]: "Run failed",
  [ChatActivity.PAUSED]: "Paused",
  [ChatActivity.WAITING_FOR_DAEMON]: "Waiting for machine",
  [ChatActivity.QUEUED_FOR_MACHINE]: "Queued for machine",
  [ChatActivity.WAITING_FOR_USAGE_LIMIT]: "Waiting for usage limit",
};

type HistoryChat = Pick<Chat, "id" | "title" | "activity">;

export function chatRecency(value: string, now = new Date()) {
  if (!value) return "";
  const date = new Date(value);
  if (!Number.isFinite(date.getTime())) return "";
  if (date.toDateString() === now.toDateString()) {
    return date.toLocaleTimeString(undefined, { hour: "numeric", minute: "2-digit" });
  }
  const previous = new Date(now);
  previous.setDate(previous.getDate() - 1);
  if (date.toDateString() === previous.toDateString()) return "Yesterday";
  return date.toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    ...(date.getFullYear() !== now.getFullYear() ? { year: "numeric" } : {}),
  });
}

export function groupHistory<T extends HistoryChat>(chats: T[], search: string) {
  const term = search.trim();
  const sections: { key: string; title: string; data: T[] }[] = [
    { key: "attention", title: "Needs attention", data: [] },
    { key: "live", title: "In progress", data: [] },
    { key: "recent", title: "Recent", data: [] },
  ];
  for (const chat of term ? titleMatches(chats, term, MOBILE_CHAT_SEARCH_POLICY) : chats) {
    const bucket =
      chat.activity === ChatActivity.AWAITING_INPUT || chat.activity === ChatActivity.ERROR
        ? 0
        : chat.activity === ChatActivity.RUNNING ||
            chat.activity === ChatActivity.WAITING_FOR_DAEMON ||
            chat.activity === ChatActivity.QUEUED_FOR_MACHINE ||
            chat.activity === ChatActivity.WAITING_FOR_USAGE_LIMIT
          ? 1
          : 2;
    sections[bucket].data.push(chat);
  }
  return sections.filter((section) => section.data.length > 0);
}
