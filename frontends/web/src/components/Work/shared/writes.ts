// Copyright (c) 2026 Reliant Labs

/**
 * Tasks' writes. Each goes through `workServiceMutations` (which re-reads
 * every WorkService read on success) and reports its failure where the person
 * acted.
 *
 * ABORTED means someone else changed the task or goal since it was read. It is
 * never retried with their version behind the person's back: the reads are
 * refreshed, the person is told, and what they typed stays with them.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { userMessage } from "@reliantlabs/forge-web-runtime";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useMemo, useState } from "react";

import { workServiceKeys, workServiceMutations } from "@/hooks/work-service-hooks_gen";

export const isStale = (err: unknown) => ConnectError.from(err).code === Code.Aborted;

/** Refusals that mean the screen is behind the server. */
const OUT_OF_DATE: readonly Code[] = [Code.Aborted, Code.FailedPrecondition, Code.NotFound, Code.AlreadyExists];

export const STALE_MESSAGE = "Someone else changed this first, so yours was not saved. The latest version is shown now.";

export function writeErrorMessage(err: unknown): string {
  const error = ConnectError.from(err);
  if (error.code === Code.Aborted) return STALE_MESSAGE;
  // A refused rule (waiting, blocked, a lane that must stay) says which in the server's words.
  if (error.code === Code.FailedPrecondition || error.code === Code.InvalidArgument || error.code === Code.AlreadyExists) return error.rawMessage;
  if (error.code === Code.PermissionDenied) return "Only a signed-in person can do this.";
  return userMessage(err, "That was not saved. Try again.");
}

export type WriteResult<T> = { ok: true; value: T } | { ok: false; stale: boolean };

export function useWorkWrite() {
  const client = useQueryClient();
  const mutations = useMemo(() => workServiceMutations(client), [client]);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(0);

  const run = useCallback(
    async <T>(write: (m: typeof mutations) => Promise<T>): Promise<WriteResult<T>> => {
      setError(null);
      setPending((n) => n + 1);
      try {
        return { ok: true, value: await write(mutations) };
      } catch (err) {
        const stale = isStale(err);
        // Their change, on screen before the person decides what to do next.
        if (OUT_OF_DATE.includes(ConnectError.from(err).code)) await client.invalidateQueries({ queryKey: workServiceKeys.all });
        setError(writeErrorMessage(err));
        return { ok: false, stale };
      } finally {
        setPending((n) => n - 1);
      }
    },
    [client, mutations],
  );

  const clearError = useCallback(() => setError(null), []);
  return { run, error, clearError, busy: pending > 0 };
}
