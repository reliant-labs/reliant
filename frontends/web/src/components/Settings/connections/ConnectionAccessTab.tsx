// Copyright (c) 2026 Reliant Labs

/**
 * A connection's Access tab: who may use it now. Its administrators only.
 *
 *   - Members' agent chats: one switch (SetAttendedAgentAccess), off until an
 *     admin turns it on. On, any member's own agent chat may use it.
 *   - Workflows: each live grant, one workflow at one version: where it is
 *     defined (an account workflow, or a project's file), the version it
 *     binds (`wfc1:3f9a1c…`) and who approved it when. Revoke asks first and
 *     takes effect on the next use; it needs no approval card, since it only
 *     removes power.
 *   - Grant to workflow… opens the grant dialog (GrantWorkflowDialog).
 */

import { useMemo, useState } from "react";
import { Plus } from "lucide-react";
import { toast } from "sonner";

import {
  ownerOrgIdOf,
  shortDigest,
  useConnectionGrants,
  useRevokeConnectionGrant,
  useSetAttendedAgentAccess,
  workflowLabel,
  workflowWhere,
  type ConnectionGrant,
  type WorkflowVersion,
} from "@/hooks/connection-access-queries";
import { connectionErrorMessage, type Connection } from "@/hooks/connection-queries";
import { useProjects } from "@/hooks/project-queries";
import { formatAbsoluteTime } from "@/lib/relativeTime";
import Button from "../../forge-ui/button";
import Card from "../../forge-ui/card";
import ConfirmationDialog from "../../forge-ui/confirmation_dialog";
import ToggleSwitch from "../../forge-ui/toggle_switch";
import { GrantWorkflowDialog } from "./GrantWorkflowDialog";
import { Reveal, revealHiddenText } from "./WorkflowDigestReview";

/** "9 Dec 2026" — the day a version was approved; the full time is in the title. */
export function approvedOn(iso: string): string {
  if (!iso) return "";
  return new Date(iso).toLocaleDateString(undefined, { day: "numeric", month: "short", year: "numeric" });
}

export function ConnectionAccessTab({
  connection,
  connectionName,
  allowedHosts,
  personName,
}: {
  connection: Connection;
  connectionName: string;
  /** The connection's allowed hosts; null while unknown. */
  allowedHosts: readonly string[] | null;
  /** A person's name by user id ("you" for the viewer); undefined when unknown. */
  personName: (userId: string) => string | undefined;
}) {
  const grants = useConnectionGrants(connection);
  const setAttended = useSetAttendedAgentAccess();
  const revoke = useRevokeConnectionGrant();
  const [granting, setGranting] = useState(false);
  const [revoking, setRevoking] = useState<ConnectionGrant | null>(null);
  const { projects } = useProjects();
  const projectName = (id: string) => projects.find((p) => p.id === id)?.name;

  const live = useMemo(() => (grants.data ?? []).filter((g) => !g.revokedAt), [grants.data]);
  const workflows = live.filter((g): g is ConnectionGrant & { principal: { kind: "workflow" } & WorkflowVersion } => g.principal.kind === "workflow");
  const attendedOn = live.some((g) => g.principal.kind === "attended_agent");
  const ownerOrgId = ownerOrgIdOf(connection);

  const toggleAttended = (enabled: boolean) =>
    setAttended.mutate(
      { connectionId: connection.id, enabled, ownerOrgId },
      {
        onSuccess: () => toast.success(enabled ? `Members' agent chats may now use ${connectionName}` : `Members' agent chats may no longer use ${connectionName}`),
        onError: (error) => toast.error("Could not change who may use it", { description: connectionErrorMessage(error) }),
      },
    );

  const confirmRevoke = () => {
    if (!revoking) return;
    const name = revoking.principal.kind === "workflow" ? workflowLabel(revoking.principal) : "the workflow";
    revoke.mutate(
      { connectionId: connection.id, grantId: revoking.id, ownerOrgId },
      {
        onSuccess: () => {
          setRevoking(null);
          toast.success(`${name} may no longer use ${connectionName}`);
        },
        onError: (error) => {
          setRevoking(null);
          toast.error("Could not revoke the grant", { description: connectionErrorMessage(error) });
        },
      },
    );
  };

  if (grants.isLoading) {
    return (
      <p className="text-ui text-muted-foreground" role="status">
        Loading who may use it…
      </p>
    );
  }
  if (grants.isError) {
    return (
      <Card padding="md" role="alert">
        <p className="text-ui font-medium text-foreground">Could not load who may use {connectionName}.</p>
        <p className="mt-1 text-ui text-muted-foreground">{connectionErrorMessage(grants.error)}</p>
        <Button className="mt-3" variant="outline" size="sm" onClick={() => void grants.refetch()}>
          Try again
        </Button>
      </Card>
    );
  }

  const revokingName = revoking?.principal.kind === "workflow" ? revealHiddenText(workflowLabel(revoking.principal)) : "this workflow";
  return (
    <div className="space-y-6" data-testid="connection-access">
      <section aria-labelledby="access-agents" className="space-y-2">
        <h3 id="access-agents" className="text-section text-foreground">
          Agent chats
        </h3>
        <Card padding="md">
          <ToggleSwitch
            checked={attendedOn}
            onChange={toggleAttended}
            disabled={setAttended.isPending}
            label="Members' agent chats may use it"
            description={`A member's own chat with an agent may send requests with ${connectionName}, to its allowed hosts only. Workflows still need a grant of their own.`}
          />
        </Card>
      </section>

      <section aria-labelledby="access-workflows" className="space-y-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <h3 id="access-workflows" className="text-section text-foreground">
            Workflows
          </h3>
          <Button variant="outline" size="sm" leftIcon={<Plus />} onClick={() => setGranting(true)}>
            Grant to workflow…
          </Button>
        </div>
        {workflows.length === 0 ? (
          <Card padding="md" data-testid="access-empty">
            <p className="text-ui text-foreground">No workflow may use {connectionName} yet.</p>
            <p className="mt-1 text-ui text-muted-foreground">
              Grant one here, or approve the request a workflow files when it is refused (Requests).
            </p>
          </Card>
        ) : (
          <Card padding="none">
            <ul className="divide-y divide-border/60" aria-label="Workflows that may use it">
              {workflows.map((grant) => (
                <li key={grant.id} className="flex flex-wrap items-start gap-x-4 gap-y-2 px-4 py-3" data-testid={`grant-${grant.id}`}>
                  <div className="min-w-0 flex-[1_1_16rem] space-y-0.5">
                    <p className="truncate text-ui font-medium text-foreground" title={revealHiddenText(workflowLabel(grant.principal))}>
                      <Reveal text={workflowLabel(grant.principal)} />
                    </p>
                    <p className="truncate text-meta text-muted-foreground" title={revealHiddenText(workflowWhere(grant.principal, projectName))}>
                      <Reveal text={workflowWhere(grant.principal, projectName)} />
                    </p>
                    <p className="text-meta text-muted-foreground">
                      <code className="font-mono text-foreground" title={grant.principal.digest}>
                        {shortDigest(grant.principal.digest)}
                      </code>{" "}
                      <span title={grant.createdAt ? formatAbsoluteTime(grant.createdAt) : undefined}>
                        version approved {approvedOn(grant.createdAt)} by {personName(grant.grantedBy) ?? "an admin"}
                      </span>
                    </p>
                  </div>
                  <Button variant="ghost" size="sm" onClick={() => setRevoking(grant)} aria-label={`Revoke ${workflowLabel(grant.principal)}`}>
                    Revoke
                  </Button>
                </li>
              ))}
            </ul>
          </Card>
        )}
      </section>

      <ConfirmationDialog
        open={!!revoking}
        title={`Revoke ${revokingName}?`}
        description={`${revokingName} stops being able to use ${connectionName} from its next step that needs it. A run that needs it then fails and files a new access request.`}
        confirmLabel="Revoke grant"
        loading={revoke.isPending}
        onCancel={() => setRevoking(null)}
        onConfirm={confirmRevoke}
      />
      <GrantWorkflowDialog
        open={granting}
        onClose={() => setGranting(false)}
        connection={connection}
        connectionName={connectionName}
        allowedHosts={allowedHosts}
        memberName={personName}
      />
    </div>
  );
}
