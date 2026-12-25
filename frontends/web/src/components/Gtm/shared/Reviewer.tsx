// Copyright (c) 2026 Reliant Labs

/**
 * Who reviews an item: a member of the org, or no one. Someone who has left
 * counts as no one (GtmItem.reviewer_user_id), and the picker says so. A new
 * reviewer on an approved email sends it back to review.
 */

import { useContext } from "react";

import { useMemberNames } from "@/components/Settings/cloud/orgUsage/useMemberNames";
import { GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { useUpdateItem } from "@/hooks/gtm-service-hooks_gen";
import { orgMembershipAvailable } from "@/services/controlPlane/members";

import { useGtmOrgId } from "./GtmShell";
import { ItemSavedContext } from "./itemSaved";
import { canEdit, isEmailItem } from "./lifecycle";
import { useGtmWriteError } from "./writes";

/** A reviewer's name: "No reviewer" for none, and for one no longer in the org, "Someone who has left"; "…" until the roster is read. */
export function useReviewerName(): (userId: string) => string {
  const orgId = useGtmOrgId();
  const { names, state } = useMemberNames(orgMembershipAvailable ? orgId : "");
  return (userId) => (!userId ? "No reviewer" : (names.get(userId) ?? (state === "complete" ? "Someone who has left" : state === "failed" ? "A member" : "…")));
}

export function ItemReviewer({ item, disabled }: { item: GtmItem; disabled: boolean }) {
  const orgId = useGtmOrgId();
  const { names } = useMemberNames(orgMembershipAvailable ? orgId : "");
  const nameOf = useReviewerName();
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const update = useUpdateItem({ onSuccess: (res) => onSaved(res.item), onError });
  if (!canEdit(item)) return <>{nameOf(item.reviewerUserId)}</>;
  const known = !item.reviewerUserId || names.has(item.reviewerUserId);
  return (
    <>
      <select
        aria-label="Reviewer"
        className="h-9 w-full rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
        value={item.reviewerUserId}
        disabled={disabled || update.isPending}
        onChange={(e) => update.mutate({ orgId, id: item.id, expectedRevision: item.revision, reviewerUserId: e.target.value })}
      >
        <option value="">No reviewer</option>
        {!known && (
          <option value={item.reviewerUserId} disabled>
            {nameOf(item.reviewerUserId)}
          </option>
        )}
        {[...names].map(([id, name]) => (
          <option key={id} value={id}>
            {name}
          </option>
        ))}
      </select>
      {isEmailItem(item) && item.status === GtmItemStatus.APPROVED && <span className="mt-1 block text-xs text-ink-muted">A new reviewer has to approve it again.</span>}
    </>
  );
}
