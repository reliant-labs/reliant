// Copyright (c) 2026 Reliant Labs

/**
 * A connection's Requests tab: the access requests waiting on its
 * administrators, newest first. A workflow refused the connection files one
 * (the run fails at that step and does not wait); so may a person, from the
 * workflow editor. Each names the workflow version, who asked, from which
 * run, and when.
 *
 * Approve opens the same review the grant dialog shows (ApproveRequestDialog):
 * the workflow's definition as it is now, with the steps that use the
 * connection picked out. The server re-computes the digest when it decides and
 * refuses when the workflow changed since the request (GRANT_REQUEST_STALE):
 * approving would grant a version nobody reviewed, and the next run files a
 * new request. The dialog says so, and the list drops the request.
 *
 * Deny answers at once: the next run that needs the connection files again.
 */

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { connectionServiceKeys } from "@/hooks/connection-service-hooks_gen";
import {
  isStaleGrantRequest,
  ownerOrgIdOf,
  shortDigest,
  targetOfVersion,
  useConnectionGrantRequests,
  useDecideConnectionGrantRequest,
  useWorkflowDigestPreview,
  workflowLabel,
  workflowWhere,
  type ConnectionGrantRequest,
  type ConnectionRef,
} from "@/hooks/connection-access-queries";
import { connectionErrorMessage, type Connection } from "@/hooks/connection-queries";
import { useProjects } from "@/hooks/project-queries";
import { formatAbsoluteTime, formatRelativeTime } from "@/lib/relativeTime";
import Button from "../../forge-ui/button";
import Card from "../../forge-ui/card";
import Modal from "../../forge-ui/modal";
import { RunLink } from "./RunLink";
import { WorkflowDigestReview } from "./WorkflowDigestReview";

/** The refusal's words, for the dialog and the chat card. */
export const STALE_REQUEST_MESSAGE =
  "The workflow changed since this request, so approving it would grant a version nobody reviewed. The next run of it files a new request.";

export function ConnectionRequestsTab({
  connection,
  connectionName,
  allowedHosts,
  personName,
}: {
  connection: Connection;
  connectionName: string;
  allowedHosts: readonly string[];
  personName: (userId: string) => string | undefined;
}) {
  const requests = useConnectionGrantRequests(connection);
  const decide = useDecideConnectionGrantRequest();
  const [approving, setApproving] = useState<ConnectionGrantRequest | null>(null);
  const { projects } = useProjects();
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name;

  const deny = (request: ConnectionGrantRequest) =>
    decide.mutate(
      { id: request.id, approve: false, ownerOrgId: ownerOrgIdOf(connection) },
      {
        onSuccess: () => toast.success(`Denied ${workflowLabel(request.workflow)}`),
        onError: (error) => toast.error("Could not deny the request", { description: connectionErrorMessage(error) }),
      },
    );

  if (requests.isLoading) {
    return (
      <p className="text-ui text-muted-foreground" aria-busy="true">
        Loading requests…
      </p>
    );
  }
  if (requests.isError) {
    return (
      <Card padding="md" role="alert">
        <p className="text-ui font-medium text-foreground">Could not load the requests for {connectionName}.</p>
        <p className="mt-1 text-ui text-muted-foreground">{connectionErrorMessage(requests.error)}</p>
        <Button className="mt-3" variant="outline" size="sm" onClick={() => void requests.refetch()}>
          Try again
        </Button>
      </Card>
    );
  }

  const list = requests.data ?? [];
  return (
    <div className="space-y-3" data-testid="connection-requests">
      {list.length === 0 ? (
        <Card padding="md" data-testid="requests-empty">
          <p className="text-ui text-foreground">No requests waiting.</p>
          <p className="mt-1 text-ui text-muted-foreground">
            When a workflow that is not granted {connectionName} tries to use it, the run stops at that step and its request shows here.
          </p>
        </Card>
      ) : (
        <Card padding="none">
          <ul className="divide-y divide-border/60" aria-label="Access requests">
            {list.map((request) => (
              <li key={request.id} className="flex flex-wrap items-start gap-x-4 gap-y-2 px-4 py-3" data-testid={`request-${request.id}`}>
                <div className="min-w-0 flex-[1_1_18rem] space-y-0.5">
                  <p className="truncate text-ui font-medium text-foreground">{workflowLabel(request.workflow)}</p>
                  {request.workflow && <p className="truncate text-meta text-muted-foreground">{workflowWhere(request.workflow, projectName)}</p>}
                  <p className="flex flex-wrap items-center gap-x-1.5 text-meta text-muted-foreground">
                    {request.workflow?.digest && (
                      <code className="font-mono text-foreground" title={request.workflow.digest}>
                        {shortDigest(request.workflow.digest)}
                      </code>
                    )}
                    <span>· asked by {personName(request.requestedBy) ?? "a member"}</span>
                    <span title={request.createdAt ? formatAbsoluteTime(request.createdAt) : undefined}>
                      · {request.createdAt ? formatRelativeTime(request.createdAt) : ""}
                    </span>
                    {request.runId && (
                      <>
                        <span>· run</span>
                        <RunLink runId={request.runId} />
                      </>
                    )}
                  </p>
                </div>
                <div className="flex shrink-0 items-center gap-1.5">
                  <Button variant="ghost" size="sm" onClick={() => deny(request)} disabled={decide.isPending} aria-label={`Deny ${workflowLabel(request.workflow)}`}>
                    Deny
                  </Button>
                  <Button variant="outline" size="sm" onClick={() => setApproving(request)} aria-label={`Review and approve ${workflowLabel(request.workflow)}`}>
                    Approve…
                  </Button>
                </div>
              </li>
            ))}
          </ul>
        </Card>
      )}
      <ApproveRequestDialog
        request={approving}
        onClose={() => setApproving(null)}
        connection={connection}
        connectionName={connectionName}
        allowedHosts={allowedHosts}
        personName={personName}
      />
    </div>
  );
}

/**
 * Approve one access request, after reviewing the workflow as it is now. Also
 * the chat card's Approve (ConnectionGrantCard).
 */
export function ApproveRequestDialog({
  request,
  onClose,
  connection,
  connectionName,
  allowedHosts,
  personName,
  onDecided,
}: {
  request: ConnectionGrantRequest | null;
  onClose: () => void;
  connection: ConnectionRef;
  connectionName: string;
  allowedHosts: readonly string[];
  personName: (userId: string) => string | undefined;
  /** Called once the request is approved, or found stale. */
  onDecided?: (outcome: "approved" | "stale") => void;
}) {
  const queryClient = useQueryClient();
  const decide = useDecideConnectionGrantRequest();
  const [stale, setStale] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const target = request?.workflow ? targetOfVersion(request.workflow) : null;
  const preview = useWorkflowDigestPreview(connection, request ? target : null);
  // The definition now is not the one requested: the server would refuse.
  const changedSince = !!request?.workflow?.digest && !!preview.data?.digest && preview.data.digest !== request.workflow.digest;

  const close = () => {
    setStale(false);
    setError(null);
    onClose();
  };

  const approve = () => {
    if (!request) return;
    setError(null);
    decide.mutate(
      { id: request.id, approve: true, ownerOrgId: ownerOrgIdOf(connection) },
      {
        onSuccess: () => {
          toast.success(`${workflowLabel(request.workflow)} may now use ${connectionName}`);
          onDecided?.("approved");
          close();
        },
        onError: (err) => {
          if (isStaleGrantRequest(err)) {
            setStale(true);
            onDecided?.("stale");
            // The server marked it stale: the pending list no longer holds it.
            void queryClient.invalidateQueries({ queryKey: connectionServiceKeys.all });
            return;
          }
          setError(connectionErrorMessage(err));
        },
      },
    );
  };

  const name = workflowLabel(request?.workflow);
  return (
    <Modal
      open={!!request}
      onClose={close}
      size="lg"
      title={`Approve ${name}?`}
      description={`It may then use ${connectionName} until it is edited or the grant is revoked.`}
      footer={
        stale ? (
          <Button variant="primary" onClick={close}>
            Close
          </Button>
        ) : (
          <>
            <Button variant="ghost" onClick={close} disabled={decide.isPending}>
              Cancel
            </Button>
            <Button
              variant="primary"
              onClick={approve}
              loading={decide.isPending}
              disabled={!target || preview.isLoading || changedSince || !!preview.data?.unavailableReason}
            >
              Approve
            </Button>
          </>
        )
      }
    >
      {request && (
        <div className="space-y-4" data-testid="approve-request">
          {(stale || changedSince) && (
            <p role="alert" className="rounded-md border border-warning-border px-3 py-2 text-ui text-foreground" data-testid="approve-stale">
              {STALE_REQUEST_MESSAGE}
            </p>
          )}
          {error && (
            <p role="alert" className="text-ui text-destructive-ink">
              Could not approve: {error}
            </p>
          )}
          <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-ui">
            <dt className="text-muted-foreground">Asked by</dt>
            <dd className="text-foreground">{personName(request.requestedBy) ?? "A member"}</dd>
            <dt className="text-muted-foreground">Requested</dt>
            <dd className="text-foreground" title={request.createdAt ? formatAbsoluteTime(request.createdAt) : undefined}>
              {request.createdAt ? formatRelativeTime(request.createdAt) : "—"}
              {request.workflow?.digest && (
                <>
                  {" "}
                  for version <code className="font-mono text-code">{shortDigest(request.workflow.digest)}</code>
                </>
              )}
            </dd>
            {request.runId && (
              <>
                <dt className="text-muted-foreground">Run</dt>
                <dd>
                  <RunLink runId={request.runId} />
                </dd>
              </>
            )}
          </dl>
          {target ? (
            <WorkflowDigestReview
              preview={preview.data}
              isLoading={preview.isLoading}
              error={preview.error}
              connectionName={connectionName}
              allowedHosts={allowedHosts}
            />
          ) : (
            <p className="text-ui text-muted-foreground">This request names no workflow that can be read, so it can only be denied.</p>
          )}
        </div>
      )}
    </Modal>
  );
}
