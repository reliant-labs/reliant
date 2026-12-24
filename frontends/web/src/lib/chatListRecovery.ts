// Copyright (c) 2026 Reliant Labs

/**
 * A chat list the server could not answer is asked for again until it is.
 *
 * Nothing else brought one back: the two quick retries (lib/queryRetry.ts) end
 * within seconds, and after them a list waited for the person to press Retry
 * or to leave the window and return. So a list opened during a short outage
 * said it had failed for as long as the page stayed open.
 *
 * The rule is a `refetchInterval`. createAppQueryClient sets it for every key
 * under CHAT_LISTS_KEY, so a list with a hook of its own has it too.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import type { QueryState } from "@tanstack/react-query";

/** What every chat list's query key begins with (chatKeys.lists). */
export const CHAT_LISTS_KEY = ["chats", "list"] as const;

const FIRST_WAIT_MS = 15_000;
const LONGEST_WAIT_MS = 60_000;
/** Each wait is up to this much longer or shorter, so tabs do not ask in step. */
const SPREAD = 0.2;
/** The timer of a wait that ended while the page was hidden. */
const OVERDUE_MS = 1_000;

/**
 * Whether the server could not answer now, as opposed to refusing: it said it
 * is unavailable, or the request never reached it. fetch then rejects with a
 * TypeError, which the app's transport reports as `unavailable` (api/transport.ts,
 * normalizeInterceptor) and Connect alone as `unknown`. Either may be wrapped once
 * more on its way here, so an `unknown` is judged by its cause; one without such a
 * cause is the server's own. A timeout is not one: a read the server is too slow
 * for is not to be sent again on a timer.
 */
export function isUnavailable(error: unknown): boolean {
  if (!(error instanceof ConnectError)) return false;
  let cause: unknown = error;
  while (cause instanceof ConnectError && cause.code === Code.Unknown) cause = cause.cause;
  return cause instanceof TypeError || (cause instanceof ConnectError && cause.code === Code.Unavailable);
}

interface ListQuery {
  state: Pick<QueryState<unknown, unknown>, "fetchStatus" | "fetchFailureReason" | "errorUpdatedAt" | "errorUpdateCount">;
}

/**
 * The wait after each list's last failure, shared by its readers. Every
 * mounted reader has a timer of its own (pollRegistry.ts): theirs must end
 * together to be one request.
 */
const waits = new WeakMap<ListQuery, { failure: number; baseMs: number; ms: number }>();

function waitAfterFailure(query: ListQuery): number {
  const failure = query.state.errorUpdateCount;
  const last = waits.get(query);
  if (last?.failure === failure) return last.ms;
  const baseMs = last ? Math.min(last.baseMs * 2, LONGEST_WAIT_MS) : FIRST_WAIT_MS;
  const ms = Math.round(baseMs * (1 - SPREAD + 2 * SPREAD * Math.random()));
  waits.set(query, { failure, baseMs, ms });
  return ms;
}

/**
 * A list's `refetchInterval`: the time left until it is asked for again, or
 * false while it is answered, refused or being asked. React Query runs it only
 * for a mounted, enabled reader and skips a hidden page, and coming back to the
 * page reads a failed list at once.
 *
 * A live update written into a list that failed to refresh makes it look
 * answered: it clears `error`, and it restarts the timer. So this reads
 * `fetchFailureReason`, which only a real answer clears, and counts from the
 * failure.
 */
export function unavailableListInterval(query: ListQuery): number | false {
  const { fetchStatus, fetchFailureReason, errorUpdatedAt } = query.state;
  if (fetchStatus !== "idle") return false;
  if (!isUnavailable(fetchFailureReason)) {
    waits.delete(query);
    return false;
  }
  const left = errorUpdatedAt + waitAfterFailure(query) - Date.now();
  return left > 0 ? left : OVERDUE_MS;
}

/**
 * Whether a list has nothing to show because it could not be read. It stays
 * true while the list is asked for again; `isError` turns false then, and the
 * message would flash away on every attempt.
 */
export function chatListFailed(list: { data: unknown; errorUpdateCount: number }): boolean {
  return list.data === undefined && list.errorUpdateCount > 0;
}
