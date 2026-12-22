// Copyright (c) 2026 Reliant Labs

/**
 * A call's turns as chat messages, so the timeline is the call screen.
 *
 * Each live turn is a TRANSCRIPT message whose id is the client_turn_id it is
 * saved under. The saved row (which has the same id and the same text)
 * therefore replaces the live one in place: same timeline row, no flicker, no
 * duplicate. Live rows carry a placeholder seq, after every stored message
 * and before a message the composer is still sending (message-order.ts).
 *
 * The part of a reply the person did not hear is not saved. It is kept here
 * (`unheard`, by id) for as long as the page lives, so a cut reply stays
 * struck through once its row is saved.
 */

import { create as createMessage } from "@bufbuild/protobuf";
import { create } from "zustand";
import { ContentBlockType, DisplayStyle, MessageRole, MessageSchema, StreamingState } from "../../gen/reliant/v1/chat_pb";
import type { Message } from "../../types/chat";
import type { VoiceState } from "./voiceSession";

/** Ends an agent turn the person cut off, as the server saves it (rpc_append_voice_transcript.go). */
export const CUT_MARK = " —";

const LIVE_SEQ_BASE = 990_000;
const LIVE_SEQ_END = 999_000;

interface LiveTranscript {
  chatId: string | null;
  rows: Message[];
  /** What the person did not hear of a cut reply, by message id. */
  unheard: Record<string, string>;
}

export const useLiveTranscript = create<LiveTranscript>(() => ({ chatId: null, rows: [], unheard: {} }));

/** A turn of a call on now that is not saved yet. */
export function isLiveTurn(message: Pick<Message, "seq" | "displayStyle">): boolean {
  const seq = Number(message.seq ?? 0);
  return message.displayStyle === DisplayStyle.TRANSCRIPT && seq >= LIVE_SEQ_BASE && seq < LIVE_SEQ_END;
}

type Spoken = Pick<VoiceState, "transcript" | "partial" | "partialKey" | "partialAt">;

/**
 * The call's turns as messages, reusing `previous` rows that did not change:
 * a timeline row re-renders only when its own text moves. The greeting and a
 * reply nobody heard any of are left out, as they are when saved.
 */
export function liveRows(voice: Spoken, chatId: string, previous: readonly Message[] = []): Message[] {
  const before = new Map(previous.map((m) => [m.id, m]));
  const rows: Message[] = [];
  let order = 0;
  const add = (key: string, at: number, role: MessageRole, text: string, open: boolean) => {
    if (!text) return;
    const seq = BigInt(LIVE_SEQ_BASE + order);
    const streamingState = open ? StreamingState.STREAMING : StreamingState.COMPLETE;
    const old = before.get(key);
    if (old && old.chatId === chatId && old.seq === seq && old.streamingState === streamingState && old.contentBlocks[0]?.content === text) {
      rows.push(old);
      return;
    }
    const createdAt = new Date(at).toISOString();
    rows.push(
      createMessage(MessageSchema, {
        id: key,
        chatId,
        seq,
        role,
        displayStyle: DisplayStyle.TRANSCRIPT,
        streamingState,
        contentBlocks: [{ id: `${key}-0`, index: 0, type: ContentBlockType.TEXT, content: text }],
        createdAt,
        updatedAt: createdAt,
      }),
    );
  };
  for (const e of voice.transcript) {
    order++;
    if (e.role === "user") add(e.key, e.at, MessageRole.USER, e.text.trim(), false);
    else if (e.kind === "greeting") continue;
    else if (e.open) add(e.key, e.at, MessageRole.ASSISTANT, e.text.slice(0, e.spokenChars).trim(), true);
    else if (e.cut && e.heardChars !== null) {
      const heard = e.text.slice(0, e.heardChars).trim();
      add(e.key, e.at, MessageRole.ASSISTANT, heard && `${heard}${CUT_MARK}`, false);
    } else {
      const text = e.text.trim();
      add(e.key, e.at, MessageRole.ASSISTANT, e.cut && text ? `${text}${CUT_MARK}` : text, false);
    }
  }
  order++;
  if (voice.partialKey) add(voice.partialKey, voice.partialAt, MessageRole.USER, voice.partial.trim(), true);
  return rows;
}

/** Shows the call's turns in its chat's timeline. */
export function publishLiveTranscript(voice: Spoken, chatId: string | null): void {
  useLiveTranscript.setState((s) => {
    const rows = chatId ? liveRows(voice, chatId, s.chatId === chatId ? s.rows : []) : [];
    let unheard = s.unheard;
    for (const e of voice.transcript) {
      if (e.role !== "agent" || e.open || !e.cut || e.heardChars === null) continue;
      const tail = e.text.slice(e.heardChars).trim();
      if (tail && unheard[e.key] !== tail) unheard = { ...unheard, [e.key]: tail };
    }
    const same = s.chatId === chatId && unheard === s.unheard && rows.length === s.rows.length && rows.every((r, i) => r === s.rows[i]);
    return same ? s : { chatId, rows, unheard };
  });
}

/** `messages` with the call's unsaved turns after them; the same array when there are none. */
export function withLiveTurns(messages: Message[], live: readonly Message[]): Message[] {
  if (live.length === 0) return messages;
  const saved = new Set(messages.map((m) => m.id));
  const unsaved = live.filter((m) => !saved.has(m.id));
  return unsaved.length === 0 ? messages : [...messages, ...unsaved];
}

const NO_ROWS: Message[] = [];

/** The unsaved turns of the call on in this chat. */
export function useLiveTurns(chatId: string | null | undefined): Message[] {
  return useLiveTranscript((s) => (chatId && s.chatId === chatId ? s.rows : NO_ROWS));
}
