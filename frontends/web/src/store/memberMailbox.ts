// Copyright (c) 2025 Reliant Labs

/**
 * A chat member's own messages that no agent has read, kept in step with the
 * server (control-plane docs/design/chat-collaboration.md §6.3).
 *
 * A member never sees the owner's queue strip, so their messages wait in the
 * transcript: pending while queued, "Not delivered" once nothing will read
 * them. The stream says when a queued message is delivered (the drain
 * announcement), but not after a reload, and not when the client was away for
 * it. ListQueuedAgentMessages answers both: for a member, their queued messages
 * and their undelivered ones.
 *
 * The rules that keep a message from vanishing:
 *   - Only a read that SUCCEEDED changes anything. An error, NOT_FOUND from an
 *     older server included, leaves the transcript as it is.
 *   - A read is applied only if no send or dismissal was under way at any time
 *     while it ran: it cannot say anything about those. It is read again after.
 *   - Only a message known to have been queued is dropped for not being listed.
 *     One saved straight to the transcript was never in the mailbox; its echo
 *     retires it.
 */

import type { Message } from "../api/client";
import { getChatFromCache } from "../hooks/chat-queries";
import { chatServiceQueries } from "../hooks/chat-service-hooks_gen";
import { hasMessagesCache, patchMessagesCache } from "../hooks/message-queries";
import {
  ContentBlockType,
  MessageRole,
  StreamingState,
  type ListQueuedAgentMessagesResponse,
  type QueuedAgentMessage,
} from "../gen/reliant/v1/chat_pb";
import { logger } from "../lib/logger";
import { idOfMemberSend, memberSendId, rowIdOfUndelivered, undeliveredSendId } from "../lib/pendingSends";
import { queryClient } from "../lib/query-client";
import type { ActiveThreadUpdate } from "../types/streaming";

// Local entries sort after the transcript, in the order they were sent: the
// undelivered first, then the queued, then a send in flight (999998).
const UNDELIVERED_SEQ = 999_100;
const QUEUED_SEQ = 999_300;

const MAX_REMEMBERED_ROWS = 256;

/** A set of `${chatId}/${rowId}` keys that forgets its oldest. */
class RecentRows {
  private readonly keys = new Set<string>();
  add(chatId: string, id: string): void {
    const key = `${chatId}/${id}`;
    this.keys.delete(key);
    this.keys.add(key);
    if (this.keys.size > MAX_REMEMBERED_ROWS) {
      const oldest = this.keys.values().next().value;
      if (oldest !== undefined) this.keys.delete(oldest);
    }
  }
  has(chatId: string, id: string): boolean {
    return this.keys.has(`${chatId}/${id}`);
  }
  clear(): void {
    this.keys.clear();
  }
}

// The queued rows drains delivered lately. A member's send can be drained
// before its response arrives (the drain runs at the run's next turn, which may
// beat the answer to the client), and before a read that still lists it does:
// an announcement that came first has already gone by.
const drainedRows = new RecentRows();
// The rows known to have been queued: answered so, or listed by a read.
const queuedRows = new RecentRows();

export function noteDrainedRow(chatId: string, id: string): void {
  drainedRows.add(chatId, id);
}

export function wasDrained(chatId: string, id: string): boolean {
  return drainedRows.has(chatId, id);
}

export function noteQueuedRow(chatId: string, id: string): void {
  queuedRows.add(chatId, id);
}

interface MailboxState {
  /** Sends and dismissals under way. */
  writes: number;
  /** Counts every write's start and end. */
  epoch: number;
  reading: boolean;
  /** Asked for again while reading. */
  again: boolean;
  /** Undelivered rows' threads, for sending one again. */
  threads: Map<string, string>;
}

const mailboxes = new Map<string, MailboxState>();

function mailboxOf(chatId: string): MailboxState {
  let state = mailboxes.get(chatId);
  if (!state) {
    state = { writes: 0, epoch: 0, reading: false, again: false, threads: new Map() };
    mailboxes.set(chatId, state);
  }
  return state;
}

/** Runs a write to the member's messages in chatId, holding off every read around it. */
export async function withMailboxWrite<T>(chatId: string, write: () => Promise<T>): Promise<T> {
  const state = mailboxOf(chatId);
  state.writes++;
  state.epoch++;
  try {
    return await write();
  } finally {
    state.writes--;
    state.epoch++;
    if (state.again && state.writes === 0) void syncMemberMailbox(chatId);
  }
}

/**
 * Where sending an undelivered message again takes it: back to the agent it was
 * for while that one still runs, else to the chat's main conversation (no
 * thread). `redirected` says that is not where it was sent first.
 */
export function routeOfResend(chatId: string, rowId: string, threads: ActiveThreadUpdate[]): { thread?: string; redirected: boolean } {
  const thread = mailboxes.get(chatId)?.threads.get(rowId);
  if (!thread || thread === mainThreadOf(chatId)) return { redirected: false };
  const runs = threads.some((t) => t.thread === thread && (t.status === "running" || t.status === "active"));
  return runs ? { thread, redirected: false } : { redirected: true };
}

function mainThreadOf(chatId: string): string {
  return getChatFromCache(chatId)?.workflowId || chatId;
}

function localMessage(chatId: string, id: string, row: QueuedAgentMessage, seq: number): Message {
  return {
    id,
    chatId,
    role: MessageRole.USER,
    contentBlocks: [{ id: "", index: 0, type: ContentBlockType.TEXT, content: row.body }],
    createdAt: row.createdAt,
    updatedAt: row.createdAt,
    streamingState: StreamingState.COMPLETE,
    seq: BigInt(seq),
    // Shown in the main view whichever thread it went to, like a send in flight.
    thread: "",
    sequenceNumber: 0n,
    attachments: [],
    ...(row.authorUserId ? { authorUserId: row.authorUserId } : {}),
    ...(row.authorName ? { authorName: row.authorName } : {}),
  } as unknown as Message;
}

/** The transcript with the member's unread messages as `answer` lists them. */
export function applyMemberMailbox(chatId: string, messages: Message[], answer: ListQueuedAgentMessagesResponse): Message[] {
  const queued = answer.messages.filter((row) => !drainedRows.has(chatId, row.id));
  const undelivered = answer.undelivered;
  const listed = new Set([...queued, ...undelivered].map((row) => row.id));
  const kept = messages.filter((m) => {
    if (rowIdOfUndelivered(m.id) !== null) return false; // rebuilt below, from the list
    const pending = idOfMemberSend(m.id);
    if (pending === null) return true;
    return !listed.has(pending) && !queuedRows.has(chatId, pending);
  });
  return [
    ...kept,
    ...undelivered.map((row, i) => localMessage(chatId, undeliveredSendId(row.id), row, UNDELIVERED_SEQ + i)),
    ...queued.map((row, i) => localMessage(chatId, memberSendId(row.id), row, QUEUED_SEQ + i)),
  ];
}

/**
 * Read the member's unread messages in chatId and show them. Safe to call for
 * every signal: one read runs at a time, and a call during it reads once more.
 */
export async function syncMemberMailbox(chatId: string): Promise<void> {
  const state = mailboxOf(chatId);
  state.again = true;
  if (state.reading || state.writes > 0) return;
  state.reading = true;
  try {
    while (state.again && state.writes === 0) {
      state.again = false;
      const epoch = state.epoch;
      const answer = await queryClient.fetchQuery({
        // The answer covers every thread of the chat; the request must name one.
        ...chatServiceQueries.listQueuedAgentMessages({ chatId, threadId: mainThreadOf(chatId) }),
        staleTime: 0,
      });
      if (state.epoch !== epoch) {
        state.again = true;
        continue;
      }
      // Signed out, or the chat was closed, while it ran: nothing to show it in,
      // and seeding the cache would mark the transcript as loaded.
      if (mailboxes.get(chatId) !== state || !hasMessagesCache(chatId)) return;
      for (const row of answer.messages) queuedRows.add(chatId, row.id);
      state.threads = new Map(answer.undelivered.map((row) => [row.id, row.threadId ?? ""]));
      patchMessagesCache(chatId, (messages) => applyMemberMailbox(chatId, messages, answer));
    }
  } catch (error) {
    // Nothing is known, so nothing changes; the next signal reads again.
    logger.debug("[memberMailbox] Could not read the member's queued messages", { chatId, error });
  } finally {
    state.reading = false;
  }
}

/** Forget everything (sign-out). */
export function resetMemberMailbox(): void {
  mailboxes.clear();
  drainedRows.clear();
  queuedRows.clear();
}
