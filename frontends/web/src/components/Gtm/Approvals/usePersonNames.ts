// Copyright (c) 2026 Reliant Labs

import { useMemberNames } from "@/components/Settings/cloud/orgUsage/useMemberNames";
import { orgMembershipAvailable } from "@/services/controlPlane/members";

/**
 * A person's name for a GTM user id (a rule's creator, the approver of
 * record): the org roster's name for that sign-in subject, else the id as
 * it is. With no control plane there is no roster, and ids are shown.
 */
export function usePersonNames(orgId: string): (userId: string) => string {
  const { names } = useMemberNames(orgMembershipAvailable ? orgId : "");
  return (userId: string) => names.get(userId) ?? userId;
}
