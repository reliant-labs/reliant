// Copyright (c) 2026 Reliant Labs

/**
 * shop's status page, in the story's words (shopStory.ts): prod declares a
 * page (Storefront, Checkout, Order tracking); dev and staging declare none,
 * so they show the opt-in empty state.
 *
 * The incident is the story's one: v1.8.3's payment retry fails some charges
 * in prod. The probes cannot see it (checkout's health check answers), so
 * maya opened a status incident and overrode Checkout to Degraded; she
 * published Investigating, then Identified, and the on-call agent has drafted
 * the next update for a person to publish. A resolved incident from last
 * week shows the rest of an update's life: one update hidden with a reason,
 * one draft discarded.
 *
 * Two maintenance windows, on the pack clock: jon's move of order tracking
 * to a new database is in progress (published, its uptime alerts silenced),
 * so Order tracking shows as under maintenance; and the on-call agent has
 * scheduled tomorrow night's storefront search rebuild, a draft waiting for
 * a person to publish it.
 *
 * The page is PUBLIC (the publication, publicationOf): maya published it
 * three weeks ago, Reliant last wrote it two minutes ago, and it answers at
 * status.shop.example.com (bound to prod's @status) and at its platform
 * address. The overlays (overlays/statusPage.ts) show it private, with its
 * last update failed, and a publish refused by the free page limit.
 * PreviewStatusPage answers the page in forge's markup (statusPageHtml.ts).
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import {
  GetStatusPageResponseSchema,
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentSchema,
  StatusIncidentStatus,
  StatusMaintenanceSchema,
  StatusMaintenanceStatus,
  StatusPagePublicationSchema,
  StatusPageVisibility,
  StatusUpdateState,
  type GetStatusPageResponse,
  type StatusIncident,
  type StatusMaintenance,
  type StatusPagePublication,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";

import { DAY, DEMO_INCIDENT, DEMO_ORG, demoPerson, HOUR, incidentStartMs, MINUTE } from "../shopStory";
import { renderPreviewPage, type PreviewComponent, type PreviewDay, type PreviewIncident, type PreviewMaintenance, type PreviewState } from "./statusPageHtml";

/** The page's custom domain (prod's @status binding, handlers/console.ts DEMO_DOMAINS) and its platform address. */
export const STATUS_PAGE_DOMAIN = "status.shop.example.com";
export const STATUS_PAGE_HOST = "shop-prod-status-4q7k2m.sites.reliantlabs.dev";

/** How the page's publication reads: as the story has it, or as an overlay puts it. */
/**
 * prod's publication: public (the story), never published, its last pass
 * failed, unpublished a moment ago with its files still served
 * (going-offline), or not answered at all, as an older control plane
 * (older-control-plane).
 */
export type ShopPublication = "public" | "private" | "failed-update" | "going-offline" | "older-control-plane";

/** prod's publication at `now`, as `kind` puts it; undefined for an older control plane. */
export function publicationOf(now: number, kind: ShopPublication = "public"): StatusPagePublication | undefined {
  if (kind === "older-control-plane") return undefined;
  if (kind === "private") {
    return create(StatusPagePublicationSchema, { visibility: StatusPageVisibility.PRIVATE, revision: 0n, publishingAvailable: true });
  }
  if (kind === "going-offline") {
    // Unpublished 40 seconds ago: the page is private, and its files (last written 3 minutes ago) are still served until the publisher's next pass.
    return create(StatusPagePublicationSchema, {
      visibility: StatusPageVisibility.PRIVATE,
      hostname: STATUS_PAGE_HOST,
      customHostnames: [STATUS_PAGE_DOMAIN],
      revision: 5n,
      lastWrittenAt: ts(now - 3 * MINUTE),
      publishingAvailable: true,
    });
  }
  const failed = kind === "failed-update";
  return create(StatusPagePublicationSchema, {
    visibility: StatusPageVisibility.PUBLIC,
    url: `https://${STATUS_PAGE_HOST}/`,
    hostname: STATUS_PAGE_HOST,
    customHostnames: [STATUS_PAGE_DOMAIN],
    publishedAt: ts(now - 21 * DAY),
    publishedBy: maya.id,
    revision: 4n,
    // A failed pass keeps the last good page: it was written 8 minutes ago, and ages into "Status unavailable" in 4.
    lastWrittenAt: ts(now - (failed ? 8 : 2) * MINUTE),
    lastError: failed ? "writing the page to static hosting failed; it is retried automatically" : "",
    publishingAvailable: true,
  });
}

/** The environment whose release declares a status page. */
export const STATUS_PAGE_ENV = DEMO_INCIDENT.envId;

const maya = demoPerson("maya")!;
const jon = demoPerson("jon")!;

const ts = (ms: number) => timestampFromMs(Math.round(ms));

type UpdateInit = Partial<Omit<StatusUpdate, "$typeName">> & { id: string; status: StatusIncidentStatus; body: string; state: StatusUpdateState; at: number };

function update(incidentId: string, { at, ...init }: UpdateInit) {
  return {
    incidentId,
    authorKind: "person",
    authorId: maya.id,
    authorEmail: maya.email,
    createdAt: ts(at),
    updatedAt: ts(at),
    ...(init.state === StatusUpdateState.PUBLISHED ? { publishedAt: ts(at), publishedBy: init.authorEmail ?? maya.email } : {}),
    ...init,
  };
}

/** The open incident: the story's, posted about by maya, with an agent's draft waiting. */
function openIncident(now: number, envId: string): StatusIncident {
  const id = "si-checkout-failing";
  const started = incidentStartMs(now) + 4 * MINUTE;
  return create(StatusIncidentSchema, {
    id,
    orgId: DEMO_ORG,
    environmentId: envId,
    title: "Some checkouts are failing",
    impact: StatusIncidentImpact.MAJOR,
    status: StatusIncidentStatus.IDENTIFIED,
    components: [{ componentId: "checkout", overrideState: StatusComponentState.DEGRADED, overrideSetAt: ts(now - 31 * MINUTE), overrideSetBy: maya.email }],
    startedAt: ts(started),
    publishedAt: ts(now - 31 * MINUTE),
    public: true,
    revision: 5n,
    createdAt: ts(now - 33 * MINUTE),
    updatedAt: ts(now - 3 * MINUTE),
    createdByKind: "person",
    createdBy: maya.email,
    alertFingerprint: DEMO_INCIDENT.alert,
    updates: [
      update(id, {
        id: "su-checkout-1",
        status: StatusIncidentStatus.INVESTIGATING,
        state: StatusUpdateState.PUBLISHED,
        at: now - 31 * MINUTE,
        body: "Some people can't complete checkout: their payment doesn't go through. We're looking into it.\n\nYour card is not charged when checkout fails.",
      }),
      update(id, {
        id: "su-checkout-2",
        status: StatusIncidentStatus.IDENTIFIED,
        state: StatusUpdateState.PUBLISHED,
        at: now - 14 * MINUTE,
        body: "We found the cause: a change we made today retries slow payments and runs out of time. A fix is being prepared.",
      }),
      update(id, {
        id: "su-checkout-3",
        status: StatusIncidentStatus.MONITORING,
        state: StatusUpdateState.DRAFT,
        at: now - 3 * MINUTE,
        authorKind: "agent",
        authorId: "tok-autopilot",
        authorEmail: "",
        body: "A fix is rolling out now and checkouts are recovering. If yours failed, please try again; you were not charged.",
      }),
    ],
  });
}

/** Last week's: resolved, with one update hidden and one draft discarded. */
function resolvedIncident(now: number, envId: string): StatusIncident {
  const id = "si-order-emails";
  const started = now - 9 * DAY;
  return create(StatusIncidentSchema, {
    id,
    orgId: DEMO_ORG,
    environmentId: envId,
    title: "Order confirmation emails were delayed",
    impact: StatusIncidentImpact.MINOR,
    status: StatusIncidentStatus.RESOLVED,
    components: [{ componentId: "order-tracking" }],
    startedAt: ts(started),
    publishedAt: ts(started + 12 * MINUTE),
    resolvedAt: ts(started + 95 * MINUTE),
    public: true,
    revision: 7n,
    createdAt: ts(started + 10 * MINUTE),
    updatedAt: ts(started + 2 * DAY),
    createdByKind: "person",
    createdBy: jon.email,
    updates: [
      update(id, {
        id: "su-emails-1",
        status: StatusIncidentStatus.INVESTIGATING,
        state: StatusUpdateState.PUBLISHED,
        at: started + 12 * MINUTE,
        authorId: jon.id,
        authorEmail: jon.email,
        body: "Order confirmation emails are arriving late. Your orders are placed and being prepared.",
      }),
      update(id, {
        id: "su-emails-2",
        status: StatusIncidentStatus.IDENTIFIED,
        state: StatusUpdateState.PUBLISHED,
        at: started + 40 * MINUTE,
        authorId: jon.id,
        authorEmail: jon.email,
        hiddenAt: ts(started + 45 * MINUTE),
        hiddenBy: jon.email,
        hiddenReason: "Named the internal mail relay; restated in the next update.",
        body: "The queue on mail-relay-2.internal is backed up.",
      }),
      update(id, {
        id: "su-emails-3",
        status: StatusIncidentStatus.MONITORING,
        state: StatusUpdateState.DISCARDED,
        at: started + 50 * MINUTE,
        authorKind: "agent",
        authorId: "tok-autopilot",
        authorEmail: "",
        discardedAt: ts(started + 52 * MINUTE),
        discardedBy: jon.email,
        body: "Emails are flowing again.",
      }),
      update(id, {
        id: "su-emails-4",
        status: StatusIncidentStatus.IDENTIFIED,
        state: StatusUpdateState.PUBLISHED,
        at: started + 55 * MINUTE,
        authorId: jon.id,
        authorEmail: jon.email,
        body: "Our email provider was slow to accept messages. We're sending the delayed emails now.",
      }),
      update(id, {
        id: "su-emails-5",
        status: StatusIncidentStatus.RESOLVED,
        state: StatusUpdateState.PUBLISHED,
        at: started + 95 * MINUTE,
        authorId: jon.id,
        authorEmail: jon.email,
        body: "Every delayed email has been sent, and new ones arrive on time.",
      }),
    ],
  });
}

/** In progress: jon moves order tracking to a new database, published two days ahead, its alerts silenced. */
function runningMaintenance(now: number, envId: string): StatusMaintenance {
  const id = "sm-order-tracking-db";
  const starts = now - 40 * MINUTE;
  const announced = starts - 2 * DAY;
  const maintenanceUpdate = (init: { id: string; maintenanceStatus: StatusMaintenanceStatus; at: number; body: string }) => ({
    id: init.id,
    maintenanceId: id,
    maintenanceStatus: init.maintenanceStatus,
    body: init.body,
    state: StatusUpdateState.PUBLISHED,
    authorKind: "person",
    authorId: jon.id,
    authorEmail: jon.email,
    createdAt: ts(init.at),
    updatedAt: ts(init.at),
    publishedAt: ts(init.at),
    publishedBy: jon.email,
  });
  return create(StatusMaintenanceSchema, {
    id,
    orgId: DEMO_ORG,
    environmentId: envId,
    title: "Moving order tracking to a new database",
    componentIds: ["order-tracking"],
    startsAt: ts(starts),
    endsAt: ts(starts + 2 * HOUR),
    status: StatusMaintenanceStatus.IN_PROGRESS,
    publishedAt: ts(announced),
    public: true,
    revision: 3n,
    createdAt: ts(announced - 20 * MINUTE),
    updatedAt: ts(starts),
    createdByKind: "person",
    createdBy: jon.email,
    silenceAlerts: true,
    silenceId: "6f2b1c0e-4d1a-4a57-9b4e-sil-order-db",
    updates: [
      maintenanceUpdate({
        id: "smu-order-db-1",
        maintenanceStatus: StatusMaintenanceStatus.SCHEDULED,
        at: announced,
        body: "We're moving order tracking to a new database. While we do, order status pages may show the status from a few minutes earlier.\n\nPlacing orders and paying are not affected.",
      }),
      maintenanceUpdate({
        id: "smu-order-db-2",
        maintenanceStatus: StatusMaintenanceStatus.IN_PROGRESS,
        at: starts,
        body: "The move has started. Order status may lag by a few minutes until it is done.",
      }),
    ],
  });
}

/** Scheduled: the on-call agent drafted tomorrow night's search rebuild; nobody has published it yet. */
function scheduledMaintenance(now: number, envId: string): StatusMaintenance {
  const id = "sm-search-rebuild";
  // Tomorrow night, 02:00 UTC: quiet hours, more than a day ahead.
  const starts = Math.floor(now / DAY) * DAY + 2 * DAY + 2 * HOUR;
  return create(StatusMaintenanceSchema, {
    id,
    orgId: DEMO_ORG,
    environmentId: envId,
    title: "Rebuilding the storefront search index",
    componentIds: ["storefront"],
    startsAt: ts(starts),
    endsAt: ts(starts + HOUR),
    status: StatusMaintenanceStatus.SCHEDULED,
    revision: 1n,
    createdAt: ts(now - 25 * MINUTE),
    updatedAt: ts(now - 25 * MINUTE),
    createdByKind: "agent",
    createdBy: "tok-autopilot",
    silenceAlerts: true,
    updates: [
      {
        id: "smu-search-1",
        maintenanceId: id,
        maintenanceStatus: StatusMaintenanceStatus.SCHEDULED,
        body: "We're rebuilding the search index. For up to an hour, search may miss products added in the last day; browsing is not affected.",
        state: StatusUpdateState.DRAFT,
        authorKind: "agent",
        authorId: "tok-autopilot",
        authorEmail: "",
        createdAt: ts(now - 25 * MINUTE),
        updatedAt: ts(now - 25 * MINUTE),
      },
    ],
  });
}

export interface ShopStatusAnswers {
  /** The env's page, or null when its release declares none. */
  page(envId: string): GetStatusPageResponse | null;
  /** The env's incidents, newest started first; resolved ones too with `includeResolved`. */
  incidents(envId: string, includeResolved: boolean): StatusIncident[];
  /** The env's maintenance windows, newest start first (none is past yet). */
  maintenance(envId: string): StatusMaintenance[];
  /** The page the publisher would write now (PreviewStatusPage's index_html), or null when the env declares none. */
  previewHtml(envId: string): string | null;
}

/**
 * prod's status page at `now`. `incidentOpen` false is the same story before
 * the checkout incident (the overlays' "-no-incident" states): nothing open,
 * Checkout operational, last week's incident and the maintenance as they are.
 */
export function shopStatusAnswers(now: number, publication: ShopPublication = "public", incidentOpen = true): ShopStatusAnswers {
  const open = incidentOpen ? openIncident(now, STATUS_PAGE_ENV) : null;
  const resolved = resolvedIncident(now, STATUS_PAGE_ENV);
  const running = runningMaintenance(now, STATUS_PAGE_ENV);
  const scheduled = scheduledMaintenance(now, STATUS_PAGE_ENV);
  const incidents = (includeResolved: boolean) => [...(open ? [open] : []), ...(includeResolved ? [resolved] : [])];
  const answers: ShopStatusAnswers = {
    page(envId) {
      if (envId !== STATUS_PAGE_ENV) return null;
      return create(GetStatusPageResponseSchema, {
        environmentId: envId,
        title: "Shop status",
        components: [
          { id: "storefront", name: "Storefront", description: "Browsing and search", measuredState: StatusComponentState.OPERATIONAL, state: StatusComponentState.OPERATIONAL },
          open
            ? {
                id: "checkout",
                name: "Checkout",
                description: "Placing orders and paying",
                // The health check answers: the probes cannot see failed charges, so maya's override is what the page shows.
                measuredState: StatusComponentState.OPERATIONAL,
                overrideState: StatusComponentState.DEGRADED,
                overrideIncidentId: open.id,
                state: StatusComponentState.DEGRADED,
              }
            : { id: "checkout", name: "Checkout", description: "Placing orders and paying", measuredState: StatusComponentState.OPERATIONAL, state: StatusComponentState.OPERATIONAL },
          {
            id: "order-tracking",
            name: "Order tracking",
            // jon's published window is in progress: the page shows it under maintenance.
            measuredState: StatusComponentState.OPERATIONAL,
            state: StatusComponentState.MAINTENANCE,
            maintenanceId: running.id,
          },
        ],
        openIncidents: incidents(false),
        canDraft: true,
        canPublish: true,
        maintenance: [running, scheduled],
        publication: publicationOf(now, publication),
      });
    },
    previewHtml(envId) {
      const page = answers.page(envId);
      if (!page) return null;
      return previewPage(now, page, incidents(true), [running, scheduled]);
    },
    incidents(envId, includeResolved) {
      if (envId !== STATUS_PAGE_ENV) return [];
      return incidents(includeResolved);
    },
    maintenance(envId) {
      if (envId !== STATUS_PAGE_ENV) return [];
      return [scheduled, running];
    },
  };
  return answers;
}

/** forge's state for a component state (statuspage.State). */
const FORGE_STATE: Record<StatusComponentState, PreviewState> = {
  [StatusComponentState.UNSPECIFIED]: "no_data",
  [StatusComponentState.OPERATIONAL]: "operational",
  [StatusComponentState.DEGRADED]: "degraded",
  [StatusComponentState.OUTAGE]: "outage",
  [StatusComponentState.MAINTENANCE]: "maintenance",
  [StatusComponentState.NO_DATA]: "no_data",
};

const INCIDENT_WORD: Record<StatusIncidentStatus, string> = {
  [StatusIncidentStatus.UNSPECIFIED]: "investigating",
  [StatusIncidentStatus.INVESTIGATING]: "investigating",
  [StatusIncidentStatus.IDENTIFIED]: "identified",
  [StatusIncidentStatus.MONITORING]: "monitoring",
  [StatusIncidentStatus.RESOLVED]: "resolved",
};

const MAINTENANCE_WORD: Record<StatusMaintenanceStatus, PreviewMaintenance["status"] | "cancelled"> = {
  [StatusMaintenanceStatus.UNSPECIFIED]: "scheduled",
  [StatusMaintenanceStatus.SCHEDULED]: "scheduled",
  [StatusMaintenanceStatus.IN_PROGRESS]: "in_progress",
  [StatusMaintenanceStatus.COMPLETED]: "completed",
  [StatusMaintenanceStatus.CANCELLED]: "cancelled",
};

const IMPACT_WORD: Record<StatusIncidentImpact, PreviewIncident["impact"]> = {
  [StatusIncidentImpact.UNSPECIFIED]: "minor",
  [StatusIncidentImpact.MINOR]: "minor",
  [StatusIncidentImpact.MAJOR]: "major",
  [StatusIncidentImpact.CRITICAL]: "critical",
};

/** A day's availability over prod's 90 days, oldest first: full, with a dip on the days named (index from the oldest). */
function history(now: number, dips: Readonly<Record<number, number>>, maintenanceToday = false): PreviewDay[] {
  const today = Math.floor(now / DAY) * DAY;
  return Array.from({ length: 90 }, (_, i) => ({
    date: new Date(today - (89 - i) * DAY).toISOString().slice(0, 10),
    availability: dips[i] ?? 1,
    ...(maintenanceToday && i === 89 ? { maintenance: true } : {}),
  }));
}

const ms = (t: { seconds: bigint; nanos: number } | undefined) => new Date(t ? Number(t.seconds) * 1000 + Math.round(t.nanos / 1e6) : 0);

/**
 * What the publisher would write for prod now: the page's document built
 * from the same answers the console reads (its components' shown states, the
 * public incidents and windows with their published, unhidden updates) and
 * rendered in forge's words (statusPageHtml.ts). Nothing on it is a literal
 * the renderer could not have written for this data.
 */
function previewPage(now: number, page: GetStatusPageResponse, incidents: readonly StatusIncident[], windows: readonly StatusMaintenance[]): string {
  const names = new Map(page.components.map((c) => [c.id, c.name]));
  const shown = (updates: readonly StatusUpdate[]) => updates.filter((u) => u.state === StatusUpdateState.PUBLISHED && !u.hiddenAt);
  const dips: Record<string, Record<number, number>> = { storefront: { 61: 0.9952 }, checkout: { 89: 0.9921 }, "order-tracking": { 80: 0.9975 } };
  const components: PreviewComponent[] = page.components.map((c) => ({
    name: c.name,
    ...(c.description ? { description: c.description } : {}),
    state: FORGE_STATE[c.state],
    overridden: c.overrideState !== StatusComponentState.UNSPECIFIED,
    days: history(now, dips[c.id] ?? {}, c.state === StatusComponentState.MAINTENANCE),
  }));
  const previewIncidents: PreviewIncident[] = incidents
    .filter((i) => i.public && i.publishedAt)
    .map((i) => ({
      id: i.id,
      title: i.title,
      impact: IMPACT_WORD[i.impact],
      resolved: i.status === StatusIncidentStatus.RESOLVED,
      components: i.components.map((c) => names.get(c.componentId) ?? c.componentId),
      startedAt: ms(i.startedAt),
      ...(i.resolvedAt ? { resolvedAt: ms(i.resolvedAt) } : {}),
      updates: shown(i.updates).map((u) => ({ status: INCIDENT_WORD[u.status], at: ms(u.publishedAt), body: u.body })),
    }));
  const previewWindows: PreviewMaintenance[] = windows.flatMap((m) => {
    const status = MAINTENANCE_WORD[m.status];
    if (!m.public || !m.publishedAt || status === "cancelled") return [];
    return [
      {
        id: m.id,
        title: m.title,
        status,
        components: m.componentIds.map((id) => names.get(id) ?? id),
        startsAt: ms(m.startsAt),
        endsAt: ms(m.endsAt),
        updates: m.updates
          .filter((u) => u.state === StatusUpdateState.PUBLISHED && !u.hiddenAt)
          .map((u) => ({ status: MAINTENANCE_WORD[u.maintenanceStatus], at: ms(u.publishedAt), body: u.body })),
      },
    ];
  });
  return renderPreviewPage({ title: page.title, generatedAt: new Date(now), components, incidents: previewIncidents, maintenance: previewWindows });
}
