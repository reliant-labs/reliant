// Copyright (c) 2026 Reliant Labs

/**
 * Who reviews an item: a member of the org, or no one. Someone who has left
 * counts as no one (GtmItem.reviewer_user_id), and the picker says so. A new
 * reviewer on an approved email sends it back to review.
 */

import { UserRoundCheck } from "lucide-react";
import { useContext } from "react";

import Button from "@/components/forge-ui/button";
import { useMemberNames } from "@/components/Settings/cloud/orgUsage/useMemberNames";
import { GtmItemStatus, type GtmItem, type GtmItemCaller } from "@/gen/reliant/v1/gtm_pb";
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

/**
 * Whether the person may approve and send it: any item but an email that is
 * someone else's to review, or no one's (GtmItem.reviewer_user_id). `caller`
 * is GetItem's; until it is read the server still decides.
 */
export const mayRelease = (item: GtmItem, caller: GtmItemCaller | undefined): boolean => !isEmailItem(item) || (!!caller?.userId && (!item.reviewerEnforced || (!!item.reviewerUserId && caller.userId === item.reviewerUserId)));

/**
 * On an email that is not the person's to review: who reviews it, and
 * "Assign to me", with the address it would leave from said first. It only
 * assigns; approving is the next step.
 */
export function AssignToMe({ item, caller }: { item: GtmItem; caller: GtmItemCaller }) {
  const orgId = useGtmOrgId();
  const nameOf = useReviewerName();
  const { names, state } = useMemberNames(orgMembershipAvailable ? orgId : "");
  const none = !item.reviewerUserId || (state === "complete" && !names.has(item.reviewerUserId));
  const onError = useGtmWriteError();
  const onSaved = useContext(ItemSavedContext);
  const update = useUpdateItem({ onSuccess: (res) => onSaved(res.item), onError });
  return (
    <section aria-label="Reviewer" className="rounded-lg border border-border bg-surface-muted p-4" data-testid="gtm-assign-to-me">
      <p className="text-ink">
        {none ? "This email has no reviewer." : `${nameOf(item.reviewerUserId)} reviews this email.`} Only its reviewer approves and sends it.
      </p>
      <p className="mt-1 text-ink-muted">
        {caller.sendsFrom ? (
          <>
            If you take it over, it leaves from <span className="break-all font-medium text-ink">{caller.sendsFrom}</span>.
          </>
        ) : (
          caller.sendsFromProblem
        )}
        {item.status === GtmItemStatus.APPROVED && " It goes back to review, for you to approve."}
      </p>
      <Button
        className="mt-3"
        variant="outline"
        size="sm"
        leftIcon={<UserRoundCheck />}
        loading={update.isPending}
        onClick={() => update.mutate({ orgId, id: item.id, expectedRevision: item.revision, reviewerUserId: caller.userId })}
      >
        Assign to me
      </Button>
    </section>
  );
}
