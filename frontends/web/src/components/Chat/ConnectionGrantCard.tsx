// Copyright (c) 2026 Reliant Labs

/**
 * The chat card a run leaves when a connection refused it: the workflow is
 * not granted the connection, so the run stopped at that step (it does not
 * wait) and filed an access request. The card says so: "Waiting for an org
 * admin to grant Attio to this workflow."
 *
 * It is informational for everyone but the people who may decide the
 * request: an owner or admin of the CONNECTION's organization (never the
 * chat's owner as such), or the owner of a personal connection. For them it
 * carries Approve, which opens the same review as Settings (the workflow's
 * definition now, with the steps that use the connection picked out), and
 * Deny. Both are DecideConnectionGrantRequest, which the server allows only to
 * those people, acting as themselves; an agent never decides one. When the
 * workflow changed since the request, approving is refused and the card says
 * the next run files a new request.
 *
 * Its data is the access request the run filed (ConnectionGrantCardData):
 * from the chat's approval (Approval.connection_grant, lib/connectionGrant.ts
 * asConnectionGrant) or from the Inbox's item for the same request. Approve
 * always goes through the review, previewed with the request's id, and sends
 * the reviewed digest; the card never calls ApprovalService.Approve, which the
 * server refuses for it without one.
 */

import { useEffect, useRef, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { KeyRound } from "lucide-react";
import { toast } from "sonner";

import {
  decideRequestOf,
  isPersonSession,
  shortDigest,
  useConnectionAccessDetail,
  useDecideConnectionGrantRequest,
  workflowLabel,
  type ConnectionGrantRequest,
  type ConnectionRef,
  type GrantRequestStatus,
  type WorkflowVersion,
} from "../../hooks/connection-access-queries";
import { connectionErrorMessage } from "../../hooks/connection-queries";
import { useActiveOrg } from "../../hooks/useOrgs";
import { useAuthIdentity } from "../../lib/auth/use-auth";
import { canAdministerMembers } from "../../services/controlPlane/members";
import { usePersonName } from "../Settings/connections/ConnectionDetailDrawer";
import { ApproveRequestDialog, STALE_REQUEST_MESSAGE } from "../Settings/connections/ConnectionRequestsTab";
import { Reveal } from "../Settings/connections/WorkflowDigestReview";
import Button from "../forge-ui/button";
import { approvalServiceKeys } from "../../hooks/approval-service-hooks_gen";

/** The access request a `connection_grant` card is about. */
export interface ConnectionGrantCardData {
  /** The access request (ConnectionGrantRequest.id) the decision answers. */
  requestId: string;
  connectionId: string;
  /** The connection's name ("Attio"). */
  connectionName: string;
  /** The connection's organization; "" for a personal connection. */
  orgId: string;
  /** The owner of a personal connection (who decides it); "" for an org's. */
  ownerUserId: string;
  /** The workflow version that was refused. */
  workflow: WorkflowVersion;
  /** The person whose run asked. */
  requestedBy: string;
  runId: string;
  /** RFC 3339. */
  requestedAt: string;
  /** Where the request stands now. */
  status: GrantRequestStatus;
}

export function ConnectionGrantCard({
  data,
  variant = "chat",
  onDecided,
}: {
  data: ConnectionGrantCardData;
  /** "chat": the refused run's chat, which waits on an admin; "inbox": the admin's own list, which asks them. */
  variant?: "chat" | "inbox";
  /** Called once the request is decided here (approved, denied, or found stale). */
  onDecided?: (outcome: "approved" | "denied" | "stale") => void;
}) {
  const { orgs, activeOrgId } = useActiveOrg();
  const identity = useAuthIdentity();
  const me = identity?.id;
  const org = data.orgId ? orgs.find((o) => o.id === data.orgId) : undefined;
  // Who may decide: a person (never an API-key session) who is an admin of the
  // connection's org, or a personal connection's owner.
  const canDecide = isPersonSession(identity) && (data.orgId ? !!org && canAdministerMembers(org.role) : !!me && me === data.ownerUserId);
  const connection: ConnectionRef = { id: data.connectionId, ownerKind: data.orgId ? "org" : "user", orgId: data.orgId };
  const [decided, setDecided] = useState<GrantRequestStatus | null>(null);
  const [approving, setApproving] = useState(false);
  const decide = useDecideConnectionGrantRequest();
  const detail = useConnectionAccessDetail(connection, approving);
  // A personal connection's owner is named from the active organization's members.
  const personName = usePersonName(data.orgId || activeOrgId || undefined);
  const ownerName = data.orgId ? undefined : personName(data.ownerUserId);
  const status = decided ?? data.status;
  const name = workflowLabel(data.workflow);
  const orgName = org?.name ?? "the organization";

  const request: ConnectionGrantRequest = {
    id: data.requestId,
    connectionId: data.connectionId,
    workflow: data.workflow,
    requestedBy: data.requestedBy,
    runId: data.runId,
    status: data.status,
    createdAt: data.requestedAt,
  };

  const deny = () =>
    decide.mutate(
      decideRequestOf({ requestId: data.requestId, approve: false, connection }),
      {
        onSuccess: () => {
          setDecided("denied");
          onDecided?.("denied");
        },
        onError: (error) => toast.error("Could not deny the request", { description: connectionErrorMessage(error) }),
      },
    );

  const lead =
    status === "approved"
      ? `${data.connectionName} is granted to this workflow. Its next run may use it.`
      : status === "denied"
        ? `Access to ${data.connectionName} was denied for this workflow.`
        : status === "stale"
          ? STALE_REQUEST_MESSAGE
          : variant === "inbox"
            ? <><Reveal text={name} /> was refused {data.connectionName} and asks to use it.</>
            : data.orgId
              ? `Waiting for an org admin to grant ${data.connectionName} to this workflow.`
              : ownerName === "you"
                ? `Waiting for you, its owner, to grant ${data.connectionName} to this workflow.`
                : ownerName
                  ? `Waiting for ${ownerName}, who owns ${data.connectionName}, to grant it to this workflow.`
                  : `Waiting for the owner of ${data.connectionName} to grant it to this workflow.`;

  return (
    <div className="rounded-lg border border-border bg-card px-4 py-3" data-testid={`connection-grant-card-${data.requestId}`} role="group" aria-label={`Access to ${data.connectionName}`}>
      <div className="flex items-start gap-3">
        <KeyRound className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <div className="min-w-0 flex-1 space-y-1">
          <p className="text-ui text-foreground">{lead}</p>
          <p className="text-meta text-muted-foreground">
            <Reveal text={name} />
            {data.workflow.digest && (
              <>
                {" · version "}
                <code className="font-mono" title={data.workflow.digest}>
                  {shortDigest(data.workflow.digest)}
                </code>
              </>
            )}
            {variant === "inbox" && data.requestedBy && ` · asked by ${personName(data.requestedBy) ?? "a member"}`}
          </p>
          {status === "pending" && !canDecide && (
            <p className="text-meta text-muted-foreground">
              {data.orgId ? `An owner or admin of ${orgName}` : ownerName ? `${ownerName}, its owner,` : "Its owner"} decides it in Settings, Integrations, on{" "}
              {data.connectionName}&apos;s Requests tab. The run stopped at that step; run it again once access is granted.
            </p>
          )}
        </div>
      </div>
      {status === "pending" && canDecide && (
        <div className="mt-3 flex flex-wrap justify-end gap-2">
          <Button variant="ghost" size="sm" onClick={deny} loading={decide.isPending}>
            Deny
          </Button>
          <Button variant="primary" size="sm" onClick={() => setApproving(true)}>
            Review and approve
          </Button>
        </div>
      )}
      {canDecide && (
        <ApproveRequestDialog
          request={approving ? request : null}
          onClose={() => setApproving(false)}
          connection={connection}
          connectionName={data.connectionName}
          allowedHosts={detail.data?.allowedHosts ?? null}
          allowedHostsError={detail.isError ? detail.error : undefined}
          personName={personName}
          onDecided={(outcome) => {
            setDecided(outcome);
            onDecided?.(outcome);
          }}
        />
      )}
    </div>
  );
}

/**
 * An access request's card that arrived without its fields (an older server's
 * stream announces a card by its entity id, title and type): informational
 * only, with no Approve, while the chat's approvals list is read again, once,
 * to bring the full card. It reads as the approval's title's first line, the
 * server's sentence, which names who decides (an org's admins, or a personal
 * connection's owner); this card has nothing else to tell them apart by.
 */
export function ConnectionGrantCardPlaceholder({ chatId, approvalId, title }: { chatId: string; approvalId: string; title?: string }) {
  const lead = title?.split("\n")[0]?.trim() || "An access request is waiting for a decision.";
  const queryClient = useQueryClient();
  const asked = useRef(false);
  useEffect(() => {
    if (asked.current) return;
    asked.current = true;
    void queryClient.invalidateQueries({ queryKey: approvalServiceKeys.listApprovalsByChat({ chatId }) });
  }, [queryClient, chatId]);
  return (
    <div className="rounded-lg border border-border bg-card px-4 py-3" data-testid={`connection-grant-placeholder-${approvalId}`} role="status">
      <div className="flex items-start gap-3">
        <KeyRound className="mt-0.5 size-4 shrink-0 text-muted-foreground" aria-hidden="true" />
        <p className="text-ui text-foreground">
          <Reveal text={lead} />
        </p>
      </div>
    </div>
  );
}
