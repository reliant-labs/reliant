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
  StatusUpdateState,
  type GetStatusPageResponse,
  type StatusIncident,
  type StatusMaintenance,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";

import { DAY, DEMO_INCIDENT, DEMO_ORG, demoPerson, HOUR, incidentStartMs, MINUTE } from "../shopStory";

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
}

export function shopStatusAnswers(now: number): ShopStatusAnswers {
  const open = openIncident(now, STATUS_PAGE_ENV);
  const resolved = resolvedIncident(now, STATUS_PAGE_ENV);
  const running = runningMaintenance(now, STATUS_PAGE_ENV);
  const scheduled = scheduledMaintenance(now, STATUS_PAGE_ENV);
  return {
    page(envId) {
      if (envId !== STATUS_PAGE_ENV) return null;
      return create(GetStatusPageResponseSchema, {
        environmentId: envId,
        title: "Shop status",
        components: [
          { id: "storefront", name: "Storefront", description: "Browsing and search", measuredState: StatusComponentState.OPERATIONAL, state: StatusComponentState.OPERATIONAL },
          {
            id: "checkout",
            name: "Checkout",
            description: "Placing orders and paying",
            // The health check answers: the probes cannot see failed charges, so maya's override is what the page shows.
            measuredState: StatusComponentState.OPERATIONAL,
            overrideState: StatusComponentState.DEGRADED,
            overrideIncidentId: open.id,
            state: StatusComponentState.DEGRADED,
          },
          {
            id: "order-tracking",
            name: "Order tracking",
            // jon's published window is in progress: the page shows it under maintenance.
            measuredState: StatusComponentState.OPERATIONAL,
            state: StatusComponentState.MAINTENANCE,
            maintenanceId: running.id,
          },
        ],
        openIncidents: [open],
        canDraft: true,
        canPublish: true,
        maintenance: [running, scheduled],
      });
    },
    incidents(envId, includeResolved) {
      if (envId !== STATUS_PAGE_ENV) return [];
      return includeResolved ? [open, resolved] : [open];
    },
    maintenance(envId) {
      if (envId !== STATUS_PAGE_ENV) return [];
      return [scheduled, running];
    },
  };
}
