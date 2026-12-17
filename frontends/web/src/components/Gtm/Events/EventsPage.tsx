// Copyright (c) 2026 Reliant Labs

/**
 * GTM › Events (`/gtm/events`): the conferences and meetups the org may go
 * to, speak at or sponsor, grouped Suggested (the event finder's, no person
 * has looked yet), Upcoming (considering or registered, not over) and Past
 * (attended, followed up, or over). Skipped events are hidden unless the
 * status filter asks for them. Each row has its days, place, placement
 * against the org's location rule, audience fit, CFP deadline and status,
 * and opens the event drawer (EventDialog).
 *
 * Filters are search params (`?status=`, `?placement=`), so a filtered view
 * is a link; `?event=<id>` opens that event's drawer. One read (ListEvents, its largest page): an org's events are
 * tens, not thousands.
 */

import { useNavigate, useSearch } from "@tanstack/react-router";
import { useMemo, useState } from "react";

import EmptyState from "@/components/forge-ui/empty_state";
import PageHeader from "@/components/forge-ui/page_header";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import { GtmEventPlacement, GtmEventStatus, type GtmEvent } from "@/gen/reliant/v1/gtm_events_pb";
import { useListEvents } from "@/hooks/gtm-service-hooks_gen";
import { gtmPath } from "@/lib/paths";

import { GtmShell, useGtmOrgId } from "../shared/GtmShell";
import { EventDialog } from "./EventDialog";
import {
  cfpLabel,
  EVENT_PLACEMENT,
  EVENT_PLACEMENTS,
  EVENT_STATUSES,
  eventDays,
  eventGroup,
  eventPlace,
  eventStatusLabel,
  EventStatusBadge,
  fitLabel,
  localDay,
  PlacementBadge,
  type EventGroup,
} from "./model";

const FILTER =
  "h-8 rounded-md border border-border-strong bg-surface px-2.5 text-sm text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** ListEvents' largest page. */
const EVENTS_PAGE = 200;

const GROUPS: { id: EventGroup; title: string; empty: string }[] = [
  { id: "suggested", title: "Suggested", empty: "No suggestions waiting." },
  { id: "upcoming", title: "Upcoming", empty: "Nothing coming up you are considering or registered for." },
  { id: "past", title: "Past", empty: "No past events yet." },
  { id: "skipped", title: "Skipped", empty: "Nothing skipped." },
];

export function EventsPage() {
  return (
    <GtmShell page="events">
      <EventsView />
    </GtmShell>
  );
}

export function EventsView() {
  const orgId = useGtmOrgId();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as Record<string, unknown>;
  const statusFilter = Number(search.status) || 0;
  const placementFilter = Number(search.placement) || 0;
  const setFilter = (key: "status" | "placement", value: string) =>
    void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, [key]: value || undefined }) } as never);
  const q = useListEvents({ orgId, pageSize: EVENTS_PAGE }, { enabled: !!orgId });
  // `?event=<id>` opens that event's drawer: a digest links an event's
  // "Download .ics" there (the file is made in the browser).
  const [openId, setOpenId] = useState<string | null>(() => (typeof search.event === "string" && search.event ? search.event : null));
  const today = localDay();

  const all = useMemo(() => q.data?.events ?? [], [q.data]);
  const groups = useMemo(() => {
    const rows = all.filter((e) => (!statusFilter || e.status === statusFilter) && (!placementFilter || e.placement === placementFilter));
    const by = new Map<EventGroup, GtmEvent[]>();
    for (const e of rows) {
      const g = eventGroup(e, today);
      by.set(g, [...(by.get(g) ?? []), e]);
    }
    // Past reads newest first; the rest soonest first (ListEvents' order).
    by.set("past", [...(by.get("past") ?? [])].reverse());
    return by;
  }, [all, statusFilter, placementFilter, today]);
  const shown = GROUPS.filter((g) => (g.id === "skipped" ? statusFilter === GtmEventStatus.SKIPPED : !statusFilter || (groups.get(g.id)?.length ?? 0) > 0));

  return (
    <>
      <PageHeader
        title="Events"
        meta={
          <>
            <span>Conferences and meetups to go to, speak at or sponsor.</span>
            <span>GTM never registers or pays: you mark what you did.</span>
          </>
        }
        className=""
      />
      <div className="flex flex-wrap items-center gap-2" role="group" aria-label="Filter events">
        <select aria-label="Status" className={FILTER} value={statusFilter || ""} onChange={(e) => setFilter("status", e.target.value)}>
          <option value="">All but skipped</option>
          {EVENT_STATUSES.map((s) => (
            <option key={s} value={s}>
              {eventStatusLabel(s)}
            </option>
          ))}
        </select>
        <select aria-label="Placement" className={FILTER} value={placementFilter || ""} onChange={(e) => setFilter("placement", e.target.value)}>
          <option value="">Any placement</option>
          {EVENT_PLACEMENTS.map((p: GtmEventPlacement) => (
            <option key={p} value={p}>
              {EVENT_PLACEMENT[p]}
            </option>
          ))}
        </select>
      </div>
      {q.isPending ? (
        <SkeletonLoader variant="card" count={3} />
      ) : q.isError ? (
        <EmptyState title="Couldn't load events" description="Something went wrong reading this org's events." actionLabel="Try again" onAction={() => void q.refetch()} />
      ) : all.length === 0 ? (
        <EmptyState
          title="No events yet"
          description="Set your home area, flagship events and topics in Settings › Events, then enable the event-finder workflow template: it suggests events here every week."
          actionLabel="Open Settings › Events"
          onAction={() => void navigate({ to: gtmPath("settings"), hash: "events" } as never)}
        />
      ) : (
        <div className="space-y-6">
          {shown.map((g) => (
            <section key={g.id} aria-labelledby={`gtm-events-${g.id}`} data-testid={`gtm-events-${g.id}`}>
              <h2 id={`gtm-events-${g.id}`} className="mb-2 text-sm font-medium text-ink-muted">
                {g.title} · {groups.get(g.id)?.length ?? 0}
              </h2>
              {(groups.get(g.id)?.length ?? 0) === 0 ? (
                <p className="text-sm text-ink-muted">{g.empty}</p>
              ) : (
                <ul className="divide-y divide-border-subtle rounded-lg border border-border bg-surface">
                  {groups.get(g.id)!.map((e) => (
                    <EventRow key={e.id} event={e} today={today} onOpen={() => setOpenId(e.id)} />
                  ))}
                </ul>
              )}
            </section>
          ))}
          {q.data?.nextPageToken ? <p className="text-xs text-ink-muted">Showing the first {EVENTS_PAGE} events.</p> : null}
        </div>
      )}
      <EventDialog eventId={openId} event={all.find((e) => e.id === openId)} onClose={() => setOpenId(null)} />
    </>
  );
}

function EventRow({ event, today, onOpen }: { event: GtmEvent; today: string; onOpen: () => void }) {
  const fit = fitLabel(event.audienceFit);
  const cfp = cfpLabel(event.cfpDeadline, today);
  return (
    <li>
      <button
        type="button"
        onClick={onOpen}
        className="group flex w-full flex-wrap items-start justify-between gap-x-4 gap-y-1 px-4 py-3 text-left hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
        data-testid={`gtm-event-${event.id}`}
      >
        <span className="min-w-0 flex-1">
          <span className="block text-sm font-medium text-ink group-hover:underline">{event.name}</span>
          <span className="mt-0.5 flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-ink-muted">
            <span className="tabular-nums">{eventDays(event)}</span>
            <span>{eventPlace(event)}</span>
            {fit ? <span className="tabular-nums">{fit}</span> : null}
            {cfp ? <span>{cfp}</span> : null}
          </span>
        </span>
        <span className="flex shrink-0 items-center gap-2">
          <PlacementBadge placement={event.placement} />
          <EventStatusBadge status={event.status} />
        </span>
      </button>
    </li>
  );
}
