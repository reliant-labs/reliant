// Copyright (c) 2025 Reliant Labs

/**
 * Deleting a hosted app, and cancelling that, from its page: the reads and
 * the confirmed write, over the generated DeployService hooks
 * (hooks/controlplane/deploy-service-hooks_gen.ts). What the server does and
 * who may ask is in services/forge/appDeletion.ts.
 *
 *   useAppDeletion            GetAppDeletion: the scheduled deletion, or null.
 *   useProtectedEnvironments  the app's PROTECTED environments, each of which
 *                             needs its own step-up (the Secrets page's).
 *   useAppDeletionFlow        the emailed code, then the write: Begin and
 *                             CompleteAppStepUp, then Schedule or
 *                             CancelAppDeletion.
 *   useAppBatchDeletionFlow   one code for several apps (Begin and
 *                             CompleteAppsStepUp), then the caller's
 *                             deletions under that batch.
 *
 * ── THE FLOW IS THE SECRETS STEP-UP'S STATE MACHINE ─────────────────────────
 *
 * The code itself behaves exactly as an environment's (control-plane's
 * internal/stepup core serves both): ten characters, ten minutes, five
 * attempts, one per minute. So the flow drives services/forge/stepUp.ts's
 * reducer, unchanged, and the dialog reads the same selectors. What differs
 * is what follows the code: the write runs in the reducer's `retrying` phase,
 * and when the server refuses it the refusal is the flow's, shown in the
 * dialog with what to do next.
 */

import { useCallback, useEffect, useMemo, useReducer, useRef, useState } from "react";
import { useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query";
import { timestampDate } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import { orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "@/lib/orgScope";
import { useNow } from "@/components/Forge/Secrets/useStepUpGate";
import {
  appDeletionRefusalOf,
  appDeletionStateOf,
  appSendFailureOf,
  appVerifyFailureOf,
  type AppDeletionRefusal,
} from "@/services/forge/appDeletion";
import { hasCloudControlPlane } from "@/services/forge/cloudEnvs";
import {
  STEP_UP_CLOSED,
  STEP_UP_RESEND_INTERVAL_MS,
  canSend,
  canSubmit,
  stepUpReducer,
  type StepUpEvent,
  type StepUpState,
} from "@/services/forge/stepUp";

import { deployServiceKeys, deployServiceMutations, deployServiceQueries } from "./controlplane/deploy-service-hooks_gen";
import { forgeCloudKeys } from "./forge-queries";

/** The app's scheduled deletion (null for none). A failed read is the query's error. */
export function useAppDeletion(project: string | null | undefined, { enabled = true }: { enabled?: boolean } = {}) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.getAppDeletion(orgRequest({ project: project ?? "" }, org.orgId), {
        enabled: enabled && !!project && hasCloudControlPlane() && orgQueryEnabled(org),
        staleTime: 30_000,
        // An Unimplemented or NotFound answer is final; asking again changes nothing.
        retry: false,
        // While one is scheduled, a purge starting is worth seeing without a reload.
        refetchInterval: (query) => (query.state.data?.deletion ? 60_000 : false),
        select: appDeletionStateOf,
      }),
      org
    )
  );
}

/** The names of the app's PROTECTED environments, read only when `enabled`. */
export function useProtectedEnvironments(project: string, enabled: boolean) {
  const org = useOrgScope();
  return useQuery(
    withOrgFailure(
      deployServiceQueries.listEnvironments(orgRequest({ project }, org.orgId), {
        enabled: enabled && !!project && orgQueryEnabled(org),
        staleTime: 0,
        retry: false,
        // Filtered on the response's project too: an older control plane
        // ignores the filter and answers with the whole org (cloudEnvs.ts).
        select: (res) =>
          (res.environments ?? [])
            .filter((env) => env.project === project && env.protected && env.name !== "")
            .map((env) => env.name)
            .sort((a, b) => a.localeCompare(b)),
      }),
      org
    )
  );
}

export type AppDeletionAction = "schedule" | "cancel";

export interface AppDeletionFlow {
  /** The code's state (services/forge/stepUp.ts). `retrying` is the write in flight. */
  state: StepUpState;
  /** The ticking clock the countdowns read. */
  now: number;
  /** The app grant this flow obtained (epoch ms), or null. */
  grantUntil: number | null;
  /** Why the write was refused, once the code was confirmed. */
  refusal: AppDeletionRefusal | null;
  /**
   * The person confirmed: run the write at once on a live grant, else open
   * the code step (nothing is sent until `send`). Also the "Try again" after
   * a refusal.
   */
  proceed(): void;
  send(): void;
  submit(code: string): void;
  /** Back to the start; an answer still in flight is ignored. */
  reset(): void;
}

/** After a schedule or a cancel: the deletion, and the environments it stopped. */
export function invalidateAfterAppDeletionWrite(queryClient: QueryClient) {
  void queryClient.invalidateQueries({ queryKey: deployServiceKeys.getAppDeletion.all });
  void queryClient.invalidateQueries({ queryKey: deployServiceKeys.getStatus.all });
  void queryClient.invalidateQueries({ queryKey: forgeCloudKeys.liveView.all });
}

/**
 * The app grants this tab obtained, by org and app: when each ends (epoch ms).
 *
 * The grant is the server's, for this person and this app, and outlives the
 * dialog that asked for it. Remembering it is what lets someone who was sent
 * to a protected environment's Secrets page to confirm THAT come back and
 * delete the app without a second code for it. Only an expiry is kept, never
 * a code; a reload forgets it, and the server decides either way.
 */
const appGrants = new Map<string, number>();

function grantKey(orgId: string | null, project: string): string {
  return `${orgId ?? ""}\u0000${project}`;
}

/** The live grant for this app (epoch ms), or null. */
export function liveAppGrant(orgId: string | null, project: string, now: number): number | null {
  const until = appGrants.get(grantKey(orgId, project));
  return until !== undefined && now < until ? until : null;
}

/** For tests: forget every remembered grant. */
export function forgetAppGrants(): void {
  appGrants.clear();
}

/**
 * The step-up reducer plus one event: `rerun`, the write again on a grant
 * that is still live, straight into `retrying` with no new code.
 */
type FlowEvent = StepUpEvent | { type: "rerun"; validUntil: number };

export function appDeletionFlowReducer(state: StepUpState, event: FlowEvent): StepUpState {
  if (event.type === "rerun") {
    return state.phase === "closed" ? { phase: "retrying", validUntil: event.validUntil } : state;
  }
  return stepUpReducer(state, event);
}

function epochOf(ts: Parameters<typeof timestampDate>[0] | undefined): number | null {
  if (!ts) return null;
  const ms = timestampDate(ts).getTime();
  return Number.isFinite(ms) && ms > 0 ? ms : null;
}

export function useAppDeletionFlow(
  project: string,
  action: AppDeletionAction,
  options: {
    onDone?: () => void;
    clock?: () => number;
    /**
     * Refresh the app's deletion reads after the write (the default). A
     * batch (the Projects page's bulk delete) refreshes once, at its end.
     */
    invalidate?: boolean;
  } = {}
): AppDeletionFlow {
  const { onDone, clock = Date.now, invalidate = true } = options;
  const queryClient = useQueryClient();
  const org = useOrgScope();
  const writes = useMemo(() => deployServiceMutations(queryClient), [queryClient]);
  const [state, dispatch] = useReducer(appDeletionFlowReducer, STEP_UP_CLOSED);
  const [grantUntil, setGrantUntil] = useState<number | null>(() => liveAppGrant(org.orgId, project, clock()));
  const [refusal, setRefusal] = useState<AppDeletionRefusal | null>(null);
  // Bumped on every reset, so an answer arriving afterwards is ignored.
  const generation = useRef(0);
  const stateRef = useRef(state);
  useEffect(() => {
    stateRef.current = state;
  }, [state]);
  const grantRef = useRef(grantUntil);
  useEffect(() => {
    grantRef.current = grantUntil;
  }, [grantUntil]);

  const active = state.phase !== "closed" || refusal !== null;
  const now = useNow(active, clock);

  // The code's expiry is a transition too, driven by the clock.
  useEffect(() => {
    if (state.phase === "entering") dispatch({ type: "tick", at: now });
  }, [now, state.phase]);

  const request = useMemo(() => orgRequest({ project }, org.orgId), [project, org.orgId]);

  /** The write, once the grant is held. The reducer is in `retrying` while it runs. */
  const act = useCallback(() => {
    const gen = generation.current;
    setRefusal(null);
    const refresh = invalidate ? invalidateAfterAppDeletionWrite : false;
    const write =
      action === "schedule"
        ? writes.scheduleAppDeletion(request, { invalidate: refresh })
        : writes.cancelAppDeletion(request, { invalidate: refresh });
    write.then(
      () => {
        if (gen !== generation.current) return;
        dispatch({ type: "retried" });
        onDone?.();
      },
      (err) => {
        if (gen !== generation.current) return;
        const until = grantRef.current;
        setRefusal(appDeletionRefusalOf(err, until !== null && clock() < until));
        dispatch({ type: "retried" });
      }
    );
  }, [action, writes, request, onDone, clock, invalidate]);

  const send = useCallback(() => {
    if (!canSend(stateRef.current, clock())) return;
    const gen = generation.current;
    dispatch({ type: "send" });
    // Neither step-up call changes a read: nothing to refresh.
    writes.beginAppStepUp(request, { invalidate: false }).then(
      (res) => {
        if (gen !== generation.current) return;
        dispatch({ type: "sent", sentTo: res.sentTo, expiresAt: epochOf(res.expiresAt), at: clock() });
      },
      (err) => {
        if (gen !== generation.current) return;
        dispatch({ type: "send-failed", failure: appSendFailureOf(err), at: clock() });
      }
    );
  }, [writes, request, clock]);

  const submit = useCallback(
    (code: string) => {
      if (!canSubmit(stateRef.current, code)) return;
      const gen = generation.current;
      dispatch({ type: "submit" });
      writes.completeAppStepUp({ ...request, code }, { invalidate: false }).then(
        (res) => {
          if (gen !== generation.current) return;
          const until = epochOf(res.validUntil);
          setGrantUntil(until);
          grantRef.current = until;
          if (until !== null) appGrants.set(grantKey(org.orgId, project), until);
          dispatch({ type: "verified", validUntil: until, retry: true });
          act();
        },
        (err) => {
          if (gen !== generation.current) return;
          dispatch({ type: "verify-failed", failure: appVerifyFailureOf(err), at: clock() });
        }
      );
    },
    [writes, request, clock, act, org.orgId, project]
  );

  const proceed = useCallback(() => {
    if (stateRef.current.phase !== "closed") return;
    const until = grantRef.current;
    if (until !== null && clock() < until) {
      // The grant still holds: no new code, the write runs at once.
      dispatch({ type: "rerun", validUntil: until });
      act();
      return;
    }
    setRefusal(null);
    setGrantUntil(null);
    grantRef.current = null;
    dispatch({ type: "open" });
  }, [clock, act]);

  const reset = useCallback(() => {
    generation.current += 1;
    setRefusal(null);
    const until = liveAppGrant(org.orgId, project, clock());
    setGrantUntil(until);
    grantRef.current = until;
    dispatch({ type: "close" });
  }, [org.orgId, project, clock]);

  return { state, now, grantUntil, refusal, proceed, send, submit, reset };
}

// ── One code for several apps ───────────────────────────────────────────────

/**
 * The batch step-up as a flow (control-plane BeginAppsStepUp /
 * CompleteAppsStepUp): one emailed code for deleting every app in
 * `projects`, then `onVerified(batchId)` runs the deletions (each a
 * ScheduleAppDeletion naming the batch) while the flow is in `retrying`.
 *
 * Its shape is AppDeletionFlow's, so the app page's code step (CodeStep)
 * renders it unchanged; `refusal` stays null, because a deletion's refusal is
 * that app's result, not the flow's. What differs from one app's code:
 *
 *   - Unimplemented from Begin is a control plane without the batch step-up:
 *     `onUnsupported`, and the caller asks for one code per app instead.
 *   - A refusal of the whole batch before any code went out (an app that is
 *     not the org's, a caller who is not an admin) is `onRefused(err)`.
 *   - Each Begin makes a NEW batch, so a code in the inbox from another
 *     batch is no use here: a rate-limited first Begin waits out the minute
 *     (`waitUntil`) and asks again, rather than asking for that code.
 */
export interface AppBatchDeletionFlow extends AppDeletionFlow {
  /** The batch the code in hand belongs to; null before the first Begin answered. */
  batchId: string | null;
  /** A code for another batch went out within the minute: this one can be asked for from then (epoch ms). */
  waitUntil: number | null;
}

/** Begin's answers that refuse the whole batch for good. */
const BATCH_REFUSED: ReadonlySet<Code> = new Set([Code.NotFound, Code.InvalidArgument, Code.FailedPrecondition]);

export function useAppBatchDeletionFlow(
  projects: readonly string[],
  options: {
    onVerified: (batchId: string) => Promise<void>;
    onUnsupported: () => void;
    onRefused: (err: unknown) => void;
    clock?: () => number;
  }
): AppBatchDeletionFlow {
  const { onVerified, onUnsupported, onRefused, clock = Date.now } = options;
  const queryClient = useQueryClient();
  const org = useOrgScope();
  const writes = useMemo(() => deployServiceMutations(queryClient), [queryClient]);
  const [state, dispatch] = useReducer(stepUpReducer, STEP_UP_CLOSED);
  const [batchId, setBatchId] = useState<string | null>(null);
  const [grantUntil, setGrantUntil] = useState<number | null>(null);
  const [waitUntil, setWaitUntil] = useState<number | null>(null);
  const generation = useRef(0);
  const stateRef = useRef(state);
  useEffect(() => {
    stateRef.current = state;
  }, [state]);
  const batchRef = useRef(batchId);
  useEffect(() => {
    batchRef.current = batchId;
  }, [batchId]);

  const now = useNow(state.phase !== "closed" || waitUntil !== null, clock);
  useEffect(() => {
    if (state.phase === "entering") dispatch({ type: "tick", at: now });
  }, [now, state.phase]);

  const send = useCallback(() => {
    if (!canSend(stateRef.current, clock())) return;
    const gen = generation.current;
    dispatch({ type: "send" });
    setWaitUntil(null);
    writes.beginAppsStepUp(orgRequest({ projects: [...projects] }, org.orgId), { invalidate: false }).then(
      (res) => {
        if (gen !== generation.current) return;
        setBatchId(res.batchId);
        batchRef.current = res.batchId;
        dispatch({ type: "sent", sentTo: res.sentTo, expiresAt: epochOf(res.expiresAt), at: clock() });
      },
      (err) => {
        if (gen !== generation.current) return;
        const failure = appSendFailureOf(err);
        if (err instanceof ConnectError && err.code === Code.Unimplemented) {
          dispatch({ type: "close" });
          onUnsupported();
          return;
        }
        if (failure === "rate-limited") {
          if (batchRef.current !== null) {
            // This flow's own code from a moment ago is in the inbox, for the batch it holds.
            dispatch({ type: "send-failed", failure, at: clock() });
            return;
          }
          // Another batch's code: wait the minute out, then ask for this one's.
          setWaitUntil(clock() + STEP_UP_RESEND_INTERVAL_MS);
          dispatch({ type: "send-failed", failure: "other", at: clock() });
          return;
        }
        if (failure === "forbidden" || (err instanceof ConnectError && BATCH_REFUSED.has(err.code))) {
          // Refused as a whole (not an admin, an app not the org's, a bad
          // list, deletions switched off): nothing was sent, and asking
          // again changes nothing.
          dispatch({ type: "close" });
          onRefused(err);
          return;
        }
        dispatch({ type: "send-failed", failure, at: clock() });
      }
    );
  }, [writes, projects, org.orgId, clock, onUnsupported, onRefused]);

  // The minute is up: ask for this batch's code.
  useEffect(() => {
    if (waitUntil !== null && now >= waitUntil && stateRef.current.phase === "intro") send();
  }, [now, waitUntil, send]);

  const submit = useCallback(
    (code: string) => {
      const id = batchRef.current;
      if (!canSubmit(stateRef.current, code) || id === null) return;
      const gen = generation.current;
      dispatch({ type: "submit" });
      writes.completeAppsStepUp(orgRequest({ batchId: id, code }, org.orgId), { invalidate: false }).then(
        (res) => {
          if (gen !== generation.current) return;
          const until = epochOf(res.validUntil);
          setGrantUntil(until);
          dispatch({ type: "verified", validUntil: until, retry: true });
          void onVerified(id).finally(() => {
            if (gen === generation.current) dispatch({ type: "retried" });
          });
        },
        (err) => {
          if (gen !== generation.current) return;
          dispatch({ type: "verify-failed", failure: appVerifyFailureOf(err), at: clock() });
        }
      );
    },
    [writes, org.orgId, clock, onVerified]
  );

  const proceed = useCallback(() => {
    if (stateRef.current.phase !== "closed") return;
    dispatch({ type: "open" });
  }, []);

  const reset = useCallback(() => {
    generation.current += 1;
    setBatchId(null);
    batchRef.current = null;
    setGrantUntil(null);
    setWaitUntil(null);
    dispatch({ type: "close" });
  }, []);

  return { state, now, grantUntil, refusal: null, proceed, send, submit, reset, batchId, waitUntil };
}

/**
 * Schedule one app's deletion under a batch step-up (ScheduleAppDeletion
 * naming `batchId`). Nothing is refreshed: a batch refreshes once, at its
 * end (invalidateAfterAppDeletionWrite).
 */
export function useScheduleAppDeletionInBatch(): (project: string, batchId: string) => Promise<void> {
  const queryClient = useQueryClient();
  const org = useOrgScope();
  const writes = useMemo(() => deployServiceMutations(queryClient), [queryClient]);
  return useCallback(
    async (project: string, batchId: string) => {
      await writes.scheduleAppDeletion(orgRequest({ project, batchId }, org.orgId), { invalidate: false });
    },
    [writes, org.orgId]
  );
}
