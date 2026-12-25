// Copyright (c) 2026 Reliant Labs

/**
 * GTM › In review (`/gtm/review`): every post and email waiting for a
 * person's review, across campaigns, newest first, and above them the emails
 * whose send has an unknown outcome, frozen until a person says whether they
 * went out. Together they are the nav row's number
 * (GetGtmAttention in_review + sends_in_doubt): the person's own to review,
 * or everyone's (ShowFilter). A row opens the item's dialog,
 * where each is settled.
 */

import { ClipboardCheck } from "lucide-react";
import { useState } from "react";

import Badge from "@/components/forge-ui/badge";
import EmptyState from "@/components/forge-ui/empty_state";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { GtmItemStatus, type GtmItem } from "@/gen/reliant/v1/gtm_pb";
import { useListCampaigns } from "@/hooks/gtm-service-hooks_gen";

import { useAllItems } from "../shared/allItems";
import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { ItemDialog, useGtmChannels } from "../shared/ItemDialog";
import { useReviewerName } from "../shared/Reviewer";
import { ShowFilter, useForMe } from "../shared/ShowFilter";
import { formatAndChannel, formatWhen, ItemStatusBadge } from "../shared/ui";

const PAGE_SIZE = 200;

export function ReviewPage() {
  return (
    <GtmShell page="review">
      <ReviewView />
    </GtmShell>
  );
}

export function ReviewView() {
  const orgId = useGtmOrgId();
  const forMe = useForMe();
  const reviewerName = useReviewerName();
  const review = useAllItems({ status: GtmItemStatus.REVIEW, forMe, pageSize: PAGE_SIZE });
  const doubt = useAllItems({ sendInDoubt: true, forMe, pageSize: PAGE_SIZE });
  const campaigns = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const channels = useGtmChannels();
  const [openItemId, setOpenItemId] = useState<string | null>(null);

  const detail = (i: GtmItem) =>
    [
      i.emailTo.length ? `To ${i.emailTo.join(", ")}` : null,
      campaigns.data?.campaigns.find((c) => c.id === i.campaignId)?.name ?? (i.campaignId ? null : "No campaign"),
      formatAndChannel(i.format, channels.find((c) => c.id === i.channelId)),
      forMe ? null : i.reviewerUserId ? `Reviewer: ${reviewerName(i.reviewerUserId)}` : "No reviewer",
    ]
      .filter(Boolean)
      .join(" · ");
  const row = (i: GtmItem) => (
    <li key={i.id}>
      <button
        type="button"
        onClick={() => setOpenItemId(i.id)}
        className="flex w-full flex-col gap-1 px-4 py-3 text-left transition-colors hover:bg-surface-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring sm:flex-row sm:items-center sm:gap-4"
      >
        <span className="min-w-0 flex-1">
          <span className="block truncate text-sm font-medium text-ink">{i.title}</span>
          <span className="block truncate text-xs text-ink-muted">{detail(i)}</span>
        </span>
        <span className="flex shrink-0 flex-wrap items-center gap-2">
          {i.createdAt && <time className="whitespace-nowrap text-xs tabular-nums text-ink-muted">Added {formatWhen(i.createdAt)}</time>}
          {i.status === GtmItemStatus.REVIEW ? <ItemStatusBadge status={i.status} /> : <Badge label="Send in doubt" variant="warning" size="sm" dot />}
        </span>
      </button>
    </li>
  );

  return (
    <div className="space-y-6" data-testid="gtm-review-page">
      <PageHeader title="In review" meta={<span>Posts and emails waiting for someone to approve them or send them back, across campaigns.</span>} className="" />
      <ShowFilter />
      {review.loading || doubt.loading ? (
        <SkeletonLoader variant="card" count={2} />
      ) : review.failed || doubt.failed ? (
        <EmptyState
          title="Couldn't load what's in review"
          description="Something went wrong reading this org's posts and emails."
          actionLabel="Try again"
          onAction={() => {
            review.refetch();
            doubt.refetch();
          }}
        />
      ) : review.items.length + doubt.items.length === 0 ? (
        <div className="rounded-lg border border-border bg-surface" data-testid="gtm-review-empty">
          <EmptyState icon={<ClipboardCheck />} title={forMe ? "Nothing for you to review" : "Nothing to review"} description="When a post or an email is sent for review, it shows up here until someone approves it or sends it back to draft." />
        </div>
      ) : (
        <>
          {doubt.items.length > 0 && (
            <section aria-labelledby="gtm-review-doubt" className="space-y-2">
              <h2 id="gtm-review-doubt" className="text-sm font-semibold text-ink">
                Did these go out?
              </h2>
              <p className="text-sm text-ink-muted">Sending started and we don&apos;t know how it ended. Check Gmail, then open each one and say whether it was sent.</p>
              <ul className="divide-y divide-border rounded-lg border border-border bg-surface" aria-label="Emails that may not have gone out">
                {doubt.items.map(row)}
              </ul>
            </section>
          )}
          {review.items.length > 0 && (
            <ul className="divide-y divide-border rounded-lg border border-border bg-surface" aria-label="Posts and emails in review" data-testid="gtm-review-list">
              {review.items.map(row)}
            </ul>
          )}
        </>
      )}
      <ItemDialog itemId={openItemId} item={[...review.items, ...doubt.items].find((i) => i.id === openItemId)} onClose={() => setOpenItemId(null)} />
    </div>
  );
}
