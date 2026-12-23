// Copyright (c) 2026 Reliant Labs

/**
 * A chat as the voice model is shown it: its title, what it is doing, and the
 * newest messages that fit. Tools appear by name only, never their results.
 * Hidden messages are left out. What another agent wrote is never presented
 * as the person's own words. Callers quote it as untrusted (untrusted.ts).
 */

import { AgentMessageKind, ChatActivity, ContentBlockType, DisplayStyle, MessageRole, type Chat, type Message } from "../../gen/reliant/v1/chat_pb";
import { clip } from "./untrusted";

const MAX_MESSAGE_CHARS = 700;

const ACTIVITY: Partial<Record<ChatActivity, string>> = {
  [ChatActivity.IDLE]: "done, nothing running",
  [ChatActivity.RUNNING]: "working",
  [ChatActivity.AWAITING_INPUT]: "waiting for the user",
  [ChatActivity.ERROR]: "failed",
  [ChatActivity.PAUSED]: "paused",
  [ChatActivity.WAITING_FOR_DAEMON]: "waiting for its machine",
};

/** What a chat is doing, in words. */
export const activityOf = (chat: Pick<Chat, "activity">) => ACTIVITY[chat.activity] ?? "waiting";

export const bySeq = (a: Pick<Message, "seq">, b: Pick<Message, "seq">) => (a.seq < b.seq ? -1 : a.seq > b.seq ? 1 : 0);

/** What textOf reads of a message, as the wire or the app's own store holds it. */
export interface WithText {
  contentBlocks: ReadonlyArray<{ type: ContentBlockType; content?: string }>;
}

/** A message's text blocks, joined. */
export function textOf(m: WithText): string {
  return m.contentBlocks
    .flatMap((b) => (b.type === ContentBlockType.TEXT && b.content ? [b.content] : []))
    .join(" ")
    .trim();
}

function speakerOf(m: Message): string {
  const kind = m.sender?.kind ?? AgentMessageKind.UNSPECIFIED;
  if (kind !== AgentMessageKind.UNSPECIFIED && kind !== AgentMessageKind.HUMAN_MESSAGE) return "Another agent";
  if (m.displayStyle === DisplayStyle.TRANSCRIPT) return m.role === MessageRole.USER ? "User, on a call" : "Voice agent, on a call";
  if (m.displayStyle === DisplayStyle.WARNING) return "Note";
  return m.role === MessageRole.USER ? "User" : m.role === MessageRole.ASSISTANT ? "Agent" : "Note";
}

function messageLine(m: Message): string | null {
  if (m.displayStyle === DisplayStyle.HIDDEN || m.role === MessageRole.TOOL) return null;
  const said = textOf(m);
  const ran = m.contentBlocks.flatMap((b) => (b.type === ContentBlockType.TOOL_CALL && b.toolName ? [b.toolName] : []));
  const parts = [said ? clip(said, MAX_MESSAGE_CHARS) : "", ran.length > 0 ? `[used ${[...new Set(ran)].join(", ")}]` : ""].filter(Boolean);
  return parts.length > 0 ? `${speakerOf(m)}: ${parts.join(" ")}` : null;
}

const EARLIER = "[Earlier messages are not shown.]";

/**
 * The chat in at most `max` characters, oldest line first; "" for a chat with
 * nothing to show. `hasMore`: there are messages before `messages`.
 */
export function chatView(chat: Pick<Chat, "title" | "activity"> | undefined, messages: readonly Message[], max: number, hasMore = false): string {
  const head = chat ? `"${clip(chat.title || "Untitled chat", 120)}" is ${activityOf(chat)}.\n` : "";
  const lines: string[] = [];
  let size = head.length + EARLIER.length + 1;
  let cut = hasMore;
  // The newest that fit: what a person asks about is where the chat is now.
  for (const line of [...messages].sort(bySeq).reverse().flatMap((m) => messageLine(m) ?? [])) {
    size += line.length + 1;
    if (size > max) {
      cut = true;
      break;
    }
    lines.unshift(line);
  }
  if (cut) lines.unshift(EARLIER);
  return `${head}${lines.join("\n")}`;
}
