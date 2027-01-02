import { MOBILE_SNAPSHOT_MESSAGES } from "@reliantlabs/app-core/chat-snapshot";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  compareMessagesWithinThread,
  foldToolResultMessage,
  mergeMessages,
  type ChatState,
  type ToolResultsByCallId,
} from "@reliantlabs/sdk/client";
import { useEffect, useMemo, useSyncExternalStore } from "react";

import { MessageRole, ToolBodyMode } from "../gen/reliant/v1/chat_pb";
import { chats, type openConversation } from "./chats";

type Message = ChatState["messages"][number];
type Session = Pick<ReturnType<typeof openConversation>, "chatId" | "getState" | "subscribe">;

const OLDER_PAGE = 100;

export type AgentThreadHistory = {
  /** `gone`: the server no longer has this thread for this person. */
  status: "loading" | "failed" | "ready" | "gone";
  messages: Message[];
  toolResults: ToolResultsByCallId;
  hasMore: boolean;
  loadingOlder: boolean;
  olderFailed: boolean;
  /** Messages may be missing: the read that follows a reconnect failed. */
  stale: boolean;
};

const EMPTY: AgentThreadHistory = {
  status: "loading",
  messages: [],
  toolResults: {},
  hasMore: false,
  loadingOlder: false,
  olderFailed: false,
  stale: false,
};

const inOrder = (messages: Message[]) => [...messages].sort(compareMessagesWithinThread);

/**
 * One sub-agent's messages. The chat's snapshot leaves them out, so they are
 * read here, from when the thread is opened, and joined with what the chat's
 * own stream brings. It never opens a stream of its own.
 */
export function createAgentThreadHistory(session: Session, threadId: string) {
  const { chatId } = session;
  const mine = (messages: readonly Message[]) =>
    messages.filter(
      (message) => message.thread === threadId && (!message.chatId || message.chatId === chatId),
    );
  const listeners = new Set<() => void>();
  let state = EMPTY;
  let oldest = 0n;
  let last = session.getState();
  let latest: AbortController | undefined;
  let older: AbortController | undefined;
  // What the stream brought during a read, which is newer than its answer.
  let arrived: Message[] = [];

  function set(next: Partial<AgentThreadHistory>) {
    const { messages } = next;
    if (messages) {
      const toolResults: ToolResultsByCallId = {};
      for (const message of messages)
        if (message.role === MessageRole.TOOL) foldToolResultMessage(message, toolResults);
      next = { ...next, toolResults };
    }
    state = { ...state, ...next };
    for (const listener of [...listeners]) listener();
  }
  // A replay can hold a message from above the gap still to be loaded. Shown
  // now, it would read as if nothing were missing.
  const inRange = (messages: Message[], hasMore: boolean) =>
    hasMore ? messages.filter(({ seq }) => !seq || seq >= oldest) : messages;
  const read = (signal: AbortSignal, page: { recent: number; beforeSeq?: bigint }) =>
    chats.listMessages({ chatId, threadId, toolBodies: ToolBodyMode.STUB, ...page }, { signal });

  async function readLatest() {
    latest?.abort();
    const request = (latest = new AbortController());
    const loaded = state.status === "ready";
    const newestHeld = state.messages.at(-1)?.seq ?? 0n;
    arrived = loaded ? [] : mine(last.messages);
    if (!loaded) set({ status: "loading" });
    try {
      const page = await read(request.signal, { recent: MOBILE_SNAPSHOT_MESSAGES });
      if (request.signal.aborted) return;
      // More than a page can arrive while the stream is away. What was held
      // then no longer meets what was read, so start again from the page.
      const joins = loaded && (!page.hasMore || page.oldestSeq <= newestHeld);
      if (!joins) {
        older?.abort();
        older = undefined;
        oldest = page.oldestSeq;
      }
      const hasMore = joins ? state.hasMore : page.hasMore;
      const held = mergeMessages(joins ? state.messages : [], mine(page.messages), false);
      set({
        status: "ready",
        stale: false,
        hasMore,
        messages: inOrder(mergeMessages(held, inRange(arrived, hasMore), false)),
        ...(joins ? {} : { loadingOlder: false, olderFailed: false }),
      });
    } catch (error) {
      if (request.signal.aborted) return;
      const { code } = ConnectError.from(error);
      if (code === Code.NotFound || code === Code.PermissionDenied)
        set({ ...EMPTY, status: "gone", messages: [] });
      else set(loaded ? { stale: true } : { status: "failed" });
    } finally {
      if (latest === request) latest = undefined;
    }
  }

  async function loadOlder() {
    if (older || state.status !== "ready" || !state.hasMore || oldest <= 0n) return;
    const request = (older = new AbortController());
    const beforeSeq = oldest;
    set({ loadingOlder: true, olderFailed: false });
    try {
      const page = await read(request.signal, { recent: OLDER_PAGE, beforeSeq });
      if (request.signal.aborted) return;
      // A page that does not reach further back ends paging, whatever it says.
      const moved = page.oldestSeq > 0n && page.oldestSeq < beforeSeq;
      if (moved) oldest = page.oldestSeq;
      const held = new Set(state.messages.map(({ id }) => id));
      set({
        loadingOlder: false,
        hasMore: page.hasMore && moved,
        messages: inOrder([
          ...mine(page.messages).filter(({ id }) => !held.has(id)),
          ...state.messages,
        ]),
      });
    } catch {
      if (!request.signal.aborted) set({ loadingOlder: false, olderFailed: true });
    } finally {
      if (older === request) older = undefined;
    }
  }

  function onStream() {
    const previous = last;
    last = session.getState();
    if (last.messages !== previous.messages) {
      const known = new Set(previous.messages);
      const added = mine(last.messages).filter((message) => !known.has(message));
      if (added.length) {
        if (latest) arrived.push(...added);
        if (state.status === "ready")
          set({
            messages: inOrder(mergeMessages(state.messages, inRange(added, state.hasMore), false)),
          });
      }
    }
    // A reconnect can answer with a snapshot, which says nothing about this thread.
    if (previous.syncPending && !last.syncPending && state.status !== "gone") void readLatest();
  }

  return {
    start() {
      last = session.getState();
      const unsubscribe = session.subscribe(onStream);
      void readLatest();
      return () => {
        unsubscribe();
        latest?.abort();
        older?.abort();
        latest = older = undefined;
      };
    },
    getState: () => state,
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => {
        listeners.delete(listener);
      };
    },
    retry: () => void readLatest(),
    loadOlder: () => void loadOlder(),
  };
}

export function useAgentThreadHistory(session: Session, threadId: string) {
  const history = useMemo(() => createAgentThreadHistory(session, threadId), [session, threadId]);
  const state = useSyncExternalStore(history.subscribe, history.getState);
  useEffect(() => history.start(), [history]);
  return { ...state, retry: history.retry, loadOlder: history.loadOlder };
}
