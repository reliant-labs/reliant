/**
 * The pending mailbox of a thread.
 *
 * A queued message is not in the transcript — it sits in agent_messages until
 * the loop executor drains it at its next step boundary. The rows themselves
 * are not streamed, but every change to them is announced, so this reads the
 * mailbox on the announcement instead of polling for it:
 *
 *   - a row ARRIVING (the composer, spawn_send, a spawn's report, the
 *     reconciler) is announced by the server as a chat-scoped `agent_mailbox`
 *     refetch, and this re-reads the mailbox;
 *   - a row DRAINED by the agent is announced with its ids, and retired here
 *     directly (below);
 *   - a row the USER claims is forgotten locally (forget());
 *   - a thread going terminal is read once on the running→idle edge, so a
 *     queue the agent can no longer drain clears instead of lingering.
 *
 * A 2.5s poll used to do the first job, ~24 requests a minute for every chat
 * with a working agent, to find a new row perhaps once in that minute. What
 * remains is a slow fallback poll while the agent works, for an announcement
 * lost while the stream was down.
 *
 * Forgetting a message has to outlive the requests that predate it. A poll
 * already in flight when the user claims a row answers with a snapshot taken
 * BEFORE the claim, and writing that answer into the cache puts the row back —
 * now sitting in the strip next to the transcript entry it just became. So a
 * forgotten id is not merely filtered out of the current cache value; it is
 * remembered, and every response is filtered through those tombstones on the
 * way in. Ids are uuids and never reused, so a tombstone can only ever suppress
 * the row it was created for.
 *
 * A row leaves the mailbox two ways, and the poll is only ever the SECOND to
 * know about either:
 *
 *   - the USER claims it ("send now" / "forget"), handled by forget() below;
 *   - the AGENT drains it at a loop-step boundary, which is the ordinary path
 *     and the one the user sees most.
 *
 * Only the first used to be signalled. The drain published nothing, so a
 * message the agent took became a transcript message immediately while the
 * strip went on showing it until some later poll happened to omit it — the
 * same words on screen twice, for up to a poll interval. Polling faster
 * would only narrow that window; nothing about it would make the overlap
 * impossible.
 *
 * So the drain now announces itself (CHAT_UPDATE_TYPE_AGENT_MESSAGES_DRAINED,
 * written in the same transaction as the messages it produced), and this hook
 * tombstones the announced ids the moment that update arrives — in the same
 * React commit that renders the transcript entries, because the announcement
 * is republished synchronously after those messages are applied. The row is in
 * exactly one place at every instant.
 *
 * Both paths deliberately share ONE tombstone mechanism. They race the same
 * in-flight polls in the same way, and a second, subtly different suppression
 * scheme would be a second thing to get wrong.
 *
 * A row also ARRIVES from the composer's ordinary send. SendMessage to a chat
 * whose run is executing queues the message here instead of writing it to the
 * transcript, and answers queued=true with the row's id — an id the client
 * chose before sending (lib/pendingSends.ts). The send shows the message where
 * its run's activity says it will end up: in the strip from the start for a
 * run that is executing (a local row every read keeps until the server's row
 * is in one), otherwise as an optimistic transcript entry that a read already
 * seeing the row leaves out. The answer moves it, in one commit, if that was
 * wrong ("agentMailbox:queued" / "agentMailbox:drained"). Sent, queued, picked
 * up: the message is on screen exactly once in each.
 */

import { useCallback, useEffect, useMemo, useRef } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { create } from "@bufbuild/protobuf";
import type { QueuedAgentMessageView } from "./chat-model";
import {
  ListQueuedAgentMessagesResponseSchema,
  QueuedAgentMessageSchema,
  type ListQueuedAgentMessagesResponse,
  type QueuedAgentMessage,
} from "../gen/reliant/v1/chat_pb";
import { queryClient as appQueryClient } from "../lib/query-client";
import { chatServiceKeys, chatServiceQueries } from "./chat-service-hooks_gen";
// initEventBus, not getEventBus: this hook rides inside the composer, which
// plenty of tests mount without the app's Providers, and getEventBus THROWS
// when the bus has not been initialized. Making the composer unmountable
// outside Providers would be a steep price for a subscription. The initializer
// is idempotent — it returns the existing singleton when there is one and
// never replaces it — so the app still gets the bus Providers built.
import { initEventBus } from "../lib/events";
import { isPendingSend, withQueuedSendsInFlight } from "../lib/pendingSends";
import { subscribeToRefetch } from "../store/refetchStore";

/**
 * Safety net while the agent works — see the header. One timer per mailbox
 * however many readers mount (the strip and the composer both do): React Query
 * re-arms every observer's interval when the query fetches.
 */
export const QUEUE_FALLBACK_POLL_MS = 60_000;

/**
 * A write that can change a mailbox (SendAgentMessage, CancelQueuedAgentMessage,
 * InterruptThread) re-reads every mounted one. These writes are hand calls, not
 * the generated mutations, so each names the scope it affects; a generated
 * ChatService mutation would refetch every ChatService pull read instead.
 */
export function invalidateQueuedAgentMessages(qc: QueryClient = appQueryClient): Promise<void> {
  return qc.invalidateQueries({ queryKey: chatServiceKeys.queuedAgentMessage });
}

const EMPTY_QUEUE: QueuedAgentMessageView[] = [];

function toQueuedRow(message: QueuedAgentMessage): QueuedAgentMessageView {
  return {
    id: message.id,
    body: message.body,
    created_at: message.createdAt,
    sender_kind: message.senderKind,
    attachments: message.attachments,
    ...(message.authorUserId ? { author_user_id: message.authorUserId } : {}),
    ...(message.authorName ? { author_name: message.authorName } : {}),
  };
}

function fromQueuedRow(row: QueuedAgentMessageView): QueuedAgentMessage {
  return create(QueuedAgentMessageSchema, {
    id: row.id,
    body: row.body,
    createdAt: row.created_at,
    senderKind: row.sender_kind,
    attachments: row.attachments,
    authorUserId: row.author_user_id,
    authorName: row.author_name,
  });
}

/** The strip's rows. Hoisted, so React Query re-runs it only when the entry changes. */
function toQueuedRows(response: ListQueuedAgentMessagesResponse): QueuedAgentMessageView[] {
  return response.messages.map(toQueuedRow);
}

export interface UseQueuedAgentMessagesResult {
  messages: QueuedAgentMessageView[];
  refresh: () => Promise<void>;
  /**
   * Drop one entry for good: it is gone from the strip immediately, and no
   * response — however stale — can bring it back.
   */
  forget: (messageId: string) => void;
}

/**
 * @param isRunning gates the fallback poll. Pass the same signal the composer
 * uses for "the agent is busy" (useIsChatRunning) — an idle agent will never
 * drain the mailbox, so polling it is pure noise.
 */
export function useQueuedAgentMessages(
  chatId: string | undefined,
  threadId: string | undefined,
  isRunning: boolean,
): UseQueuedAgentMessagesResult {
  const queryClient = useQueryClient();
  // The generated read (entity scope `chatServiceKeys.queuedAgentMessage`).
  // Memoized so its key is a stable dependency: rebuilt fresh each render, it
  // would re-arm every effect and callback below on every render.
  const read = useMemo(
    () => chatServiceQueries.listQueuedAgentMessages({ chatId: chatId ?? "", threadId: threadId ?? "" }),
    [chatId, threadId],
  );
  const queryKey = read.queryKey;
  const enabled = !!chatId && !!threadId;

  // Forgotten ids, each stamped with the number of requests that had been
  // issued when it was forgotten. The stamp is what makes releasing a
  // tombstone safe: only a request issued AFTER the claim can testify that the
  // server no longer has the row, because only that request was answered from
  // post-claim state. An older request answering late says nothing, even if it
  // happens to omit the id.
  const tombstones = useRef(new Map<string, number>());
  const requestsIssued = useRef(0);

  // Tombstones belong to one thread's mailbox. Carrying them across a thread
  // switch would filter a different queue against ids it never had.
  useEffect(() => {
    tombstones.current = new Map();
    requestsIssued.current = 0;
  }, [chatId, threadId]);

  const { data } = useQuery({
    ...read,
    // The generated fetch, with each answer filtered on the way into the
    // cache (tombstones out, this client's in-flight queued sends in). The
    // entry keeps the response's shape, so it is typed as the generated key
    // says; `select` maps it to the strip's rows.
    queryFn: async (context) => {
      const issuedAt = ++requestsIssued.current;
      // A generated read always carries its fetch (never skipToken).
      if (typeof read.queryFn !== "function") throw new Error("ListQueuedAgentMessages has no fetch");
      const response = await read.queryFn(context);

      const present = new Set(response.messages.map((m) => m.id));
      // A tombstone is a patch over a lagging server, so it expires the moment
      // the server catches up — otherwise every message claimed in a long
      // session would be remembered until the chat closed.
      for (const [id, forgottenAt] of tombstones.current) {
        if (issuedAt > forgottenAt && !present.has(id)) {
          tombstones.current.delete(id);
        }
      }

      // A row that is one of this client's in-flight SendMessage calls is
      // already on screen as an optimistic transcript entry. SendAgentMessage
      // uses the same client-chosen ID for its optimistic queue row and server
      // row, so an in-flight mailbox read can reconcile exactly by ID.
      const kept = response.messages.filter(
        (m) => !tombstones.current.has(m.id) && !isPendingSend(m.id),
      );
      // withQueuedSendsInFlight appends the local rows the read lacks after
      // the ones it was given.
      const local = withQueuedSendsInFlight(kept.map(toQueuedRow), chatId!, threadId!)
        .slice(kept.length)
        .map(fromQueuedRow);
      return { ...response, messages: [...kept, ...local] };
    },
    select: toQueuedRows,
    enabled,
    refetchInterval: isRunning ? QUEUE_FALLBACK_POLL_MS : false,
    // A backgrounded tab has no one reading the strip, and the queue is only
    // actionable while the user is looking at it.
    refetchIntervalInBackground: false,
    staleTime: 0,
  });

  // When the agent stops, whatever it drained on the way out is still sitting
  // in our cache. Read once more so the strip reflects the real mailbox rather
  // than the last snapshot taken mid-run.
  const wasRunning = useRef(isRunning);
  useEffect(() => {
    if (wasRunning.current && !isRunning && enabled) {
      void queryClient.invalidateQueries({ queryKey });
    }
    wasRunning.current = isRunning;
  }, [isRunning, enabled, queryKey, queryClient]);

  // The one way a row leaves this hook's cache, shared by the user-claim and
  // agent-drain paths so both get the same staleness protection.
  const forgetIds = useCallback(
    (messageIds: string[]) => {
      if (messageIds.length === 0) return;
      const dropped = new Set(messageIds);
      for (const id of dropped) {
        tombstones.current.set(id, requestsIssued.current);
      }
      queryClient.setQueryData(queryKey, (prev) =>
        prev ? { ...prev, messages: prev.messages.filter((m) => !dropped.has(m.id)) } : prev,
      );
    },
    [queryClient, queryKey],
  );

  const forget = useCallback(
    (messageId: string) => forgetIds([messageId]),
    [forgetIds],
  );

  // The agent drained rows into the transcript. Retire them now rather than
  // waiting for a poll to notice — that wait is what showed a message in the
  // strip and the transcript at the same time.
  useEffect(() => {
    if (!enabled) return;
    return initEventBus().on("agentMailbox:drained", (payload) => {
      // A drain announcement is addressed to one thread's mailbox. Applying
      // another thread's ids here would tombstone rows this queue never had,
      // and tombstones are only released by a response that omits the id —
      // so a stray id would linger in the set indefinitely.
      if (payload.chatId !== chatId || payload.thread !== threadId) return;
      forgetIds(payload.messageIds);
    });
  }, [chatId, threadId, enabled, forgetIds]);

  // The composer is sending a withdrawn message again under its own id. Its
  // tombstone was made for the first attempt; the new one is a different
  // question, so the id is let back in before the row is announced.
  useEffect(() => {
    if (!enabled) return;
    return initEventBus().on("agentMailbox:resend", (payload) => {
      if (payload.chatId !== chatId || payload.thread !== threadId) return;
      tombstones.current.delete(payload.messageId);
    });
  }, [chatId, threadId, enabled]);

  // The composer's send was queued rather than saved: take the row now, in the
  // same commit that drops its optimistic transcript entry, instead of on the
  // next read. A tombstoned id is one the agent already drained — the response
  // can lose that race — and it is in the transcript, so it is not re-added.
  useEffect(() => {
    if (!enabled) return;
    return initEventBus().on("agentMailbox:queued", (payload) => {
      if (payload.chatId !== chatId || payload.thread !== threadId) return;
      if (tombstones.current.has(payload.message.id)) return;
      queryClient.setQueryData(queryKey, (prev) => {
        const response = prev ?? create(ListQueuedAgentMessagesResponseSchema, {});
        if (response.messages.some((m) => m.id === payload.message.id)) return response;
        return { ...response, messages: [...response.messages, fromQueuedRow(payload.message)] };
      });
    });
  }, [chatId, threadId, enabled, queryClient, queryKey]);

  // A row arrived in this chat's mailboxes. The announcement is chat-scoped
  // (the server does not say which thread), so every observed thread of the
  // chat re-reads; in practice that is the one thread on screen.
  useEffect(() => {
    if (!enabled) return;
    return subscribeToRefetch("agent_mailbox", (event) => {
      if (event.entityId && event.entityId !== chatId) return;
      void queryClient.invalidateQueries({ queryKey });
    });
  }, [chatId, enabled, queryKey, queryClient]);

  const refresh = useCallback(async () => {
    if (!enabled) return;
    await queryClient.invalidateQueries({ queryKey });
  }, [queryClient, enabled, queryKey]);

  return { messages: data ?? EMPTY_QUEUE, refresh, forget };
}
