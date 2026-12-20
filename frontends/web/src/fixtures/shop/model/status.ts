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
 */

import { create } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";

import {
  GetStatusPageResponseSchema,
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentSchema,
  StatusIncidentStatus,
  StatusUpdateState,
  type GetStatusPageResponse,
  type StatusIncident,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";

import { DAY, DEMO_INCIDENT, DEMO_ORG, demoPerson, incidentStartMs, MINUTE } from "../shopStory";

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

export interface ShopStatusAnswers {
  /** The env's page, or null when its release declares none. */
  page(envId: string): GetStatusPageResponse | null;
  /** The env's incidents, newest started first; resolved ones too with `includeResolved`. */
  incidents(envId: string, includeResolved: boolean): StatusIncident[];
}

export function shopStatusAnswers(now: number): ShopStatusAnswers {
  const open = openIncident(now, STATUS_PAGE_ENV);
  const resolved = resolvedIncident(now, STATUS_PAGE_ENV);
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
          { id: "order-tracking", name: "Order tracking", measuredState: StatusComponentState.OPERATIONAL, state: StatusComponentState.OPERATIONAL },
        ],
        openIncidents: [open],
        canDraft: true,
        canPublish: true,
      });
    },
    incidents(envId, includeResolved) {
      if (envId !== STATUS_PAGE_ENV) return [];
      return includeResolved ? [open, resolved] : [open];
    },
  };
}
