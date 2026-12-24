// Copyright (c) 2026 Reliant Labs

import { useMemberNames } from "@/components/Settings/cloud/orgUsage/useMemberNames";
import { ApprovalStatus, type Approval } from "@/gen/reliant/v1/approval_pb";
import { useActiveOrg } from "@/hooks/useOrgs";
import { useAuthUserId } from "@/lib/auth/use-auth";
import { orgMembershipAvailable } from "@/services/controlPlane/members";

/**
 * Who decided an approval, when it was a person other than the viewer:
 * "Approved by Ada" or "Denied by Ada" (Approval.decidedBy). The viewer's own
 * decisions, the system's (expired, cancelled) and an approval with no
 * recorded decider say nothing.
 */
export function ApprovalDecidedBy({ approval }: { approval?: Approval }) {
  const viewer = useAuthUserId();
  const by = approval?.decidedBy;
  if (!approval || !by || by === viewer) return null;
  if (approval.status !== ApprovalStatus.APPROVED && approval.status !== ApprovalStatus.DENIED) return null;
  return <DecidedByLine userId={by} denied={approval.status === ApprovalStatus.DENIED} />;
}

/** The line itself, reading the org roster for the decider's name only when there is one to show. */
function DecidedByLine({ userId, denied }: { userId: string; denied: boolean }) {
  const { active } = useActiveOrg();
  const { names } = useMemberNames(orgMembershipAvailable && active ? active.id : "");
  const name = names.get(userId);
  return (
    <p className="ml-6 text-meta text-muted-foreground" data-testid="approval-decided-by" title={name ? undefined : userId}>
      {denied ? "Denied" : "Approved"} by {name ?? "another person"}
    </p>
  );
}
