// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Overview (`/gtm`, the area's landing page): where the org's
 * go-to-market stands and what needs a person, from the list reads alone
 * (ListStrategies, ListCampaigns, ListItems; no backend of its own).
 *
 *   Counts                 strategies by status, active campaigns, posts and
 *                          emails in review, what is scheduled this week
 *                          (Monday to Sunday, local time), and sent emails
 *                          that need a response (to Needs response; from
 *                          the first page of sent items only, "N+" past it,
 *                          and only that card degrades when its read fails).
 *   Awaiting your decision proposed strategies (to Strategies), sent emails
 *                          that need a response and items in review (both
 *                          opened here, in the item's drawer).
 *   What's next            the next five dated posts and emails not yet out.
 *
 * Above them, for an org starting out, the first-run guide (FirstRunGuide).
 */

import { timestampFromDate } from "@bufbuild/protobuf/wkt";
import { ArrowRight, CalendarDays, Compass, Inbox, MailWarning, Radar, SquareKanban } from "lucide-react";
import { useMemo, useState, type ReactNode } from "react";

import Badge from "@/components/forge-ui/badge";
import EmptyState from "@/components/forge-ui/empty_state";
import Link from "@/components/forge-ui/link";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { GtmCampaignStatus, GtmItemStatus, GtmStrategyStatus, type GtmCampaign, type GtmItem, type GtmStrategy } from "@/gen/reliant/v1/gtm_pb";
import { GtmSignalStatus } from "@/gen/reliant/v1/gtm_signals_pb";
import { useListCampaigns, useListItems, useListSignals, useListStrategies } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath, withSearch } from "@/lib/paths";

import { useNeedsResponseFirstPage } from "../Inbox/needsResponse";
import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { ItemDialog, useGtmChannels } from "../shared/ItemDialog";
import { FirstRunGuide } from "./FirstRunGuide";
import { startOfWeek, weekOf } from "./week";
import { CategoryIcon, formatAndChannel, formatWhen, isItemOut, ItemStatusBadge, SourceTag, tsMs } from "../shared/ui";

export function OverviewPage() {
  return (
    <GtmShell page="overview">
      <OverviewView />
    </GtmShell>
  );
}

export { startOfWeek, weekOf } from "./week";

export interface OverviewCounts {
  proposed: number;
  active: number;
  done: number;
  campaignsActive: number;
  inReview: number;
  scheduledThisWeek: number;
}

/** The Overview's numbers. `dated` is every item scheduled from the start of this week on. */
export function overviewCounts(strategies: readonly GtmStrategy[], campaigns: readonly GtmCampaign[], inReview: readonly GtmItem[], dated: readonly GtmItem[], now: Date): OverviewCounts {
  const week = weekOf(now);
  const from = week.from.getTime();
  const to = week.to.getTime();
  const byStatus = (s: GtmStrategyStatus) => strategies.filter((x) => x.status === s).length;
  return {
    proposed: byStatus(GtmStrategyStatus.PROPOSED),
    active: byStatus(GtmStrategyStatus.ACTIVE),
    done: byStatus(GtmStrategyStatus.DONE),
    campaignsActive: campaigns.filter((c) => c.status === GtmCampaignStatus.ACTIVE).length,
    inReview: inReview.length,
    scheduledThisWeek: dated.filter((i) => {
      const at = tsMs(i.scheduledAt);
      return at >= from && at < to;
    }).length,
  };
}

/** The next `n` dated items that will go out, soonest first: not out yet, and not paused. */
export function nextItems(dated: readonly GtmItem[], now: Date, n = 5): GtmItem[] {
  return dated
    .filter((i) => i.scheduledAt && tsMs(i.scheduledAt) >= now.getTime() && !isItemOut(i.status) && i.status !== GtmItemStatus.PAUSED)
    .sort((a, b) => tsMs(a.scheduledAt) - tsMs(b.scheduledAt))
    .slice(0, n);
}

const LIST_LIMIT = 5;

/** A count from a list that stopped at its page: "200+", not 200. */
export function countLabel(n: number, truncated: boolean): string {
  return truncated ? `${n}+` : String(n);
}

export function OverviewView() {
  const orgId = useGtmOrgId();
  // One "now" per mount: the week's start is part of a query key, so it must not move on every render.
  const now = useMemo(() => new Date(), []);
  const weekStart = useMemo(() => timestampFromDate(startOfWeek(now)), [now]);
  const strategiesQ = useListStrategies({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const campaignsQ = useListCampaigns({ orgId, pageSize: 200 }, { enabled: !!orgId });
  const reviewQ = useListItems({ orgId, status: GtmItemStatus.REVIEW, forMe: true, pageSize: 200 }, { enabled: !!orgId });
  const datedQ = useListItems({ orgId, scheduledFrom: weekStart, pageSize: 200 }, { enabled: !!orgId });
  // Its own read, on one page of sent items (needsResponse.ts): the Overview stays up when it fails; only its card says so.
  const needsResponse = useNeedsResponseFirstPage();
  // Only the count of NEW signals: a failed read hides the line, it never fails the page.
  const signalsQ = useListSignals({ orgId, statuses: [GtmSignalStatus.NEW], pageSize: 1 }, { enabled: !!orgId });
  const signalsToReview = Number(signalsQ.data?.newCount ?? 0n);
  const channels = useGtmChannels();
  // The open item's id: the dialog reads the item itself, so it stays current after an edit and once it leaves these lists.
  const [openItemId, setOpenItemId] = useState<string | null>(null);

  const strategies = strategiesQ.data?.strategies ?? [];
  // An API server older than for_me (a rollout) lists everyone's: not the person's, so not shown.
  const reviewUnknown = reviewQ.data?.forMe === false;
  const review = reviewUnknown ? [] : (reviewQ.data?.items ?? []);
  const dated = datedQ.data?.items ?? [];
  const counts = overviewCounts(strategies, campaignsQ.data?.campaigns ?? [], review, dated, now);
  const proposed = strategies.filter((s) => s.status === GtmStrategyStatus.PROPOSED).sort((a, b) => tsMs(b.createdAt) - tsMs(a.createdAt));
  const upcoming = nextItems(dated, now);
  const queries = [strategiesQ, campaignsQ, reviewQ, datedQ];
  const loading = queries.some((q) => q.isPending);
  const failed = queries.some((q) => q.isError);
  const replies = needsResponse.items;
  const repliesLabel = countLabel(replies.length, needsResponse.incomplete);
  const channelOf = (i: GtmItem) => channels.find((c) => c.id === i.channelId);
  const more = (q: { data?: { nextPageToken: string } }) => !!q.data?.nextPageToken;
  const strategiesMore = more(strategiesQ);

  return (
    <div className="space-y-6" data-testid="gtm-overview-page">
      <PageHeader title="Overview" meta={<span>Where your go-to-market stands, and what needs you.</span>} className="" />
      {orgId && <FirstRunGuide orgId={orgId} />}
      {loading ? (
        <SkeletonLoader variant="card" count={2} />
      ) : failed ? (
        <EmptyState title="Couldn't load the overview" description="Something went wrong reading this org's strategies, campaigns or posts." actionLabel="Try again" onAction={() => queries.forEach((q) => void q.refetch())} />
      ) : (
        <>
          <ul className="grid grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-5 [&>li:last-child]:col-span-2 sm:[&>li:last-child]:col-span-1" aria-label="Counts" data-testid="gtm-overview-counts">
            <Stat
              icon={<Compass />}
              label="Active strategies"
              value={countLabel(counts.active, strategiesMore)}
              href={withSearch(gtmPath("strategy"), { tab: "active" })}
              detail={`${countLabel(counts.proposed, strategiesMore)} proposed · ${countLabel(counts.done, strategiesMore)} done`}
            />
            <Stat icon={<SquareKanban />} label="Active campaigns" value={countLabel(counts.campaignsActive, more(campaignsQ))} href={gtmPath("campaigns")} />
            <Stat
              icon={<Inbox />}
              label="In review"
              value={reviewUnknown ? "—" : countLabel(counts.inReview, more(reviewQ))}
              href={gtmPath("review")}
              detail={reviewUnknown ? "Couldn't load. Open the list to try again." : "posts and emails"}
              ariaValue={reviewUnknown ? "couldn't load" : undefined}
            />
            <Stat icon={<CalendarDays />} label="Scheduled this week" value={countLabel(counts.scheduledThisWeek, more(datedQ))} href={gtmPath("calendar")} />
            <Stat
              icon={<MailWarning />}
              label="Needs response"
              value={needsResponse.failed ? "—" : needsResponse.loading ? "…" : repliesLabel}
              href={gtmPath("inbox")}
              detail={needsResponse.failed ? "Couldn't load. Open the list to try again." : "sent emails with a reply"}
              ariaValue={needsResponse.failed ? "couldn't load" : needsResponse.loading ? "loading" : undefined}
            />
          </ul>
          {strategies.length === 0 && (
            <div className="flex flex-wrap items-center justify-between gap-3 rounded-lg border border-border bg-surface p-5" data-testid="gtm-overview-start">
              <div>
                <h2 className="text-base font-semibold text-ink">Start with a strategy</h2>
                <p className="mt-0.5 text-sm text-ink-muted">Pick a proven play from the library, write your own, or ask the agent to propose some.</p>
              </div>
              <Link href={gtmPath("strategy")} className="inline-flex items-center gap-1.5 rounded-sm text-sm font-medium text-ink underline underline-offset-2 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                Go to Strategies
                <ArrowRight className="size-3.5" aria-hidden="true" />
              </Link>
            </div>
          )}
          <div className="grid gap-6 lg:grid-cols-2">
            <Panel title="Awaiting your decision" testId="gtm-overview-decisions">
              {signalsToReview > 0 && (
                <Link href={gtmPath("signals")} className="flex items-center gap-3 border-b border-border px-4 py-3 text-sm font-medium text-ink underline-offset-2 hover:underline" data-testid="gtm-overview-signals">
                  <Radar className="size-4 text-ink-muted" aria-hidden="true" />
                  Signals to review · {signalsToReview}
                </Link>
              )}
              {proposed.length === 0 && review.length === 0 && replies.length === 0 ? (
                signalsToReview > 0 ? null : (
                  <p className="px-4 py-6 text-center text-sm text-ink-muted">
                    {reviewUnknown || needsResponse.failed ? "Couldn't check everything that may be waiting for you." : "Nothing waits for you. Proposals, replies and posts in review show up here."}
                  </p>
                )
              ) : (
                <ul className="divide-y divide-border">
                  {proposed.slice(0, LIST_LIMIT).map((s) => (
                    <li key={s.id} className="flex items-center gap-3 px-4 py-3">
                      <CategoryIcon category={s.category} size="sm" />
                      <div className="min-w-0 flex-1">
                        <Link href={withSearch(gtmPath("strategy"), { strategy: s.id })} className="block truncate text-sm font-medium text-ink underline-offset-2 hover:underline">
                          {s.name}
                        </Link>
                        <span className="text-xs text-ink-muted">Proposed strategy</span>
                      </div>
                      <SourceTag source={s.source} />
                    </li>
                  ))}
                  {proposed.length > LIST_LIMIT && (
                    <li className="px-4 py-2 text-xs">
                      <Link href={withSearch(gtmPath("strategy"), { tab: "proposed" })} className="text-ink-muted underline underline-offset-2 hover:text-ink">
                        All {proposed.length} proposals
                      </Link>
                    </li>
                  )}
                  {replies.slice(0, LIST_LIMIT).map((i) => (
                    <li key={i.id} className="flex items-center gap-3 px-4 py-3">
                      <div className="min-w-0 flex-1">
                        <button type="button" onClick={() => setOpenItemId(i.id)} className="block max-w-full truncate rounded-sm text-left text-sm font-medium text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                          {i.title}
                        </button>
                        <span className="text-xs text-ink-muted">{i.lastInboundAt ? `Reply ${formatWhen(i.lastInboundAt)}` : "Reply received"}</span>
                      </div>
                      <Badge label="Needs response" variant="warning" size="sm" dot />
                    </li>
                  ))}
                  {replies.length > LIST_LIMIT && (
                    <li className="px-4 py-2 text-xs">
                      <Link href={gtmPath("inbox")} className="text-ink-muted underline underline-offset-2 hover:text-ink">
                        All {repliesLabel} emails that need a response
                      </Link>
                    </li>
                  )}
                  {review.slice(0, LIST_LIMIT).map((i) => (
                    <li key={i.id} className="flex items-center gap-3 px-4 py-3">
                      <div className="min-w-0 flex-1">
                        <button type="button" onClick={() => setOpenItemId(i.id)} className="block max-w-full truncate rounded-sm text-left text-sm font-medium text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                          {i.title}
                        </button>
                        <span className="text-xs text-ink-muted">{formatAndChannel(i.format, channelOf(i))}</span>
                      </div>
                      <ItemStatusBadge status={i.status} />
                    </li>
                  ))}
                </ul>
              )}
            </Panel>
            <Panel title="What's next" testId="gtm-overview-next" action={<PanelLink href={gtmPath("calendar")}>Calendar</PanelLink>}>
              {upcoming.length === 0 ? (
                <p className="px-4 py-6 text-center text-sm text-ink-muted">Nothing scheduled. Date a post or email and it shows up here.</p>
              ) : (
                <ol className="divide-y divide-border">
                  {upcoming.map((i) => (
                    <li key={i.id} className="flex items-center gap-3 px-4 py-3">
                      <time className="w-24 shrink-0 text-xs tabular-nums text-ink-muted sm:w-40">{formatWhen(i.scheduledAt)}</time>
                      <div className="min-w-0 flex-1">
                        <button type="button" onClick={() => setOpenItemId(i.id)} className="block max-w-full truncate rounded-sm text-left text-sm font-medium text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
                          {i.title}
                        </button>
                        <span className="text-xs text-ink-muted">{formatAndChannel(i.format, channelOf(i))}</span>
                      </div>
                      <ItemStatusBadge status={i.status} />
                    </li>
                  ))}
                </ol>
              )}
            </Panel>
          </div>
        </>
      )}
      <ItemDialog itemId={openItemId} item={[...replies, ...review, ...dated].find((i) => i.id === openItemId)} onClose={() => setOpenItemId(null)} />
    </div>
  );
}

/** One count. `ariaValue` is what a screen reader hears for a value that is not a number (loading, failed). */
function Stat({ icon, label, value, href, detail, ariaValue }: { icon: ReactNode; label: string; value: string; href: string; detail?: string; ariaValue?: string }) {
  return (
    <li className="rounded-lg border border-border bg-surface transition-colors hover:border-border-strong">
      <Link href={href} aria-label={`${label}: ${ariaValue ?? value}`} className="block h-full rounded-lg p-4 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
        <span className="flex items-center gap-2 text-xs font-medium text-ink-muted [&_svg]:size-3.5" aria-hidden="true">
          {icon}
          {label}
        </span>
        <span className="mt-2 block text-2xl font-semibold tabular-nums text-ink" data-testid={`gtm-overview-count-${label.toLowerCase().replace(/\s+/g, "-")}`}>
          {value}
        </span>
        {detail && <span className="mt-0.5 block text-xs text-ink-muted">{detail}</span>}
      </Link>
    </li>
  );
}

function Panel({ title, testId, action, children }: { title: string; testId: string; action?: ReactNode; children: ReactNode }) {
  return (
    <section aria-label={title} className="min-w-0 rounded-lg border border-border bg-surface" data-testid={testId}>
      <div className="flex items-center justify-between gap-2 border-b border-border px-4 py-3">
        <h2 className="text-sm font-semibold text-ink">{title}</h2>
        {action}
      </div>
      {children}
    </section>
  );
}

function PanelLink({ href, children }: { href: string; children: ReactNode }) {
  return (
    <Link href={href} className="inline-flex items-center gap-1 rounded-sm text-xs text-ink-muted underline-offset-2 hover:text-ink hover:underline focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring">
      {children}
      <ArrowRight className="size-3" aria-hidden="true" />
    </Link>
  );
}
