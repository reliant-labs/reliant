// Copyright (c) 2026 Reliant Labs

/**
 * An in-memory StatusService for the page's tests, behind mockTransport: it
 * keeps one environment's page and incidents, applies each write the way
 * the control plane does (status.proto's lifecycle: drafts, publishing,
 * resolving, overrides, hiding), checks expected_revision and bumps it, and
 * records every call. `refuse` makes the next call of an rpc fail.
 */

import { create, clone } from "@bufbuild/protobuf";
import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  GetStatusPageResponseSchema,
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentSchema,
  StatusIncidentStatus,
  StatusIncidentComponentSchema,
  StatusUpdateSchema,
  StatusUpdateState,
  type CreateStatusIncidentRequest,
  type DiscardStatusDraftRequest,
  type DraftStatusUpdateRequest,
  type GetStatusPageRequest,
  type GetStatusPageResponse,
  type HideStatusUpdateRequest,
  type ListStatusIncidentsRequest,
  type PublishStatusUpdateRequest,
  type SetComponentOverrideRequest,
  type StatusIncident,
} from "@/gen/controlplane/services/status/v1/status_pb";
import type { MockHandlers } from "@/lib/test-utils";

export const ENV_ID = "env-prod";
export const NOW = Date.UTC(2026, 11, 17, 14, 0, 0);

const ts = (ms: number) => timestampFromMs(ms);
const SVC = "controlplane.v1.StatusService";

export const reasonError = (code: Code, reason: string, message = reason) => new ConnectError(message, code, { "x-forge-error-reason": reason });

export function fakeIncident(overrides: Partial<Omit<StatusIncident, "$typeName">> = {}): StatusIncident {
  return create(StatusIncidentSchema, {
    id: "si-1",
    orgId: "org-1",
    environmentId: ENV_ID,
    title: "Checkout is failing",
    impact: StatusIncidentImpact.MAJOR,
    status: StatusIncidentStatus.UNSPECIFIED,
    components: [{ componentId: "checkout" }],
    startedAt: ts(NOW - 30 * 60_000),
    revision: 1n,
    createdByKind: "agent",
    createdBy: "tok-autopilot",
    updates: [
      {
        id: "su-1",
        incidentId: "si-1",
        status: StatusIncidentStatus.INVESTIGATING,
        body: "Some payments fail.\n\nYou are not charged.",
        state: StatusUpdateState.DRAFT,
        authorKind: "agent",
        authorId: "tok-autopilot",
        createdAt: ts(NOW - 20 * 60_000),
      },
    ],
    ...overrides,
  });
}

export interface StatusFakeOptions {
  /** null: the env's release declares no page. */
  declared?: boolean;
  canDraft?: boolean;
  canPublish?: boolean;
  incidents?: StatusIncident[];
  /** ListStatusIncidents' page size (the server's default is 50). */
  pageSize?: number;
}

export function statusFake({ declared = true, canDraft = true, canPublish = true, incidents = [fakeIncident()], pageSize = 50 }: StatusFakeOptions = {}) {
  const calls: { rpc: string; req: Record<string, unknown> }[] = [];
  const refusals = new Map<string, Error>();
  // ListStatusIncidents pages that fail every time they are asked for, by page token.
  const pageRefusals = new Map<string, Error>();
  let store = incidents.map((incident) => clone(StatusIncidentSchema, incident));
  let clock = NOW;
  let seq = 0;

  const page = (): GetStatusPageResponse => {
    const overrides = new Map<string, { state: StatusComponentState; incident: string }>();
    for (const incident of store) {
      if (!incident.publishedAt || incident.status === StatusIncidentStatus.RESOLVED) continue;
      for (const c of incident.components) if (c.overrideState) overrides.set(c.componentId, { state: c.overrideState, incident: incident.id });
    }
    const component = (id: string, name: string, measured: StatusComponentState) => {
      const o = overrides.get(id);
      return { id, name, measuredState: measured, overrideState: o?.state ?? 0, overrideIncidentId: o?.incident ?? "", state: o?.state ?? measured };
    };
    return create(GetStatusPageResponseSchema, {
      environmentId: ENV_ID,
      title: "Shop status",
      components: [component("storefront", "Storefront", StatusComponentState.OPERATIONAL), component("checkout", "Checkout", StatusComponentState.DEGRADED)],
      openIncidents: store.filter((incident) => incident.status !== StatusIncidentStatus.RESOLVED).map((incident) => clone(StatusIncidentSchema, incident)),
      canDraft,
      canPublish,
    });
  };

  const find = (incidentId: string, expected: bigint | number) => {
    const incident = store.find((i) => i.id === incidentId);
    if (!incident) throw new ConnectError("no such incident", Code.NotFound);
    if (BigInt(incident.revision) !== BigInt(expected)) throw reasonError(Code.FailedPrecondition, "status_revision_conflict", "the incident moved");
    return incident;
  };
  const bump = (incident: StatusIncident) => {
    incident.revision = BigInt(incident.revision) + 1n;
    clock += 60_000;
    incident.updatedAt = ts(clock);
    return { incident: clone(StatusIncidentSchema, incident) };
  };

  const handle = <T,>(name: string, fn: (req: T) => unknown) => (input: unknown) => {
    const req = input as T;
    calls.push({ rpc: name, req: input as Record<string, unknown> });
    const refusal = refusals.get(name);
    if (refusal) {
      refusals.delete(name);
      throw refusal;
    }
    const pageRefusal = name === "ListStatusIncidents" ? pageRefusals.get(String((input as ListStatusIncidentsRequest).pageToken)) : undefined;
    if (pageRefusal) throw pageRefusal;
    if (!declared) throw reasonError(Code.NotFound, "status_page_not_declared");
    return fn(req);
  };

  const handlers: MockHandlers = {
    [`${SVC}/GetStatusPage`]: handle<GetStatusPageRequest>("GetStatusPage", () => page()),
    [`${SVC}/ListStatusIncidents`]: handle<ListStatusIncidentsRequest>("ListStatusIncidents", (req) => {
      const all = store.filter((incident) => req.includeResolved || incident.status !== StatusIncidentStatus.RESOLVED);
      const from = Number(req.pageToken || "0");
      const next = from + pageSize;
      return { incidents: all.slice(from, next).map((incident) => clone(StatusIncidentSchema, incident)), nextPageToken: next < all.length ? String(next) : "" };
    }),
    [`${SVC}/CreateStatusIncident`]: handle<CreateStatusIncidentRequest>("CreateStatusIncident", (req) => {
      const id = `si-new-${++seq}`;
      const incident = create(StatusIncidentSchema, {
        id,
        environmentId: req.environmentId,
        title: req.title,
        impact: req.impact,
        components: req.componentIds.map((componentId) => ({ componentId })),
        revision: 1n,
        createdByKind: "person",
        createdBy: "ada@example.com",
        startedAt: ts(clock),
        updates: [{ id: `su-new-${seq}`, incidentId: id, status: req.status || StatusIncidentStatus.INVESTIGATING, body: req.body, state: StatusUpdateState.DRAFT, authorKind: "person", authorEmail: "ada@example.com" }],
      });
      store = [incident, ...store];
      return { incident: clone(StatusIncidentSchema, incident), updateId: `su-new-${seq}` };
    }),
    [`${SVC}/DraftStatusUpdate`]: handle<DraftStatusUpdateRequest>("DraftStatusUpdate", (req) => {
      const incident = find(req.incidentId, req.expectedRevision);
      let id = req.updateId;
      if (id) {
        const draft = incident.updates.find((u) => u.id === id && u.state === StatusUpdateState.DRAFT);
        if (!draft) throw new ConnectError("not a draft", Code.FailedPrecondition);
        draft.body = req.body;
        draft.status = req.status;
      } else {
        id = `su-${++seq + 100}`;
        incident.updates.push(create(StatusUpdateSchema, { id, incidentId: incident.id, status: req.status, body: req.body, state: StatusUpdateState.DRAFT, authorKind: "person", authorEmail: "ada@example.com" }));
      }
      return { ...bump(incident), updateId: id };
    }),
    [`${SVC}/DiscardStatusDraft`]: handle<DiscardStatusDraftRequest>("DiscardStatusDraft", (req) => {
      const incident = find(req.incidentId, req.expectedRevision);
      const draft = incident.updates.find((u) => u.id === req.updateId)!;
      draft.state = StatusUpdateState.DISCARDED;
      draft.discardedAt = ts(clock);
      return bump(incident);
    }),
    [`${SVC}/PublishStatusUpdate`]: handle<PublishStatusUpdateRequest>("PublishStatusUpdate", (req) => {
      const incident = find(req.incidentId, req.expectedRevision);
      const draft = incident.updates.find((u) => u.id === req.updateId)!;
      if (req.body !== undefined) draft.body = req.body;
      draft.state = StatusUpdateState.PUBLISHED;
      draft.publishedAt = ts(clock);
      incident.publishedAt ??= ts(clock);
      incident.public = true;
      incident.status = draft.status;
      if (draft.status === StatusIncidentStatus.RESOLVED) incident.resolvedAt = ts(clock);
      return bump(incident);
    }),
    [`${SVC}/SetComponentOverride`]: handle<SetComponentOverrideRequest>("SetComponentOverride", (req) => {
      const incident = find(req.incidentId, req.expectedRevision);
      let component = incident.components.find((c) => c.componentId === req.componentId);
      if (!component) {
        component = create(StatusIncidentComponentSchema, { componentId: req.componentId });
        incident.components.push(component);
      }
      component.overrideState = req.state;
      return bump(incident);
    }),
    [`${SVC}/HideStatusUpdate`]: handle<HideStatusUpdateRequest>("HideStatusUpdate", (req) => {
      const incident = find(req.incidentId, req.expectedRevision);
      const published = incident.updates.find((u) => u.id === req.updateId)!;
      published.hiddenAt = ts(clock);
      published.hiddenReason = req.reason;
      published.hiddenBy = "ada@example.com";
      return bump(incident);
    }),
  };

  return {
    handlers,
    calls,
    /** The next call of `rpc` fails with `error`. */
    refuse: (rpc: string, error: Error) => refusals.set(rpc, error),
    /** Every ListStatusIncidents call for the page at `pageToken` fails with `error`, until `allowPage`. */
    refusePage: (pageToken: string, error: Error) => pageRefusals.set(pageToken, error),
    allowPage: (pageToken: string) => pageRefusals.delete(pageToken),
    /** Someone else changes the incident: its revision moves on. */
    touch: (incidentId: string) => {
      const incident = store.find((i) => i.id === incidentId)!;
      incident.revision = BigInt(incident.revision) + 1n;
    },
    incident: (incidentId: string) => store.find((i) => i.id === incidentId),
    /** Another author edits a draft: its text and step change, and the incident's revision moves on. */
    editDraft: (incidentId: string, updateId: string, change: { body: string; status: StatusIncidentStatus }) => {
      const incident = store.find((i) => i.id === incidentId)!;
      const draft = incident.updates.find((u) => u.id === updateId)!;
      draft.body = change.body;
      draft.status = change.status;
      incident.revision = BigInt(incident.revision) + 1n;
    },
    callsOf: (rpc: string) => calls.filter((c) => c.rpc === rpc),
  };
}
