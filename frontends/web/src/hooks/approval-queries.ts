/**
 * A chat's approvals, and every way to decide them: the app's face of
 * @reliantlabs/sdk/react's useApprovals.
 *
 * Approvals are server data and the React Query cache is their single source of
 * truth. The cache holds exactly what ApprovalService.ListApprovalsByChat
 * returns — a `ListApprovalsByChatResponse` under
 * `approvalServiceKeys.listApprovalsByChat({ chatId })` — so a stream event
 * patches the entry every component reads (no refetch round-trip, no shadow
 * copy in Zustand), every write flips the status at once, rolls back on
 * failure and then reads the list again, failed or not. The SDK
 * owns all of that (reads, cache patches, the four writes, the "decided
 * elsewhere" handling); this module binds it to the app's QueryClient and
 * keeps the shapes the app's components were written against. The chat's
 * approval cards, the permissions panel, the keyboard shortcut and the inbox
 * rows all decide through it, so there is one implementation of approving.
 *
 * Approving here is also where an agent's prod change gets the person's
 * approval: a Forge Change card (`approval.changeApproval`) is approved only
 * with the control plane's grant for it, asked for first with the person's own
 * session (services/controlPlane/changes/changeApprovalGrant.ts). A grant the
 * control plane refuses leaves the card pending and says why.
 *
 * The chat stream is the app's (globalUpdatesStore owns it), so these hooks
 * read and write the cache but open no stream of their own.
 */

import { useCallback, useMemo, useState } from "react";
import { toast } from "sonner";
import {
  ApprovalStatus,
  applyApprovalUpdate as applyApprovalUpdateTo,
  approvalStatusFromFeed,
  approvalsFromCache as approvalsFromQueryClient,
  createApprovalActions,
  isApprovalNotActionable,
  notActionableMessage,
  patchApprovals,
  upsertApproval,
  useApprovalActions,
  useApprovals as useSdkApprovals,
  type Approval,
  type ApprovalActions,
  type ApprovalFields,
  type UseApprovalsResult,
} from "@reliantlabs/sdk/react";

import type { ToolApprovalUpdate } from "../types/streaming";
import { parseApprovalCard, planApprovalBatch, type ApprovalBatchPlan } from "../lib/approvalCard";
import { isStatusNoticeTitle } from "../lib/statusNotice";
import { approvalServiceKeys } from "./approval-service-hooks_gen";
import { queryClient } from "../lib/query-client";
import { reliantClient } from "../lib/reliantClient";
import { logger } from "../lib/logger";
import { ApprovalService } from "../gen/reliant/v1/approval_pb";
import { ChangeApprovalGrantError, changeApprovalGrants } from "../services/controlPlane/changes/changeApprovalGrant";

export type { Approval, ApprovalFields };
export { ApprovalStatus, approvalStatusFromFeed, isApprovalNotActionable, notActionableMessage };

/** A chat's cached approvals, oldest first; [] before the first fetch. */
export function approvalsFromCache(chatId: string): Approval[] {
  return approvalsFromQueryClient(queryClient, chatId);
}

/**
 * Patch a chat's approval list. The updater receives the current list (or []
 * if absent) and returns the next one. Defensive: if the query was never
 * populated it is still seeded, so a streamed approval isn't lost before the
 * initial fetch resolves.
 */
export function patchApprovalsCache(chatId: string, updater: (prev: Approval[]) => Approval[]): void {
  patchApprovals(queryClient, chatId, updater);
}

/**
 * Fold one approval event of a chat's stream into the chat's cached list. A
 * connection proposal or status notice whose event does not carry what its
 * card shows would show an Approve the server refuses, so the list, which has
 * it, is read again.
 */
export function applyApprovalUpdate(chatId: string, update: ToolApprovalUpdate): void {
  applyApprovalUpdateTo(queryClient, chatId, update);
  const applied = approvalsFromCache(chatId).find((a) => a.id === update.id);
  if (applied?.status !== ApprovalStatus.PENDING) return;
  const lacksCard =
    (!applied.connectionProposal && parseApprovalCard(applied.title).connectionProposal) ||
    (!applied.statusNotice && isStatusNoticeTitle(applied.title));
  if (lacksCard) {
    void queryClient.invalidateQueries({ queryKey: approvalServiceKeys.listApprovalsByChat({ chatId }) });
  }
}

/**
 * Insert one approval from a stream event, or merge it over the cached one
 * with the same id: only with the fields the event actually carries, so a
 * resolution event does not erase the title.
 */
export function upsertApprovalInCache(chatId: string, fields: ApprovalFields & { id: string }): void {
  upsertApproval(queryClient, chatId, fields);
}

// --- Query hooks ---
//
// The fetch is only the cold-start seed; freshness comes from the chat stream,
// which both patches approvals live and REPLAYS the ones a reopened chat missed
// (cursor resume) or re-snapshotted. A time-based staleTime would add nothing
// but a ListApprovalsByChat on every chat open, racing that replay.

// The return types are spelled out: inferred, they name the SDK's generated
// response message, which this project's declaration emit cannot reach
// (TypeScript 7 refuses it, TS2883).
type ApprovalsQuery = UseApprovalsResult["query"];
/** ApprovalsQuery with `data` replaced, member by member of its union. */
type ApprovalsQueryWithData<Q = ApprovalsQuery> = Q extends unknown
  ? Omit<Q, "data"> & { data: ApprovalsQuery["data"] }
  : never;

/** Every approval in a chat (`data.approvals`), any status. */
export function useApprovals(chatId?: string): ApprovalsQuery {
  return useSdkApprovals(chatId, { live: false }).query;
}

/**
 * A chat's pending approvals (`data.approvals`). Shares useApprovals' cache
 * entry — pending is a client-side filter — so one patch updates both.
 */
export function usePendingApprovals(chatId?: string): ApprovalsQueryWithData {
  const { pending, query } = useSdkApprovals(chatId, { live: false });
  const data = useMemo(
    () => (query.data ? (pending === query.data.approvals ? query.data : { ...query.data, approvals: pending, total: pending.length }) : undefined),
    [query.data, pending],
  );
  return useMemo(() => ({ ...query, data }), [query, data]);
}

// --- Writes ---
//
// Approve/deny optimistically flip the approval's status in the chat's list so
// the buttons respond at once, roll back on error, and invalidate the whole
// ApprovalService scope either way so the list converges on what the server
// recorded: a write that timed out here may still have reached it. A write that
// lost to the approval's own end takes the approval out of the pending list
// instead of rolling back, and says why.

/** The shape of a mutation the app's components were written against. */
interface Decision<Req> {
  mutate: (req: Req) => void;
  mutateAsync: (req: Req) => Promise<void>;
  isPending: boolean;
}

const tellNotActionable = (message: string): void => void toast.info(message);

function decision<Req>(run: (req: Req) => Promise<void>, isPending: boolean): Decision<Req> {
  return {
    // A write that failed was already rolled back, and the transport reported it.
    mutate: (req) => void run(req).catch(() => undefined),
    mutateAsync: run,
    isPending,
  };
}

function useChatDecisions(chatId: string | undefined) {
  const { approve, deny, approveMany, denyMany, busy } = useApprovalActions(chatId, { onNotActionable: tellNotActionable });
  return { approve, deny, approveMany, denyMany, busy };
}

// --- The control plane's grant for a Forge Change card ---

/**
 * The listed approvals of a chat, to read which are Forge Change cards: the
 * chat's cached list, else one read of it (an Inbox row's chat is not open).
 * A read that fails is no card: the approval then goes without a grant, and the
 * agent's call it gated is refused until the person approves with an emailed
 * code, which is safe, where failing would block every other approval.
 */
async function approvalsOf(chatId: string | undefined, requestIds: readonly string[]): Promise<Approval[]> {
  if (!chatId || requestIds.length === 0) return [];
  const wanted = new Set(requestIds);
  const cached = approvalsFromCache(chatId).filter((a) => wanted.has(a.id));
  if (cached.length === wanted.size) return cached;
  try {
    const resp = await reliantClient.service(ApprovalService).listApprovalsByChat({ chatId });
    return resp.approvals.filter((a) => wanted.has(a.id));
  } catch (err) {
    logger.warn("[approvals] could not read the chat's approvals to ask for change grants", { chatId, err });
    return cached;
  }
}

/** The control plane's grant for each listed approval that is a Forge Change card, by id. */
function grantsFor(chatId: string | undefined, requestIds: readonly string[]): Promise<Record<string, string>> {
  return approvalsOf(chatId, requestIds).then((approvals) => changeApprovalGrants(approvals));
}

/** A grant the control plane refused: said here, since a chat decision's `mutate` shows no error of its own. */
function tellGrantRefused(err: unknown): never {
  if (err instanceof ChangeApprovalGrantError) toast.error("Not approved", { description: err.message });
  throw err;
}

/** Counts the grants being asked for, so a surface's buttons stay disabled until its decision is sent. */
function useGranting() {
  const [granting, setGranting] = useState(0);
  const track = useCallback(async <T,>(work: Promise<T>): Promise<T> => {
    setGranting((n) => n + 1);
    try {
      return await work;
    } finally {
      setGranting((n) => n - 1);
    }
  }, []);
  return { granting: granting > 0, track };
}

/** Approve one approval in a chat: `mutate({ requestId, actionTaken? })`. */
export function useApproveToolRequest(chatId?: string) {
  const { approve, busy } = useChatDecisions(chatId);
  const { granting, track } = useGranting();
  const run = useCallback(
    async (req: { requestId?: string; actionTaken?: string; connectionId?: string; statusNoticeGrantId?: string }) => {
      const requestId = req.requestId ?? "";
      const grants = await track(grantsFor(chatId, [requestId])).catch(tellGrantRefused);
      await approve(requestId, {
        actionTaken: req.actionTaken,
        connectionId: req.connectionId,
        changeApprovalGrantId: grants[requestId],
        statusNoticeGrantId: req.statusNoticeGrantId,
      });
    },
    [approve, chatId, track],
  );
  return decision(run, busy || granting);
}

/** Deny one approval in a chat: `mutate({ requestId, denialReason?, actionTaken? })`. */
export function useDenyToolRequest(chatId?: string) {
  const { deny, busy } = useChatDecisions(chatId);
  const run = useCallback(
    (req: { requestId?: string; denialReason?: string; actionTaken?: string }) =>
      deny(req.requestId ?? "", { denialReason: req.denialReason, actionTaken: req.actionTaken }),
    [deny],
  );
  return decision(run, busy);
}

/** Approve several of a chat's approvals: `mutate({ requestIds, actionTaken? })`. */
export function useBatchApproveInChat(chatId?: string) {
  const { approveMany, busy } = useChatDecisions(chatId);
  const { granting, track } = useGranting();
  const run = useCallback(
    async (req: { requestIds?: string[]; actionTaken?: string }) => {
      const requestIds = req.requestIds ?? [];
      const grants = await track(grantsFor(chatId, requestIds)).catch(tellGrantRefused);
      await approveMany(requestIds, { actionTaken: req.actionTaken, changeApprovalGrants: grants });
    },
    [approveMany, chatId, track],
  );
  return decision(run, busy || granting);
}

/** Deny several of a chat's approvals: `mutate({ requestIds, denialReason?, actionTaken? })`. */
export function useBatchDenyInChat(chatId?: string) {
  const { denyMany, busy } = useChatDecisions(chatId);
  const run = useCallback(
    (req: { requestIds?: string[]; denialReason?: string; actionTaken?: string }) =>
      denyMany(req.requestIds ?? [], { denialReason: req.denialReason, actionTaken: req.actionTaken }),
    [denyMany],
  );
  return decision(run, busy);
}

/**
 * The Inbox's decisions: ApprovalActions, where an approve names the chat its
 * approvals belong to, to read which are Forge Change cards (each is approved
 * with the control plane's grant, as in a chat). A refused grant rejects, for
 * the row to say why.
 */
export type InboxApprovalActions = Omit<ApprovalActions, "approve" | "approveMany"> & {
  approve(requestId: string, options?: { chatId?: string; actionTaken?: string }): Promise<void>;
  approveMany(requestIds: readonly string[], options?: { chatId?: string; actionTaken?: string }): Promise<void>;
  busy: boolean;
};

/**
 * Decide approvals that belong to no open chat: an inbox row holds approvals of
 * every chat, so there is no list to flip, and a decision that lost to the
 * approval's own end rejects for the row to show "Already handled".
 */
export function useInboxApprovalActions(): InboxApprovalActions {
  const { approve, approveMany, deny, denyMany, busy } = useApprovalActions(undefined);
  const { granting, track } = useGranting();
  return useMemo(
    () => ({
      approve: async (requestId, o) => {
        const grants = await track(grantsFor(o?.chatId, [requestId]));
        await approve(requestId, { actionTaken: o?.actionTaken, changeApprovalGrantId: grants[requestId] });
      },
      approveMany: async (requestIds, o) => {
        const grants = await track(grantsFor(o?.chatId, requestIds));
        await approveMany(requestIds, { actionTaken: o?.actionTaken, changeApprovalGrants: grants });
      },
      deny,
      denyMany,
      busy: busy || granting,
    }),
    [approve, approveMany, deny, denyMany, busy, granting, track],
  );
}

/**
 * Approve an agent's connection proposal with the connection the person just
 * made for it, outside a component: the OAuth callback page, where a web
 * sign-in comes back with the new connection's id. The server checks the
 * connection against the proposal before the run sees its id.
 */
export function approveConnectionProposal(requestId: string, connectionId: string): Promise<void> {
  return createApprovalActions({ client: reliantClient, queryClient }).approve(requestId, { connectionId });
}

/**
 * The chat's pending approvals as "Approve all" treats them, from the cache
 * (no fetch): what one Approve all decides, the activation cards whose grant
 * summaries its confirmation must show, and what stays out (lib/approvalCard).
 */
export function pendingApprovalBatch(chatId: string): ApprovalBatchPlan<Approval> {
  return planApprovalBatch(approvalsFromCache(chatId).filter((a) => a.status === ApprovalStatus.PENDING));
}

/**
 * Imperatively approve the approvals a confirmation showed — for
 * non-component contexts like the global keyboard shortcut. It approves
 * exactly `requestIds` (pendingApprovalBatch's `together`, as shown), never
 * whatever is pending by the time the person confirms: an approval raised
 * after the confirmation opened was not read. Same contract as
 * useBatchApproveInChat: optimistic, rolled back on error, and the service's
 * reads invalidated once the write has settled. An approval that ended
 * on its own is dropped with a notice, not thrown.
 */
export async function approveAllPendingApprovals(chatId: string, requestIds: readonly string[]): Promise<void> {
  const shown = new Set(requestIds);
  const pendingIds = approvalsFromCache(chatId)
    .filter((a) => a.status === ApprovalStatus.PENDING && shown.has(a.id))
    .map((a) => a.id);
  if (pendingIds.length === 0) return;

  const { approveMany } = createApprovalActions({
    client: reliantClient,
    queryClient,
    chatId,
    onNotActionable: tellNotActionable,
  });
  const grants = await grantsFor(chatId, pendingIds).catch(tellGrantRefused);
  try {
    await approveMany(pendingIds, { changeApprovalGrants: grants });
  } catch (err) {
    if (isApprovalNotActionable(err)) return;
    throw err;
  }
}
