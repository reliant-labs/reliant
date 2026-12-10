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
 * connection picked out, previewed as the request's run had it (its
 * `request_id`), so the digest shown is the one approving recomputes. The
 * approval names that reviewed digest; a server that is sent none refuses
 * (`connection_grant_review_required`) and the dialog reads the review again.
 * Approve comes on only once that review is complete
 * and is of the requested version: the preview answered (not loading, not
 * failed), names a digest, and that digest is the request's, and the
 * connection's allowed hosts are known. The server re-computes the digest when
 * it decides and refuses when the workflow changed since the request
 * (`connection_grant_request_stale`): approving would grant a version nobody
 * reviewed, and the next run files a new request. The dialog says so, and the
 * list drops the request.
 *
 * Deny answers at once: the next run that needs the connection files again.
 */

import { useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import { connectionServiceKeys } from "@/hooks/connection-service-hooks_gen";
import {
  countLabel,
  decideRequestOf,
  isReviewRequired,
  isReviewedDigestChanged,
  isStaleGrantRequest,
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
import {
  collapsedDefinitionsMessage,
  refusedStepsMessage,
  Reveal,
  revealHiddenText,
  ReviewFooter,
  useDefinitionsOpen,
  useReviewedDigest,
  WorkflowDigestReview,
} from "./WorkflowDigestReview";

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
  /** The connection's allowed hosts; null while unknown (Approve stays off). */
  allowedHosts: readonly string[] | null;
  personName: (userId: string) => string | undefined;
}) {
  const requests = useConnectionGrantRequests(connection);
  const decide = useDecideConnectionGrantRequest();
  const [approving, setApproving] = useState<ConnectionGrantRequest | null>(null);
  const { projects } = useProjects();
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name;

  const deny = (request: ConnectionGrantRequest) =>
    decide.mutate(
      decideRequestOf({ requestId: request.id, approve: false, connection }),
      {
        onSuccess: () => toast.success(`Denied ${workflowLabel(request.workflow)}`),
        onError: (error) => toast.error("Could not deny the request", { description: connectionErrorMessage(error) }),
      },
    );

  if (requests.isLoading) {
    return (
      <p className="text-ui text-muted-foreground" role="status">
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

  const list = requests.data?.requests ?? [];
  return (
    <div className="space-y-3" data-testid="connection-requests">
      {requests.data?.more && (
        <p className="text-meta text-muted-foreground" role="status">
          Showing the newest {countLabel(list.length, false)} of {countLabel(list.length, true)} requests. Decide these, and the older ones follow.
        </p>
      )}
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
                  <p className="truncate text-ui font-medium text-foreground" title={revealHiddenText(workflowLabel(request.workflow))}>
                    <Reveal text={workflowLabel(request.workflow)} />
                  </p>
                  {request.workflow && (
                    <p className="truncate text-meta text-muted-foreground" title={revealHiddenText(workflowWhere(request.workflow, projectName))}>
                      <Reveal text={workflowWhere(request.workflow, projectName)} />
                    </p>
                  )}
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
  allowedHostsError,
  onDecided,
}: {
  request: ConnectionGrantRequest | null;
  onClose: () => void;
  connection: ConnectionRef;
  connectionName: string;
  /** The connection's allowed hosts; null while unknown (Approve stays off). */
  allowedHosts: readonly string[] | null;
  personName: (userId: string) => string | undefined;
  /** Why the allowed hosts could not be read, when they could not (Approve stays off). */
  allowedHostsError?: unknown;
  /** Called once the request is approved, or found stale. */
  onDecided?: (outcome: "approved" | "stale") => void;
}) {
  const queryClient = useQueryClient();
  const decide = useDecideConnectionGrantRequest();
  const [stale, setStale] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const target = request?.workflow ? targetOfVersion(request.workflow) : null;
  const preview = useWorkflowDigestPreview(connection, request ? target : null, request?.id);
  const review = useReviewedDigest(preview.data?.digest, request?.id ?? "");
  const definitionsOpen = useDefinitionsOpen(preview.data?.definitions);
  const requestedDigest = request?.workflow?.digest ?? "";
  // The definition now is not the one requested: the server would refuse.
  const changedSince = !!requestedDigest && preview.isSuccess && !!preview.data.digest && preview.data.digest !== requestedDigest;
  // Approve only a complete review of exactly the requested version.
  const canApprove =
    !!target &&
    preview.isSuccess &&
    !preview.isFetching &&
    !!preview.data.digest &&
    !preview.data.unavailableReason &&
    !!requestedDigest &&
    preview.data.digest === requestedDigest &&
    !review.changed &&
    allowedHosts !== null;

  const close = () => {
    setStale(false);
    setError(null);
    onClose();
  };

  const approve = () => {
    if (!request) return;
    setError(null);
    decide.mutate(
      decideRequestOf({ requestId: request.id, approve: true, connection, reviewedDigest: review.reviewed ?? undefined }),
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
          if (isReviewedDigestChanged(err)) {
            // Read it again: a version other than the one reviewed is a new review.
            void preview.refetch();
            setError("The workflow changed while you were reviewing it. Its new version is below.");
            return;
          }
          if (isReviewRequired(err)) {
            // The server holds an approval to a review: read it (again) and approve from it.
            void preview.refetch();
            setError("Review the workflow below before approving it.");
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
      title={
        <>
          Approve <Reveal text={name} />?
        </>
      }
      description={`It may then use ${connectionName} until it is edited or the grant is revoked.`}
      footer={
        stale ? (
          <Button variant="primary" onClick={close}>
            Close
          </Button>
        ) : (
          <ReviewFooter
            warning={preview.isSuccess ? refusedStepsMessage(preview.data.references, allowedHosts, connectionName) : null}
            note={preview.isSuccess ? collapsedDefinitionsMessage(definitionsOpen.collapsed) : null}
          >
            <Button variant="ghost" onClick={close} disabled={decide.isPending}>
              Cancel
            </Button>
            <Button variant="primary" onClick={approve} loading={decide.isPending} disabled={!canApprove}>
              Approve
            </Button>
          </ReviewFooter>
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
          {allowedHostsError != null && (
            <p role="alert" className="text-ui text-destructive-ink" data-testid="approve-hosts-error">
              Could not read {connectionName}&apos;s allowed hosts, so this cannot be approved here: {connectionErrorMessage(allowedHostsError)}
            </p>
          )}
          {review.changed && !changedSince && (
            <p role="alert" className="rounded-md border border-warning-border px-3 py-2 text-ui text-foreground" data-testid="approve-changed">
              The workflow changed while you were reviewing it.
            </p>
          )}
          {!requestedDigest && target && (
            <p role="alert" className="rounded-md border border-border px-3 py-2 text-ui text-foreground" data-testid="approve-no-digest">
              This request names no workflow version, so there is nothing to approve. Deny it; the next run files a new one.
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
              definitionsOpen={definitionsOpen}
            />
          ) : (
            <p className="text-ui text-muted-foreground">This request names no workflow that can be read, so it can only be denied.</p>
          )}
        </div>
      )}
    </Modal>
  );
}
