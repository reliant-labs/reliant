// Copyright (c) 2025 Reliant Labs

/**
 * The step-up gate: run a write, and if the environment refuses it for want
 * of a step-up (a secret write in a protected environment; a database
 * restore or discard in any, with `purpose` DATABASE_RESTORE), hold it while
 * the user proves who they are, then run it again.
 *
 * The transitions live in services/forge/stepUp.ts (pure, tested there);
 * this hook is the wiring — the two RPCs (on the generated SecretStoreService
 * calls of the QueryClient it runs on, so a TransportScope's gate reaches its
 * transport), the held write, and a clock.
 *
 * ── THE HELD WRITE ──────────────────────────────────────────────────────────
 *
 * `run(write)` returns a promise that settles with the write's EVENTUAL
 * outcome: the first attempt's, when it was not refused; the retry's, when
 * the user confirmed; a StepUpCancelledError when they closed the dialog. So
 * a caller handles one promise and never needs to know a dialog happened —
 * the set-secret form's own CAS and error handling apply to the retry exactly
 * as they did to the first attempt.
 *
 * The write is a closure, so a set-secret value is held for as long as the
 * dialog is open. It is already held that long by the form that typed it, and
 * the ref is cleared the moment the dialog settles either way.
 *
 * ── WHICH ENVIRONMENT ───────────────────────────────────────────────────────
 *
 * The hook's `environmentId` is the default. A page whose writes go to more
 * than one environment (a set of apps' environment, hooks/appSet.tsx: each
 * secret is one member env's) names the one per call — `run(write, id)`,
 * `unlock(id)` — and the dialog steps up on exactly that one: the env the
 * write it holds is addressed to. A set's synthetic id is never one: with no
 * real id there is nothing to step up on, and the refusal stands.
 */

import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";

import type { StepUpPurpose } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { isMergedEnvId } from "@/hooks/appSet";
import { secretStoreServiceMutations } from "@/hooks/controlplane/secret-store-service-hooks_gen";
import {
  sendFailureOf,
  stepUpChallengeOf,
  stepUpGrantOf,
  verifyFailureOf,
} from "@/services/forge/secretStore";
import {
  STEP_UP_CLOSED,
  canSend,
  canSubmit,
  isStepUpRequired,
  stepUpReducer,
  type StepUpState,
} from "@/services/forge/stepUp";

/** The rejection of a held write whose dialog the user closed. Not a failure to report. */
export class StepUpCancelledError extends Error {
  constructor() {
    super("The change was not confirmed, so it was not saved.");
    this.name = "StepUpCancelledError";
  }
}

export function isStepUpCancelled(err: unknown): boolean {
  return err instanceof StepUpCancelledError;
}

/** A clock that ticks once a second while `active`, for countdowns. */
export function useNow(active: boolean, clock: () => number = Date.now): number {
  const [now, setNow] = useState(clock);
  useEffect(() => {
    if (!active) return;
    setNow(clock());
    const id = window.setInterval(() => setNow(clock()), 1000);
    return () => window.clearInterval(id);
  }, [active, clock]);
  return now;
}

export interface StepUpGate {
  /**
   * What the step-up confirms (SecretStoreService's StepUpPurpose): the
   * dialog says what the code is for. Unset is SECRETS, as on the wire.
   */
  purpose?: StepUpPurpose;
  state: StepUpState;
  /** True while the dialog should be on screen. */
  isOpen: boolean;
  /** True when a refused write is waiting on this dialog. */
  hasPendingWrite: boolean;
  /** The grant this dialog obtained (epoch ms), or null. The listing's own value may be later. */
  grantUntil: number | null;
  /** The environment the dialog steps up on (the held write's), or null when there is none. */
  environmentId: string | null;
  /** The ticking clock the dialog's countdowns read. */
  now: number;
  /** Run `write`, stepping up on `environmentId` (the hook's by default) when it is refused for want of one. */
  run<T>(write: () => Promise<T>, environmentId?: string | null): Promise<T>;
  /** Step up ahead of any write — for a run of changes, or for `forge env secret set`. */
  unlock(environmentId?: string | null): void;
  send(): void;
  submit(code: string): void;
  cancel(): void;
}

interface HeldWrite {
  write: () => Promise<unknown>;
  resolve: (value: unknown) => void;
  reject: (reason: unknown) => void;
}

export function useStepUpGate(
  environmentId: string | null,
  options: {
    /** A step-up was confirmed, for this environment. */
    onGranted?: (environmentId: string) => void;
    clock?: () => number;
    /**
     * Sent with BeginStepUp and CompleteStepUp. Unset sends none, which the
     * server reads as SECRETS (a protected environment only), exactly as
     * every client before the field: DATABASE_RESTORE is asked for in any
     * environment.
     */
    purpose?: StepUpPurpose;
  } = {}
): StepUpGate {
  const { onGranted, clock = Date.now, purpose } = options;
  const queryClient = useQueryClient();
  const writes = useMemo(() => secretStoreServiceMutations(queryClient), [queryClient]);
  const [state, dispatch] = useReducer(stepUpReducer, STEP_UP_CLOSED);
  const [grantUntil, setGrantUntil] = useState<number | null>(null);
  const held = useRef<HeldWrite | null>(null);
  // Bumped on every close, so an RPC answering after the dialog closed (or
  // after a newer request) is ignored rather than resurrecting it.
  const generation = useRef(0);
  const stateRef = useRef(state);
  useEffect(() => {
    stateRef.current = state;
  }, [state]);
  const [hasPendingWrite, setHasPendingWrite] = useState(false);
  // The environment this dialog steps up on: the held write's, or the
  // unlocked one's; the hook's own when neither named one.
  const [bound, setBound] = useState<string | null>(null);
  const boundRef = useRef<string | null>(null);
  const bind = useCallback(
    (id: string | null) => {
      boundRef.current = id;
      setBound(id);
    },
    []
  );
  const envOf = useCallback(
    (given: string | null | undefined) => {
      // Only a string names one: a handler passed straight to onClick gets an event.
      const id = typeof given === "string" ? given : environmentId;
      // A set's synthetic environment id (hooks/appSet.tsx) is never stepped up on.
      return id && !isMergedEnvId(id) ? id : null;
    },
    [environmentId]
  );
  const current = useCallback(() => boundRef.current ?? envOf(null), [envOf]);

  const isOpen = state.phase !== "closed";
  const now = useNow(isOpen, clock);

  // The code's expiry is a transition too, driven by the clock.
  useEffect(() => {
    if (state.phase === "entering") dispatch({ type: "tick", at: now });
  }, [now, state.phase]);

  // Settle a held write when the component goes away, so no caller awaits forever.
  useEffect(
    () => () => {
      held.current?.reject(new StepUpCancelledError());
      held.current = null;
    },
    []
  );

  const run = useCallback(
    async <T,>(write: () => Promise<T>, given?: string | null): Promise<T> => {
      try {
        return await write();
      } catch (err) {
        const id = envOf(given);
        if (!isStepUpRequired(err) || !id) throw err;
        return new Promise<T>((resolve, reject) => {
          // A second refused write supersedes the first: the dialog confirms
          // one change at a time, and the newest is the one on screen.
          held.current?.reject(new StepUpCancelledError());
          held.current = { write, resolve: resolve as (value: unknown) => void, reject };
          if (id !== boundRef.current) generation.current += 1;
          bind(id);
          setHasPendingWrite(true);
          dispatch({ type: "open" });
        });
      }
    },
    [envOf, bind]
  );

  const unlock = useCallback(
    (given?: string | null) => {
      const id = envOf(given);
      if (!id) return;
      bind(id);
      dispatch({ type: "open" });
    },
    [envOf, bind]
  );

  const send = useCallback(() => {
    const environmentId = current();
    if (!environmentId || !canSend(stateRef.current, clock())) return;
    const gen = generation.current;
    dispatch({ type: "send" });
    // Neither step-up call refreshes a read itself: a grant refreshes the
    // listing through `onGranted`, the caller's.
    writes.beginStepUp(purpose ? { environmentId, purpose } : { environmentId }, { invalidate: false }).then(stepUpChallengeOf).then(
      (challenge) => {
        if (gen !== generation.current) return;
        const expiresAt = challenge.expiresAt ? Date.parse(challenge.expiresAt) : NaN;
        dispatch({
          type: "sent",
          sentTo: challenge.sentTo,
          expiresAt: Number.isFinite(expiresAt) ? expiresAt : null,
          at: clock(),
        });
      },
      (err) => {
        if (gen !== generation.current) return;
        dispatch({ type: "send-failed", failure: sendFailureOf(err), at: clock() });
      }
    );
  }, [writes, current, clock, purpose]);

  const submit = useCallback(
    (code: string) => {
      const environmentId = current();
      if (!environmentId || !canSubmit(stateRef.current, code)) return;
      const gen = generation.current;
      dispatch({ type: "submit" });
      writes.completeStepUp(purpose ? { environmentId, code, purpose } : { environmentId, code }, { invalidate: false }).then(stepUpGrantOf).then(
        (grant) => {
          if (gen !== generation.current) return;
          const until = grant.validUntil ? Date.parse(grant.validUntil) : NaN;
          setGrantUntil(Number.isFinite(until) ? until : null);
          onGranted?.(environmentId);
          const pending = held.current;
          held.current = null;
          dispatch({ type: "verified", validUntil: Number.isFinite(until) ? until : null, retry: !!pending });
          if (pending) {
            // The retry's outcome belongs to its caller, either way.
            pending
              .write()
              .then(pending.resolve, pending.reject)
              .finally(() => {
                setHasPendingWrite(false);
                dispatch({ type: "retried" });
              });
          }
        },
        (err) => {
          if (gen !== generation.current) return;
          dispatch({ type: "verify-failed", failure: verifyFailureOf(err), at: clock() });
        }
      );
    },
    [writes, current, clock, onGranted, purpose]
  );

  const cancel = useCallback(() => {
    // A retry already in flight is not cancellable: it is the user's write,
    // confirmed, and its own outcome will settle the caller.
    if (stateRef.current.phase === "retrying") return;
    generation.current += 1;
    held.current?.reject(new StepUpCancelledError());
    held.current = null;
    setHasPendingWrite(false);
    bind(null);
    dispatch({ type: "close" });
  }, [bind]);

  return {
    purpose,
    state,
    isOpen,
    hasPendingWrite,
    grantUntil,
    environmentId: bound ?? envOf(null),
    now,
    run,
    unlock,
    send,
    submit,
    cancel,
  };
}
