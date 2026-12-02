// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Needs response (`/gtm/inbox`): every sent email whose thread needs a
 * response, across campaigns, newest reply first (needsResponse.ts). A row
 * opens the item's dialog, where its Outcome shows the thread, "Check for
 * replies" (the sender only) and "No response needed"; an item leaves the
 * list once it is dismissed or answered.
 */

import { MailCheck } from "lucide-react";
import { useState } from "react";

import Badge from "@/components/forge-ui/badge";
import EmptyState from "@/components/forge-ui/empty_state";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { useListCampaigns } from "@/hooks/gtm-service-hooks_gen";

import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { ItemDialog, useGtmChannels } from "../shared/ItemDialog";
import { formatAndChannel, formatWhen } from "../shared/ui";
import { INBOX_MAX_PAGES, NEEDS_RESPONSE_PAGE_SIZE, useNeedsResponse } from "./needsResponse";

export function InboxPage() {
  return (
    <GtmShell page="inbox">
      <NeedsResponseView />
    </GtmShell>
  );
}

export function NeedsResponseView() {
  const orgId = useGtmOrgId();
  const list = useNeedsResponse();
  const campaigns = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const channels = useGtmChannels();
  const [openItemId, setOpenItemId] = useState<string | null>(null);
  const campaignName = (id: string) => campaigns.data?.campaigns.find((c) => c.id === id)?.name;

  return (
    <div className="space-y-6" data-testid="gtm-inbox-page">
      <PageHeader title="Needs response" meta={<span>Sent emails with a reply waiting, across campaigns, newest reply first.</span>} className="" />
      {list.loading ? (
        <SkeletonLoader variant="card" count={2} />
      ) : list.failed ? (
        <EmptyState title="Couldn't load replies" description="Something went wrong reading this org's sent emails." actionLabel="Try again" onAction={list.refetch} />
      ) : list.items.length === 0 ? (
        <div className="rounded-lg border border-border bg-surface" data-testid="gtm-inbox-empty">
          <EmptyState
            icon={<MailCheck />}
            title="No replies waiting"
            description="When someone replies to a sent email, it shows up here until someone responds or marks it no response needed."
          />
          {list.incomplete && <IncompleteNote className="px-6 pb-6 text-center" />}
        </div>
      ) : (
        <>
          <ul className="divide-y divide-border rounded-lg border border-border bg-surface" aria-label="Emails that need a response" data-testid="gtm-inbox-list">
            {list.items.map((i) => {
              const campaign = campaignName(i.campaignId);
              return (
                <li key={i.id}>
                  <button
                    type="button"
                    onClick={() => setOpenItemId(i.id)}
                    className="flex w-full flex-col gap-1 px-4 py-3 text-left transition-colors hover:bg-surface-muted focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring sm:flex-row sm:items-center sm:gap-4"
                  >
                    <span className="min-w-0 flex-1">
                      <span className="block truncate text-sm font-medium text-ink">{i.title}</span>
                      <span className="block truncate text-xs text-ink-muted">
                        {[i.emailTo.length ? `To ${i.emailTo.join(", ")}` : null, campaign ?? (i.campaignId ? null : "No campaign"), formatAndChannel(i.format, channels.find((c) => c.id === i.channelId))]
                          .filter(Boolean)
                          .join(" · ")}
                      </span>
                    </span>
                    <span className="flex shrink-0 flex-wrap items-center gap-2">
                      {i.lastInboundAt && <time className="whitespace-nowrap text-xs tabular-nums text-ink-muted">Reply {formatWhen(i.lastInboundAt)}</time>}
                      <span className="whitespace-nowrap">
                        <Badge label="Needs response" variant="warning" size="sm" dot />
                      </span>
                    </span>
                  </button>
                </li>
              );
            })}
          </ul>
          {list.incomplete && <IncompleteNote />}
        </>
      )}
      <ItemDialog itemId={openItemId} item={list.items.find((i) => i.id === openItemId)} onClose={() => setOpenItemId(null)} />
    </div>
  );
}

/** The list stopped at its cap (needsResponse.ts): some that need a response may be past it. */
function IncompleteNote({ className = "" }: { className?: string }) {
  return (
    <p className={`text-xs text-ink-muted ${className}`} role="status" data-testid="gtm-inbox-incomplete">
      Only the newest {INBOX_MAX_PAGES * NEEDS_RESPONSE_PAGE_SIZE} sent emails were read, so some that need a response may be missing.
    </p>
  );
}
