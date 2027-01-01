// Copyright (c) 2025 Reliant Labs

/**
 * The step-up gate: run a write, and if the environment refuses it for want
 * of a step-up (a secret write in a protected environment; a database
 * restore or discard in any, with `purpose` DATABASE_RESTORE; deleting a
 * protected environment, with `deletesEnvironment`), hold it while the user
 * proves who they are, then run it again.
 *
 * The transitions live in services/forge/stepUp.ts (pure, tested there);
 * this hook is the wiring — the two RPCs (SecretStoreService's, or
 * DeployService's for a delete, of the QueryClient it runs on, so a
 * TransportScope's gate reaches its transport), the held write, and a clock.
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
 */

import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { scopedClient } from "@reliantlabs/forge-web-runtime/transport-scope";

import type { StepUpPurpose } from "@/gen/controlplane/services/secret_store/v1/secret_store_pb";
import { secretStoreServiceMutations } from "@/hooks/controlplane/secret-store-service-hooks_gen";
import { connectClient } from "@/lib/connect";
import { EnvironmentDeletionService } from "@/services/forge/environmentDeletionService";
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
  isEnvironmentDeletionStepUpRequired,
  isStepUpRequired,
  stepUpReducer,
  type StepUpState,
} from "@/services/forge/stepUp";

const deletionClientOf = scopedClient(EnvironmentDeletionService, connectClient(EnvironmentDeletionService));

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
  /** The code confirms deleting the environment, once. */
  deletesEnvironment: boolean;
  state: StepUpState;
  /** True while the dialog should be on screen. */
  isOpen: boolean;
  /** True when a refused write is waiting on this dialog. */
  hasPendingWrite: boolean;
  /** The grant this dialog obtained (epoch ms), or null. The listing's own value may be later. */
  grantUntil: number | null;
  /** The ticking clock the dialog's countdowns read. */
  now: number;
  run<T>(write: () => Promise<T>): Promise<T>;
  /** Step up ahead of any write — for a run of changes, or for `forge env secret set`. */
  unlock(): void;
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
    onGranted?: () => void;
    clock?: () => number;
    /**
     * Sent with BeginStepUp and CompleteStepUp. Unset sends none, which the
     * server reads as SECRETS (a protected environment only), exactly as
     * every client before the field: DATABASE_RESTORE is asked for in any
     * environment.
     */
    purpose?: StepUpPurpose;
    /**
     * The held write deletes the environment: DeployService's own pair of
     * calls, whose code allows one delete and nothing else.
     */
    deletesEnvironment?: boolean;
  } = {}
): StepUpGate {
  const { onGranted, clock = Date.now, purpose, deletesEnvironment = false } = options;
  const queryClient = useQueryClient();
  // Neither step-up call refreshes a read itself: a grant refreshes the
  // listing through `onGranted`, the caller's.
  const calls = useMemo(() => {
    if (deletesEnvironment) {
      const deletion = deletionClientOf({ client: queryClient });
      return {
        begin: (environmentId: string) => deletion.beginEnvironmentDeletionStepUp({ environmentId }).then(stepUpChallengeOf),
        complete: (environmentId: string, code: string) => deletion.completeEnvironmentDeletionStepUp({ environmentId, code }).then(stepUpGrantOf),
      };
    }
    const secrets = secretStoreServiceMutations(queryClient);
    const as = purpose ? { purpose } : {};
    return {
      begin: (environmentId: string) => secrets.beginStepUp({ environmentId, ...as }, { invalidate: false }).then(stepUpChallengeOf),
      complete: (environmentId: string, code: string) =>
        secrets.completeStepUp({ environmentId, code, ...as }, { invalidate: false }).then(stepUpGrantOf),
    };
  }, [queryClient, purpose, deletesEnvironment]);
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
    async <T,>(write: () => Promise<T>): Promise<T> => {
      try {
        return await write();
      } catch (err) {
        const refusedForCode = deletesEnvironment ? isEnvironmentDeletionStepUpRequired(err) : isStepUpRequired(err);
        if (!refusedForCode || !environmentId) throw err;
        return new Promise<T>((resolve, reject) => {
          // A second refused write supersedes the first: the dialog confirms
          // one change at a time, and the newest is the one on screen.
          held.current?.reject(new StepUpCancelledError());
          held.current = { write, resolve: resolve as (value: unknown) => void, reject };
          setHasPendingWrite(true);
          dispatch({ type: "open" });
        });
      }
    },
    [environmentId, deletesEnvironment]
  );

  const unlock = useCallback(() => {
    if (environmentId) dispatch({ type: "open" });
  }, [environmentId]);

  const send = useCallback(() => {
    if (!environmentId || !canSend(stateRef.current, clock())) return;
    const gen = generation.current;
    dispatch({ type: "send" });
    calls.begin(environmentId).then(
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
  }, [calls, environmentId, clock]);

  const submit = useCallback(
    (code: string) => {
      if (!environmentId || !canSubmit(stateRef.current, code)) return;
      const gen = generation.current;
      dispatch({ type: "submit" });
      calls.complete(environmentId, code).then(
        (grant) => {
          if (gen !== generation.current) return;
          const until = grant.validUntil ? Date.parse(grant.validUntil) : NaN;
          setGrantUntil(Number.isFinite(until) ? until : null);
          onGranted?.();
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
    [calls, environmentId, clock, onGranted]
  );

  const cancel = useCallback(() => {
    // A retry already in flight is not cancellable: it is the user's write,
    // confirmed, and its own outcome will settle the caller.
    if (stateRef.current.phase === "retrying") return;
    generation.current += 1;
    held.current?.reject(new StepUpCancelledError());
    held.current = null;
    setHasPendingWrite(false);
    dispatch({ type: "close" });
  }, []);

  return {
    purpose,
    deletesEnvironment,
    state,
    isOpen,
    hasPendingWrite,
    grantUntil,
    now,
    run,
    unlock,
    send,
    submit,
    cancel,
  };
}
