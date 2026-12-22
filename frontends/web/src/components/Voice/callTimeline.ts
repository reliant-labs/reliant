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

type Row = Pick<Message, "role" | "displayStyle" | "contentBlocks" | "createdAt">;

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
 */
export function withoutCallPlumbing<T extends Row>(messages: T[]): T[] {
  if (!messages.some(isRelay)) return messages;
  let relaying = false;
  return messages.filter((m) => {
    if (m.displayStyle === DisplayStyle.TRANSCRIPT) return true;
    if (isRelay(m)) {
      relaying = true;
      return false;
    }
    if (m.role !== MessageRole.ASSISTANT) {
      // A typed message, a sub-agent's report: what follows answers that.
      relaying = false;
      return true;
    }
    return !relaying || !!m.contentBlocks?.some((b) => b.type === ContentBlockType.TOOL_CALL);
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
