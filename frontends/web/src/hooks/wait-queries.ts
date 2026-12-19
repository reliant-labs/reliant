// Copyright (c) 2026 Reliant Labs

/**
 * A chat's waits (WaitService, on the generated hooks), kept live by the
 * chat stream's chat-scoped `waits` refetch: the server announces every
 * registration, check, resolution, delivery and cancel, so the read is never
 * polled.
 *
 * WaitService may not answer: a server from before it was served refuses
 * every call (Unimplemented), and any read can fail. That is never an error
 * on screen. `available` is false and every surface falls back to what the
 * transcript has (the wait_for call's input and result, lib/waits.ts), with
 * no Cancel, since a cancel would be refused the same way.
 *
 * Cancel is the generated `useCancelWait`: it refreshes every WaitService
 * read on success.
 */

import { useEffect, useMemo } from "react";
import { Code, ConnectError } from "@connectrpc/connect";

import { queryClient } from "@/lib/query-client";
import { shouldRetryQuery } from "@/lib/queryRetry";
import { waitFromProto, type WaitView } from "@/lib/waits";
import { subscribeToRefetch } from "@/store/refetchStore";

import { useListWaits, waitServiceKeys } from "./wait-service-hooks_gen";

/** Codes that mean "no waits served here", not a failure worth retrying. */
const UNSERVED: ReadonlySet<Code> = new Set([Code.Unimplemented, Code.NotFound, Code.PermissionDenied]);

export function retryUnlessUnserved(failureCount: number, error: unknown): boolean {
  if (error instanceof ConnectError && UNSERVED.has(error.code)) return false;
  return shouldRetryQuery(failureCount, error);
}

export interface ChatWaits {
  /** Every wait of the chat, newest first; empty until loaded or when unavailable. */
  waits: WaitView[];
  /** WaitService answered for this chat: its waits are authoritative and Cancel works. */
  available: boolean;
}

/** Every wait of the chat (all states), live. One read, shared by every surface. */
export function useChatWaits(chatId: string | undefined): ChatWaits {
  const query = useListWaits(
    { chatId: chatId ?? "", pageSize: 200 },
    // The stream says when it changes (below), so it is never stale by time.
    { enabled: !!chatId, retry: retryUnlessUnserved, staleTime: Infinity },
  );

  useEffect(() => {
    if (!chatId) return;
    return subscribeToRefetch("waits", (event) => {
      if (event.entityId && event.entityId !== chatId) return;
      void queryClient.invalidateQueries({ queryKey: waitServiceKeys.all });
    });
  }, [chatId]);

  const waits = useMemo(() => (query.data?.waits ?? []).map(waitFromProto), [query.data]);
  return { waits, available: query.isSuccess };
}

/** The waits still waiting, or decided and on their way into the chat. */
export function activeWaits(waits: readonly WaitView[]): WaitView[] {
  return waits.filter((w) => w.phase === "open" || w.phase === "delivering");
}
