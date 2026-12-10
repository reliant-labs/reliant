// Copyright (c) 2026 Reliant Labs

/**
 * The access request a run filed when a connection refused it, read from the
 * two places it shows: the chat's card (Approval.connection_grant) and the
 * Inbox's item (INBOX_ITEM_KIND_CONNECTION_GRANT_REQUEST). Both become the
 * ConnectionGrantCard's data, so one component decides it, always through
 * the review: never through ApprovalService.Approve, which the server
 * refuses for this card without a reviewed digest.
 */

import { ConnectionGrantCardStatus, type ConnectionGrantWorkflow } from "../gen/reliant/v1/approval_pb";
import type { InboxConnectionGrantRequest } from "../gen/reliant/v1/inbox_pb";
import type { ConnectionGrantCardData } from "../components/Chat/ConnectionGrantCard";
import type { GrantRequestStatus, WorkflowVersion } from "../hooks/connection-access-queries";

/** A request's workflow version, by either generated type (the app's or the SDK's). */
type GrantWorkflowLike = Pick<ConnectionGrantWorkflow, "source" | "workflowId" | "projectId" | "path" | "definitionDigest" | "displayName">;

/** What a card needs of an approval: the card field, by either generated type. */
interface WithGrantCard {
  connectionGrant?: {
    requestId: string;
    connectionId: string;
    connectionName: string;
    orgId: string;
    ownerUserId: string;
    workflow?: GrantWorkflowLike;
    requestedBy: string;
    runId: string;
    requestedAt: string;
    status: number;
  };
}

function workflowOf(w: GrantWorkflowLike | undefined): WorkflowVersion {
  return {
    source: w?.source === "account" || w?.source === "project" ? w.source : "unknown",
    workflowId: w?.workflowId ?? "",
    projectId: w?.projectId ?? "",
    path: w?.path ?? "",
    digest: w?.definitionDigest ?? "",
    displayName: w?.displayName ?? "",
  };
}

function statusOf(status: number): GrantRequestStatus {
  switch (status) {
    case ConnectionGrantCardStatus.PENDING:
      return "pending";
    case ConnectionGrantCardStatus.APPROVED:
      return "approved";
    case ConnectionGrantCardStatus.DENIED:
      return "denied";
    case ConnectionGrantCardStatus.STALE:
      return "stale";
    default:
      // A server that does not say reads as pending: the decision RPC judges the truth.
      return "pending";
  }
}

/** The approval as an access request's card, or undefined when it is not one. */
export function asConnectionGrant(approval: WithGrantCard): ConnectionGrantCardData | undefined {
  const card = approval.connectionGrant;
  if (!card || !card.requestId) return undefined;
  return {
    requestId: card.requestId,
    connectionId: card.connectionId,
    connectionName: card.connectionName,
    orgId: card.orgId,
    ownerUserId: card.ownerUserId,
    workflow: workflowOf(card.workflow),
    requestedBy: card.requestedBy,
    runId: card.runId,
    requestedAt: card.requestedAt,
    status: statusOf(card.status),
  };
}

/**
 * An Inbox item's request as the card's data. The Inbox lists a personal
 * connection's requests to its owner alone, so for one (no org) the viewer
 * is its owner.
 */
export function grantCardFromInbox(item: InboxConnectionGrantRequest, waitingSince: string, viewerId: string | undefined): ConnectionGrantCardData {
  return {
    requestId: item.requestId,
    connectionId: item.connectionId,
    connectionName: item.connectionName,
    orgId: item.orgId,
    ownerUserId: item.orgId ? "" : (viewerId ?? ""),
    workflow: workflowOf(item.workflow),
    requestedBy: item.requestedBy,
    runId: "",
    requestedAt: waitingSince,
    status: "pending",
  };
}
