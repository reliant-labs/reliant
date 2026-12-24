// Copyright (c) 2026 Reliant Labs

/**
 * How a call reads in the timeline: which stored messages are the call's own
 * plumbing, and where each call begins.
 */

import { ContentBlockType, DisplayStyle, MessageRole } from "../../gen/reliant/v1/chat_pb";
import type { Message } from "../../types/chat";
import { RELAY_PREFIX, VOICE_CHAT_BOOTSTRAP } from "./voiceChat";

/** Spoken turns further apart than this are two calls. */
const NEW_CALL_AFTER_MS = 10 * 60_000;

/** Calls that only pass something on to a sub-agent already running. */
const PASSED_ON = new Set(["spawn_send", "spawn_status", "spawn_stop"]);

type Row = Pick<Message, "role" | "displayStyle" | "contentBlocks" | "createdAt" | "thread" | "chatId">;

const text = (m: Row) => m.contentBlocks?.find((b) => b.type === ContentBlockType.TEXT)?.content ?? "";

/** What the voice agent sent into its chat for the person's request: they never wrote it. */
function isRelay(m: Row): boolean {
  if (m.role !== MessageRole.USER || m.displayStyle === DisplayStyle.TRANSCRIPT) return false;
  const t = text(m);
  return t === VOICE_CHAT_BOOTSTRAP || t.startsWith(RELAY_PREFIX);
}

/**
 * `messages` (oldest first) without the call's plumbing: the voice agent's
 * requests to the chat's agent, and that agent's one-line acknowledgements of
 * them, which the person hears instead. The tool calls stay (a sub-agent's
 * card), and so does everything a sub-agent reports. The same array when
 * there is nothing to leave out.
 *
 * `onScreen`: the call screen shows it. There the voice's messages to a
 * sub-agent and its questions about one go too: they would push the words out
 * of sight, and what becomes of them is said. A sub-agent it starts stays.
 *
 * Only the chat's own thread is read this way. Its HIDDEN rows (notes for the
 * model) go too: the live stream delivers them and a history read does not, so
 * one between a request and its acknowledgement must not end the exchange.
 */
export function withoutCallPlumbing<T extends Row>(messages: T[], onScreen = false): T[] {
  const first = messages.find(isRelay);
  if (!first) return messages;
  const main = first.thread || first.chatId;
  let relaying = false;
  let starting = false;
  return messages.filter((m) => {
    if (m.displayStyle === DisplayStyle.TRANSCRIPT || (m.thread && m.thread !== main)) return true;
    if (m.displayStyle === DisplayStyle.HIDDEN) return false;
    if (isRelay(m)) {
      relaying = true;
      starting = text(m) === VOICE_CHAT_BOOTSTRAP;
      return false;
    }
    if (m.role !== MessageRole.ASSISTANT) {
      // A typed message, a sub-agent's report: what follows answers that. A
      // notice while the call's chat starts (its machine waking) is neither.
      if (m.role === MessageRole.USER || !starting) relaying = false;
      return true;
    }
    starting = false;
    return !relaying || !!m.contentBlocks?.some((b) => b.type === ContentBlockType.TOOL_CALL && !(onScreen && PASSED_ON.has(b.toolName ?? "")));
  });
}

/** The ids of the spoken turns that begin a call (oldest first in). */
export function callStarts(messages: ReadonlyArray<Row & { id: string }>): Set<string> {
  const starts = new Set<string>();
  let last: number | null = null;
  for (const m of messages) {
    if (m.displayStyle !== DisplayStyle.TRANSCRIPT) continue;
    const at = Date.parse(m.createdAt);
    if (last === null || at - last > NEW_CALL_AFTER_MS) starts.add(m.id);
    last = at;
  }
  return starts;
}
