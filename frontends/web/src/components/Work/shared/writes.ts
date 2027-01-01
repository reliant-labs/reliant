// Copyright (c) 2026 Reliant Labs

/**
 * Tasks' writes. Each goes through `workServiceMutations` (which re-reads
 * every WorkService read on success) and reports its failure where the person
 * acted.
 *
 * ABORTED means someone else changed the task or goal since it was read. It is
 * never retried with their version behind the person's back: the reads are
 * refreshed, the person is told, and what they typed stays with them. A row
 * the re-read takes off the page hands both to the page (./notice).
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { userMessage } from "@reliantlabs/forge-web-runtime";
import { useQueryClient } from "@tanstack/react-query";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";

import { workServiceKeys, workServiceMutations } from "@/hooks/work-service-hooks_gen";

import { holdPlace } from "./focus";
import { useLeaveNotice } from "./notice";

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

/** For a write made from a row that the re-read after a refusal may remove. */
export interface WriteRow {
  /** Said at the top of the page when the row is gone. */
  gone: string;
  /** What was typed there, so it isn't lost with the row. */
  unsent?: string;
}


/** `ownFocus`: the caller says where focus goes after its writes. */
export function useWorkWrite({ ownFocus = false, draft }: { ownFocus?: boolean; draft?: WriteRow } = {}) {
  const client = useQueryClient();
  const mutations = useMemo(() => workServiceMutations(client), [client]);
  const [error, setError] = useState<string | null>(null);
  const [pending, setPending] = useState(0);
  const leave = useLeaveNotice();
  const mounted = useRef(true);
  // A refusal the row still owes the reader, should it leave the page.
  const owed = useRef<WriteRow | null>(null);
  const unsent = useRef<WriteRow | null>(null);
  const inFlight = useRef(0);
  useEffect(() => {
    unsent.current = draft?.unsent?.trim() ? { gone: draft.gone, unsent: draft.unsent } : null;
  }, [draft?.gone, draft?.unsent]);
  const handOver = useCallback(() => {
    // A successful answer can remove its own row before its promise resolves.
    if (inFlight.current) return;
    const notice = owed.current ?? unsent.current;
    if (notice) leave(notice.gone, unsent.current?.unsent ?? notice.unsent);
    owed.current = null;
    unsent.current = null;
  }, [leave]);
  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      handOver();
    };
  }, [handOver]);

  const run = useCallback(
    async <T>(write: (m: typeof mutations) => Promise<T>, row?: WriteRow): Promise<WriteResult<T>> => {
      setError(null);
      owed.current = null;
      const release = ownFocus ? undefined : holdPlace();
      setPending((n) => n + 1);
      inFlight.current += 1;
      try {
        const value = await write(mutations);
        unsent.current = null;
        return { ok: true, value };
      } catch (err) {
        const stale = isStale(err);
        // Their change, on screen before the person decides what to do next.
        const outOfDate = OUT_OF_DATE.includes(ConnectError.from(err).code);
        owed.current = (outOfDate && row) || null;
        if (outOfDate) await client.invalidateQueries({ queryKey: workServiceKeys.all });
        // Gone already (by this re-read, or an earlier one): the page says it.
        if (mounted.current) setError(writeErrorMessage(err));
        else handOver();
        return { ok: false, stale };
      } finally {
        inFlight.current -= 1;
        if (!mounted.current) handOver();
        setPending((n) => n - 1);
        release?.();
      }
    },
    [client, handOver, mutations, ownFocus],
  );

  const clearError = useCallback(() => {
    owed.current = null;
    setError(null);
  }, []);
  return { run, error, clearError, busy: pending > 0 };
}
