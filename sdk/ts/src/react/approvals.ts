// Approvals, one implementation for every surface that shows them: the card in
// a chat's timeline, the permissions panel, and a row of the inbox.
//
// An approval is server data. The React Query cache holds a chat's list under
// the key forge's generated ApprovalService hooks use, so a stream event patches
// the entry every reader sees (no refetch, no shadow copy). Every write flips
// the status at once, rolls back on failure, and reads the list again either
// way: a write that failed here (a timeout) may still have been recorded.

import { create, fromJson, type JsonValue } from "@bufbuild/protobuf";
import { Code, ConnectError } from "@connectrpc/connect";
import type { QueryClient } from "@tanstack/react-query";
import {
  ApprovalSchema,
  ApprovalOptionSchema,
  ApprovalService,
  ApprovalStatus,
  ChangeApprovalCardSchema,
  ConnectionProposalSchema,
  ConnectionProposalScope,
  ApprovalType,
  ListApprovalsByChatResponseSchema,
  SecretRequestCardSchema,
  StatusNoticeCardSchema,
  type Approval,
  type ListApprovalsByChatResponse,
} from "#gen/reliant/v1/approval_pb.js";
import type { ReliantClient } from "../client/client.js";
import type { ToolApprovalUpdate } from "../client/events.js";
import { approvalKeys } from "./keys.js";

export { ApprovalStatus, ApprovalType, type Approval };

/** Some of an approval's fields, as a stream event carries them. */
export type ApprovalFields = Omit<Partial<Approval>, "$typeName">;

const EMPTY: Approval[] = [];
const listKey = (chatId: string) => approvalKeys.listByChat({ chatId });

/**
 * The status a chat feed approval update names. Only "pending" is pending: a
 * status this client does not know (a newer server's) is some resolution, and
 * reading it as pending would show an Approve button that can only fail.
 */
export function approvalStatusFromFeed(status: string | undefined): ApprovalStatus {
  switch (status) {
    case "pending":
      return ApprovalStatus.PENDING;
    case "approved":
      return ApprovalStatus.APPROVED;
    case "denied":
      return ApprovalStatus.DENIED;
    case "expired":
    case "timeout":
      return ApprovalStatus.EXPIRED;
    default:
      return ApprovalStatus.CANCELLED;
  }
}

/** A chat's cached approvals, oldest first; [] before the first fetch. */
export function approvalsFromCache(queryClient: QueryClient, chatId: string): Approval[] {
  return queryClient.getQueryData<ListApprovalsByChatResponse>(listKey(chatId))?.approvals ?? EMPTY;
}

/**
 * Patch a chat's approval list. The updater receives the current list (or [])
 * and returns the next one. Seeded even when the query was never populated, so
 * a streamed approval is not lost before the first fetch resolves.
 */
export function patchApprovals(
  queryClient: QueryClient,
  chatId: string,
  updater: (prev: Approval[]) => Approval[],
): void {
  queryClient.setQueryData<ListApprovalsByChatResponse>(listKey(chatId), (prev) => {
    const approvals = updater(prev?.approvals ?? []);
    if (prev && approvals === prev.approvals) return prev;
    return create(ListApprovalsByChatResponseSchema, { approvals, total: approvals.length });
  });
}

/**
 * Insert one approval from a stream event, or merge it over the cached one with
 * the same id. Merged rather than replaced, and only with the fields the event
 * actually carries: a resolution event has the new status but not what the
 * approval asked about (its title), and must not erase it.
 */
export function upsertApproval(
  queryClient: QueryClient,
  chatId: string,
  fields: ApprovalFields & { id: string },
): void {
  const defined = Object.fromEntries(
    Object.entries(fields).filter(([, value]) => value !== undefined),
  ) as ApprovalFields;
  patchApprovals(queryClient, chatId, (prev) => {
    const idx = prev.findIndex((a) => a.id === fields.id);
    if (idx >= 0) {
      const next = [...prev];
      next[idx] = { ...prev[idx]!, ...defined };
      return next;
    }
    return [...prev, create(ApprovalSchema, defined)];
  });
}

/**
 * What a streamed approval carries besides its status: only the fields the
 * update actually has, so a status-only update (approved, denied) merged over
 * the cached approval does not blank its title.
 */
function approvalFieldsOf(update: ToolApprovalUpdate): ApprovalFields {
  const fields: ApprovalFields = {};
  if (update.title) fields.title = update.title;
  // ApprovalCreate sends the name; Approve/Deny echo the row's enum value.
  const kind: unknown = update.approval_type;
  if (kind === "workflow_step" || kind === ApprovalType.WORKFLOW_STEP) fields.approvalType = ApprovalType.WORKFLOW_STEP;
  if (kind === "tool_call" || kind === ApprovalType.TOOL_CALL) fields.approvalType = ApprovalType.TOOL_CALL;
  if (update.batch_id) fields.batchId = update.batch_id;
  if (update.workflow_id) fields.workflowId = update.workflow_id;
  if (update.thread_id) fields.threadId = update.thread_id;
  const by = update.decided_by;
  if (by?.kind === "user" && by.user_id) fields.decidedBy = by.user_id;
  if (update.body_markdown !== undefined) fields.bodyMarkdown = update.body_markdown;
  if (update.call_arguments) fields.callArguments = update.call_arguments;
  if (update.options !== undefined) fields.options = update.options.map((option) => create(ApprovalOptionSchema, option));
  const card = update.change_approval;
  if (card?.change_id) {
    fields.changeApproval = create(ChangeApprovalCardSchema, {
      changeId: card.change_id,
      action: card.action,
      expectedRevision: BigInt(card.expected_revision ?? 0),
      percentBp: card.percent_bp ?? 0,
      variant: card.variant ?? "",
      everyone: card.everyone ?? false,
      project: card.project ?? "",
      environment: card.environment ?? "",
    });
  }
  const proposal = update.connection_proposal;
  if (proposal?.integration_id) {
    fields.connectionProposal = create(ConnectionProposalSchema, {
      integrationId: proposal.integration_id,
      integrationName: proposal.integration_name ?? "",
      scope: proposalScopeFromFeed(proposal.scope),
      orgId: proposal.org_id || undefined,
      reason: proposal.reason ?? "",
    });
  }
  if (update.secret_request) {
    fields.secretRequest = fromJson(SecretRequestCardSchema, update.secret_request as JsonValue, { ignoreUnknownFields: true });
  }
  const notice = update.status_notice;
  if (notice?.grant_request_json) {
    fields.statusNotice = create(StatusNoticeCardSchema, {
      environment: notice.environment ?? "",
      grantRequestJson: notice.grant_request_json,
    });
  }
  return fields;
}

function proposalScopeFromFeed(scope: string | undefined): ConnectionProposalScope {
  switch (scope) {
    case "personal":
      return ConnectionProposalScope.PERSONAL;
    case "org":
      return ConnectionProposalScope.ORG;
    default:
      return ConnectionProposalScope.UNSPECIFIED;
  }
}

/** Fold one approval event of a chat's stream into the chat's cached list. */
export function applyApprovalUpdate(queryClient: QueryClient, chatId: string, update: ToolApprovalUpdate): void {
  upsertApproval(queryClient, chatId, {
    id: update.id,
    chatId: update.chat_id,
    entityId: update.content_block_id || update.entity_id,
    status: approvalStatusFromFeed(update.status),
    denialReason: update.denial_reason,
    createdAt: update.created_at,
    resolvedAt: update.resolved_at ?? update.responded_at,
    actionTaken: update.action_taken, // Which action was clicked
    ...approvalFieldsOf(update),
  });
}

// ── Failures ────────────────────────────────────────────────────────────────

const REASON_HEADER = "x-forge-error-reason";

/** The stable reason code the server stamps on an error: the runtime chain's, else the header's. */
function reasonOf(err: unknown): string | null {
  if (!(err instanceof ConnectError)) return null;
  const chained = (err as ConnectError & { reason?: unknown }).reason;
  if (typeof chained === "string" && chained) return chained;
  return err.metadata.get(REASON_HEADER) || null;
}

/**
 * The approval was not pending when the server got the request: someone decided
 * it elsewhere, its wait expired, or the run waiting on it ended. Retrying
 * cannot help, so it is not an error to show raw.
 */
export function isApprovalNotActionable(err: unknown): boolean {
  return reasonOf(err) === "approval_not_pending" || (err instanceof ConnectError && err.code === Code.NotFound);
}

/** The server's sentence for a not-actionable approval ("This request expired: ..."). */
export function notActionableMessage(err: unknown): string {
  const text = err instanceof ConnectError ? err.rawMessage : "";
  return text || "This request was already resolved.";
}

// ── Writes ──────────────────────────────────────────────────────────────────

export interface ApprovalActionsOptions {
  client: ReliantClient;
  queryClient: QueryClient;
  /**
   * The chat whose list the writes patch optimistically. Without it (an inbox
   * row, which holds approvals of many chats) a write only reads the list again
   * once it has settled.
   */
  chatId?: string;
  /**
   * Called when a write lost to the approval's own end (decided elsewhere,
   * expired, its run over), with the server's sentence. Supplying it also takes
   * the approvals out of the pending list instead of rolling them back, since
   * rolling back would put a dead Approve button back.
   */
  onNotActionable?: (message: string, error: unknown) => void;
}

export interface ApprovalActions {
  /**
   * `connectionId` approves a connection proposal (`approval.connectionProposal`):
   * the connection the person made from its card. The server requires it for
   * one, and checks it against the proposal.
   *
   * `changeApprovalGrantId` approves a Forge Change approval
   * (`approval.changeApproval`) with the control plane's grant the person
   * obtained for it (controlplane ChangesService.GrantChangeApproval), which
   * lets the agent's call widen the change. Without one the run resumes, but
   * that call is refused until the person approves with an emailed code.
   *
   * `statusNoticeGrantId` approves a status notice approval
   * (`approval.statusNotice`) with the control plane's grant the person's own
   * browser session obtained for it (controlplane
   * StatusService.GrantStatusNotice). The server requires it for one.
   */
  approve(
    requestId: string,
    options?: { actionTaken?: string; connectionId?: string; changeApprovalGrantId?: string; statusNoticeGrantId?: string },
  ): Promise<void>;
  deny(requestId: string, options?: { denialReason?: string; actionTaken?: string }): Promise<void>;
  /** `changeApprovalGrants`: each Forge Change approval's grant, by request id (as `approve`). */
  approveMany(
    requestIds: readonly string[],
    options?: { actionTaken?: string; changeApprovalGrants?: Readonly<Record<string, string>> },
  ): Promise<void>;
  denyMany(requestIds: readonly string[], options?: { denialReason?: string; actionTaken?: string }): Promise<void>;
}

/**
 * The four writes. Each flips the approvals' status at once (when the chat is
 * known), and on failure puts them back and rejects with the error, after
 * handling a not-actionable one as `onNotActionable` asks. Then the list is read
 * again, whether the write succeeded or not.
 */
export function createApprovalActions(options: ApprovalActionsOptions): ApprovalActions {
  const { client, queryClient, chatId, onNotActionable } = options;
  const service = () => client.service(ApprovalService);

  /**
   * Optimistically resolve `ids` in the chat's list; returns the rollback. It
   * puts back only what this write set: an approval the chat's stream has
   * updated since keeps the server's word, and one it added stays.
   */
  const resolveLocally = (
    ids: readonly string[],
    status: ApprovalStatus,
    extra: Partial<Approval> = {},
  ): (() => void) => {
    if (!chatId) return () => {};
    const marked = new Set(ids);
    const resolvedAt = new Date().toISOString();
    const before = new Map<string, Approval>();
    patchApprovals(queryClient, chatId, (prev) =>
      prev.map((a) => {
        if (!marked.has(a.id)) return a;
        before.set(a.id, a);
        return { ...a, status, resolvedAt, ...extra };
      }),
    );
    // Told apart by value: the query cache copies what it is given.
    const stillOurs = (a: Approval) => a.status === status && a.resolvedAt === resolvedAt;
    return () => patchApprovals(queryClient, chatId, (prev) => prev.map((a) => (stillOurs(a) ? (before.get(a.id) ?? a) : a)));
  };

  const dropNotActionable = (ids: readonly string[], err: unknown): void => {
    const message = notActionableMessage(err);
    if (chatId) {
      const gone = new Set(ids);
      patchApprovals(queryClient, chatId, (prev) =>
        prev.map((a) =>
          gone.has(a.id)
            ? { ...a, status: ApprovalStatus.CANCELLED, denialReason: message, resolvedAt: new Date().toISOString() }
            : a,
        ),
      );
    }
    onNotActionable?.(message, err);
  };

  const run = async (
    ids: readonly string[],
    status: ApprovalStatus,
    extra: Partial<Approval>,
    call: () => Promise<unknown>,
  ): Promise<void> => {
    const rollback = resolveLocally(ids, status, extra);
    try {
      await call();
    } catch (err) {
      rollback();
      if (onNotActionable && isApprovalNotActionable(err)) dropNotActionable(ids, err);
      throw err;
    } finally {
      void queryClient.invalidateQueries({ queryKey: approvalKeys.all });
    }
  };

  return {
    approve: (requestId, o) =>
      run([requestId], ApprovalStatus.APPROVED, { actionTaken: o?.actionTaken }, () =>
        service().approve({
          requestId,
          actionTaken: o?.actionTaken,
          connectionId: o?.connectionId,
          changeApprovalGrantId: o?.changeApprovalGrantId,
          statusNoticeGrantId: o?.statusNoticeGrantId,
        }),
      ),
    deny: (requestId, o) =>
      run([requestId], ApprovalStatus.DENIED, { denialReason: o?.denialReason, actionTaken: o?.actionTaken }, () =>
        service().deny({ requestId, denialReason: o?.denialReason, actionTaken: o?.actionTaken }),
      ),
    approveMany: (requestIds, o) =>
      run(requestIds, ApprovalStatus.APPROVED, { actionTaken: o?.actionTaken }, () =>
        service().batchApprove({
          requestIds: [...requestIds],
          actionTaken: o?.actionTaken,
          changeApprovalGrants: { ...o?.changeApprovalGrants },
        }),
      ),
    denyMany: (requestIds, o) =>
      run(
        requestIds,
        ApprovalStatus.DENIED,
        { denialReason: o?.denialReason, actionTaken: o?.actionTaken },
        () => service().batchDeny({ requestIds: [...requestIds], denialReason: o?.denialReason, actionTaken: o?.actionTaken }),
      ),
  };
}
