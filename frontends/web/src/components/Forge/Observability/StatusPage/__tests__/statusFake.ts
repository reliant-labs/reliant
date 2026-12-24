// Copyright (c) 2026 Reliant Labs

/**
 * An in-memory StatusService for the page's tests, behind mockTransport: it
 * keeps one environment's page, incidents and maintenance windows, applies
 * each write the way the control plane does (status.proto's lifecycle:
 * drafts, publishing, resolving, overrides, hiding; a window's status read
 * from the fake's clock, who may change it, cancelling only before it
 * starts), checks expected_revision and bumps it, and records every call.
 * `refuse` makes the next call of an rpc fail.
 *
 * The page's publication (status.proto PUBLISHING) is held as given and
 * moved as the control plane moves it: Publish makes it public and NOT yet
 * written (`publisherPass` writes it), Unpublish makes it private with its
 * files still there (`publisherPass` removes them); both check
 * expected_revision, can_publish, the browser session and
 * publishing_available. `publicationServed: false` is a control plane
 * without these rpcs (Unimplemented), and no publication in the page.
 */

import { create, clone } from "@bufbuild/protobuf";
import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import { Code, ConnectError } from "@connectrpc/connect";

import {
  GetStatusPageResponseSchema,
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentSchema,
  StatusIncidentStatus,
  StatusIncidentComponentSchema,
  StatusMaintenanceSchema,
  StatusMaintenanceStatus,
  StatusPagePublicationSchema,
  StatusPageRevisionAction,
  StatusPageVisibility,
  StatusUpdateSchema,
  StatusUpdateState,
  type CancelMaintenanceRequest,
  type CreateStatusIncidentRequest,
  type DiscardStatusDraftRequest,
  type DraftStatusUpdateRequest,
  type GetStatusPageRequest,
  type GetStatusPageResponse,
  type HideStatusUpdateRequest,
  type ListStatusIncidentsRequest,
  type ListStatusMaintenanceRequest,
  type ListStatusRevisionsRequest,
  type PreviewStatusPageRequest,
  type PublishStatusPageRequest,
  type StatusPagePublication,
  type UnpublishStatusPageRequest,
  type PublishStatusUpdateRequest,
  type ScheduleMaintenanceRequest,
  type SetComponentOverrideRequest,
  type StatusIncident,
  type StatusMaintenance,
  type UpdateMaintenanceRequest,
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

export const HOUR = 3_600_000;

const MAINTENANCE_RPCS = new Set(["ListStatusMaintenance", "ScheduleMaintenance", "UpdateMaintenance", "CancelMaintenance"]);
const PUBLICATION_RPCS = new Set(["PreviewStatusPage", "PublishStatusPage", "UnpublishStatusPage", "ListStatusRevisions"]);

/** PreviewStatusPage's index.html in the tests: a whole document with an inline style, as forge writes one. */
export const PREVIEW_HTML =
  '<!doctype html>\n<html lang="en"><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy" content="default-src \'none\'; style-src \'sha256-x\'"><title>Shop status</title><style>body{margin:0}</style></head><body><h1>Shop status</h1><p class="asof">As of Dec 17, 2:00 PM UTC · <a href="">Reload</a> for the latest</p></body></html>\n';

/** A private page never published, on a control plane that publishes pages. */
export function fakePublication(overrides: Partial<Omit<StatusPagePublication, "$typeName">> = {}): StatusPagePublication {
  return create(StatusPagePublicationSchema, { visibility: StatusPageVisibility.PRIVATE, revision: 0n, publishingAvailable: true, ...overrides });
}

/** A public, live page: written a minute ago, at a custom domain and its platform address, published by ada. */
export function livePublication(overrides: Partial<Omit<StatusPagePublication, "$typeName">> = {}): StatusPagePublication {
  return fakePublication({
    visibility: StatusPageVisibility.PUBLIC,
    url: "https://shop-status-7f3k2q.sites.reliantlabs.dev/",
    hostname: "shop-status-7f3k2q.sites.reliantlabs.dev",
    customHostnames: ["status.shop.example.com"],
    publishedAt: ts(NOW - 2 * 86_400_000),
    publishedBy: "user-ada",
    revision: 3n,
    lastWrittenAt: ts(NOW - 60_000),
    ...overrides,
  });
}

/** A window scheduled by an agent, two hours ahead, its first update a draft: nothing public yet. */
export function fakeMaintenance(overrides: Partial<Omit<StatusMaintenance, "$typeName">> = {}): StatusMaintenance {
  const id = overrides.id ?? "sm-1";
  return create(StatusMaintenanceSchema, {
    id,
    orgId: "org-1",
    environmentId: ENV_ID,
    title: "Upgrading the checkout database",
    componentIds: ["checkout"],
    startsAt: ts(NOW + 2 * HOUR),
    endsAt: ts(NOW + 3 * HOUR),
    status: StatusMaintenanceStatus.SCHEDULED,
    revision: 1n,
    createdByKind: "agent",
    createdBy: "tok-autopilot",
    silenceAlerts: true,
    updates: [
      {
        id: `${id}-u1`,
        maintenanceId: id,
        maintenanceStatus: StatusMaintenanceStatus.SCHEDULED,
        body: "We're upgrading the checkout database.\n\nCheckout may pause for a few minutes.",
        state: StatusUpdateState.DRAFT,
        authorKind: "agent",
        authorId: "tok-autopilot",
        createdAt: ts(NOW - 10 * 60_000),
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
  maintenance?: StatusMaintenance[];
  /** false: the caller is not a person in a browser session (a CLI login, a token), so what publishing needs is refused. */
  consoleSession?: boolean;
  /** false: a control plane from before maintenance windows (control-plane#5698): their rpcs are Unimplemented. */
  maintenanceServed?: boolean;
  /** GetStatusPage's publication; undefined: absent (a control plane before publishing). */
  publication?: StatusPagePublication;
  /** false: PreviewStatusPage, Publish, Unpublish and ListStatusRevisions answer Unimplemented. Defaults to whether `publication` is given. */
  publicationServed?: boolean;
}

export function statusFake({ declared = true, canDraft = true, canPublish = true, incidents = [fakeIncident()], pageSize = 50, maintenance = [], consoleSession = true, maintenanceServed = true, publication, publicationServed = !!publication }: StatusFakeOptions = {}) {
  const calls: { rpc: string; req: Record<string, unknown> }[] = [];
  const refusals = new Map<string, Error>();
  // ListStatusIncidents pages that fail every time they are asked for, by page token.
  const pageRefusals = new Map<string, Error>();
  let store = incidents.map((incident) => clone(StatusIncidentSchema, incident));
  let windows = maintenance.map((win) => clone(StatusMaintenanceSchema, win));
  let pub = publication ? clone(StatusPagePublicationSchema, publication) : undefined;
  const ledger: { id: string; revision: bigint; action: StatusPageRevisionAction; actorKind: string; actorId: string; at: number }[] = [];
  let clock = NOW;
  let seq = 0;

  // Every environment's page shows its own windows only.
  const page = (environmentId: string): GetStatusPageResponse => {
    const envWindows = windows.filter((win) => win.environmentId === environmentId);
    const overrides = new Map<string, { state: StatusComponentState; incident: string }>();
    for (const incident of store) {
      if (!incident.publishedAt || incident.status === StatusIncidentStatus.RESOLVED) continue;
      for (const c of incident.components) if (c.overrideState) overrides.set(c.componentId, { state: c.overrideState, incident: incident.id });
    }
    const covering = new Map<string, string>();
    for (const win of envWindows) {
      if (win.publishedAt && statusOf(win) === StatusMaintenanceStatus.IN_PROGRESS) for (const id of win.componentIds) covering.set(id, win.id);
    }
    const component = (id: string, name: string, measured: StatusComponentState) => {
      const o = overrides.get(id);
      const under = o ? "" : (covering.get(id) ?? "");
      return { id, name, measuredState: measured, overrideState: o?.state ?? 0, overrideIncidentId: o?.incident ?? "", state: o?.state ?? (under ? StatusComponentState.MAINTENANCE : measured), maintenanceId: under };
    };
    return create(GetStatusPageResponseSchema, {
      environmentId: ENV_ID,
      title: "Shop status",
      components: [component("storefront", "Storefront", StatusComponentState.OPERATIONAL), component("checkout", "Checkout", StatusComponentState.DEGRADED)],
      openIncidents: store.filter((incident) => incident.status !== StatusIncidentStatus.RESOLVED).map((incident) => clone(StatusIncidentSchema, incident)),
      canDraft,
      canPublish,
      publication: pub ? clone(StatusPagePublicationSchema, pub) : undefined,
      maintenance: envWindows.filter((win) => statusOf(win) !== StatusMaintenanceStatus.CANCELLED && (statusOf(win) !== StatusMaintenanceStatus.COMPLETED || clock - timestampMs(win.endsAt!) <= 7 * 24 * HOUR)).map(read),
    });
  };

  // A window's status is the clock's (status.proto MAINTENANCE WINDOWS), read at every answer.
  const statusOf = (win: StatusMaintenance) => {
    if (win.cancelledAt) return StatusMaintenanceStatus.CANCELLED;
    if (clock < timestampMs(win.startsAt!)) return StatusMaintenanceStatus.SCHEDULED;
    if (clock < timestampMs(win.endsAt!)) return StatusMaintenanceStatus.IN_PROGRESS;
    return StatusMaintenanceStatus.COMPLETED;
  };
  const read = (win: StatusMaintenance) => {
    const copy = clone(StatusMaintenanceSchema, win);
    copy.status = statusOf(win);
    return copy;
  };
  // What publishing needs: status:publish, and a person in a browser session.
  const publishGate = () => {
    if (!canPublish) throw new ConnectError("needs status:publish", Code.PermissionDenied);
    if (!consoleSession) throw reasonError(Code.PermissionDenied, "console_session_required");
  };
  const findWindow = (maintenanceId: string, expected: bigint | number) => {
    const win = windows.find((w) => w.id === maintenanceId);
    if (!win) throw new ConnectError("no such maintenance window", Code.NotFound);
    if (BigInt(win.revision) !== BigInt(expected)) throw reasonError(Code.FailedPrecondition, "status_revision_conflict", "the window moved");
    return win;
  };
  // Changing a window: status:write while it is unpublished, what publishing needs once it is published.
  const changeGate = (win: StatusMaintenance) => {
    if (win.publishedAt) publishGate();
    else if (!canDraft) throw new ConnectError("needs status:write", Code.PermissionDenied);
  };
  const bumpWindow = (win: StatusMaintenance) => {
    win.revision = BigInt(win.revision) + 1n;
    clock += 60_000;
    win.updatedAt = ts(clock);
    return { maintenance: read(win) };
  };

  const maintenanceUpdates = {
    draft: (req: DraftStatusUpdateRequest) => {
      const win = findWindow(req.maintenanceId, req.expectedRevision);
      let id = req.updateId;
      if (id) {
        const draft = win.updates.find((u) => u.id === id && u.state === StatusUpdateState.DRAFT);
        if (!draft) throw new ConnectError("not a draft", Code.FailedPrecondition);
        draft.body = req.body;
        draft.maintenanceStatus = req.maintenanceStatus;
      } else {
        id = `smu-${++seq + 100}`;
        win.updates.push(
          create(StatusUpdateSchema, { id, maintenanceId: win.id, maintenanceStatus: req.maintenanceStatus, body: req.body, state: StatusUpdateState.DRAFT, authorKind: "person", authorEmail: "ada@example.com" })
        );
      }
      return { ...bumpWindow(win), updateId: id };
    },
    discard: (req: DiscardStatusDraftRequest) => {
      const win = findWindow(req.maintenanceId, req.expectedRevision);
      const draft = win.updates.find((u) => u.id === req.updateId)!;
      draft.state = StatusUpdateState.DISCARDED;
      draft.discardedAt = ts(clock);
      return bumpWindow(win);
    },
    publish: (req: PublishStatusUpdateRequest) => {
      publishGate();
      const win = findWindow(req.maintenanceId, req.expectedRevision);
      const draft = win.updates.find((u) => u.id === req.updateId)!;
      if (req.body !== undefined) draft.body = req.body;
      draft.state = StatusUpdateState.PUBLISHED;
      draft.publishedAt = ts(clock);
      win.publishedAt ??= ts(clock);
      win.public = true;
      if (win.silenceAlerts && !win.silenceId) win.silenceId = `sil-${win.id}`;
      return bumpWindow(win);
    },
    hide: (req: HideStatusUpdateRequest) => {
      publishGate();
      const win = findWindow(req.maintenanceId, req.expectedRevision);
      const published = win.updates.find((u) => u.id === req.updateId)!;
      published.hiddenAt = ts(clock);
      published.hiddenReason = req.reason;
      published.hiddenBy = "ada@example.com";
      return bumpWindow(win);
    },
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
    if (!maintenanceServed && MAINTENANCE_RPCS.has(name)) throw new ConnectError("unimplemented", Code.Unimplemented);
    if (!publicationServed && PUBLICATION_RPCS.has(name)) throw new ConnectError("unimplemented", Code.Unimplemented);
    const pageRefusal = name === "ListStatusIncidents" ? pageRefusals.get(String((input as ListStatusIncidentsRequest).pageToken)) : undefined;
    if (pageRefusal) throw pageRefusal;
    if (!declared) throw reasonError(Code.NotFound, "status_page_not_declared");
    return fn(req);
  };

  const handlers: MockHandlers = {
    [`${SVC}/GetStatusPage`]: handle<GetStatusPageRequest>("GetStatusPage", (req) => page(req.environmentId)),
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
      if (req.maintenanceId) return maintenanceUpdates.draft(req);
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
      if (req.maintenanceId) return maintenanceUpdates.discard(req);
      const incident = find(req.incidentId, req.expectedRevision);
      const draft = incident.updates.find((u) => u.id === req.updateId)!;
      draft.state = StatusUpdateState.DISCARDED;
      draft.discardedAt = ts(clock);
      return bump(incident);
    }),
    [`${SVC}/PublishStatusUpdate`]: handle<PublishStatusUpdateRequest>("PublishStatusUpdate", (req) => {
      if (req.maintenanceId) return maintenanceUpdates.publish(req);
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
      if (req.maintenanceId) return maintenanceUpdates.hide(req);
      const incident = find(req.incidentId, req.expectedRevision);
      const published = incident.updates.find((u) => u.id === req.updateId)!;
      published.hiddenAt = ts(clock);
      published.hiddenReason = req.reason;
      published.hiddenBy = "ada@example.com";
      return bump(incident);
    }),
    [`${SVC}/PreviewStatusPage`]: handle<PreviewStatusPageRequest>("PreviewStatusPage", () => ({ indexHtml: PREVIEW_HTML, statusJson: "{}", digest: "sha256:00" })),
    [`${SVC}/PublishStatusPage`]: handle<PublishStatusPageRequest>("PublishStatusPage", (req) => {
      const current = pub!;
      if (BigInt(current.revision) !== BigInt(req.expectedRevision)) throw reasonError(Code.FailedPrecondition, "status_revision_conflict", "the page moved");
      publishGate();
      if (!current.publishingAvailable) throw reasonError(Code.FailedPrecondition, "status_publishing_unavailable");
      current.visibility = StatusPageVisibility.PUBLIC;
      current.revision = BigInt(current.revision) + 1n;
      current.publishedAt = ts(clock);
      current.publishedBy = "user-ada";
      ledger.unshift({ id: `spr-${++seq}`, revision: current.revision, action: StatusPageRevisionAction.PUBLISH, actorKind: "person", actorId: "user-ada", at: clock });
      return { publication: clone(StatusPagePublicationSchema, current) };
    }),
    [`${SVC}/UnpublishStatusPage`]: handle<UnpublishStatusPageRequest>("UnpublishStatusPage", (req) => {
      const current = pub!;
      if (BigInt(current.revision) !== BigInt(req.expectedRevision)) throw reasonError(Code.FailedPrecondition, "status_revision_conflict", "the page moved");
      publishGate();
      current.visibility = StatusPageVisibility.PRIVATE;
      current.revision = BigInt(current.revision) + 1n;
      current.publishedAt = undefined;
      current.publishedBy = "";
      ledger.unshift({ id: `spr-${++seq}`, revision: current.revision, action: StatusPageRevisionAction.UNPUBLISH, actorKind: "person", actorId: "user-ada", at: clock });
      return { publication: clone(StatusPagePublicationSchema, current) };
    }),
    [`${SVC}/ListStatusRevisions`]: handle<ListStatusRevisionsRequest>("ListStatusRevisions", () => ({
      revisions: ledger.map((entry) => ({ id: entry.id, revision: entry.revision, action: entry.action, actorKind: entry.actorKind, actorId: entry.actorId, createdAt: ts(entry.at) })),
      nextPageToken: "",
    })),
    [`${SVC}/ListStatusMaintenance`]: handle<ListStatusMaintenanceRequest>("ListStatusMaintenance", (req) => {
      const all = windows
        .filter((win) => win.environmentId === req.environmentId)
        .filter((win) => req.includePast || statusOf(win) === StatusMaintenanceStatus.SCHEDULED || statusOf(win) === StatusMaintenanceStatus.IN_PROGRESS)
        .sort((a, b) => timestampMs(b.startsAt!) - timestampMs(a.startsAt!));
      const from = Number(req.pageToken || "0");
      const next = from + pageSize;
      return { maintenance: all.slice(from, next).map(read), nextPageToken: next < all.length ? String(next) : "" };
    }),
    [`${SVC}/ScheduleMaintenance`]: handle<ScheduleMaintenanceRequest>("ScheduleMaintenance", (req) => {
      if (!canDraft) throw new ConnectError("needs status:write", Code.PermissionDenied);
      if (timestampMs(req.endsAt!) <= timestampMs(req.startsAt!)) throw new ConnectError("ends_at must be after starts_at", Code.InvalidArgument);
      const id = `sm-new-${++seq}`;
      const win = create(StatusMaintenanceSchema, {
        id,
        environmentId: req.environmentId,
        title: req.title,
        componentIds: req.componentIds,
        startsAt: req.startsAt,
        endsAt: req.endsAt,
        silenceAlerts: req.silenceAlerts,
        revision: 1n,
        createdByKind: "person",
        createdBy: "ada@example.com",
        createdAt: ts(clock),
        updates: [{ id: `smu-new-${seq}`, maintenanceId: id, maintenanceStatus: StatusMaintenanceStatus.SCHEDULED, body: req.body, state: StatusUpdateState.DRAFT, authorKind: "person", authorEmail: "ada@example.com" }],
      });
      windows = [win, ...windows];
      return { maintenance: read(win), updateId: `smu-new-${seq}` };
    }),
    [`${SVC}/UpdateMaintenance`]: handle<UpdateMaintenanceRequest>("UpdateMaintenance", (req) => {
      const win = findWindow(req.maintenanceId, req.expectedRevision);
      changeGate(win);
      if (req.title !== undefined) win.title = req.title;
      if (req.startsAt) {
        if (statusOf(win) !== StatusMaintenanceStatus.SCHEDULED) throw reasonError(Code.FailedPrecondition, "maintenance_started", "the maintenance window has started: its start does not move");
        win.startsAt = req.startsAt;
      }
      if (req.endsAt) win.endsAt = timestampMs(req.endsAt) < clock ? ts(clock) : req.endsAt;
      if (req.componentIds.length > 0) win.componentIds = [...req.componentIds];
      if (req.silenceAlerts !== undefined) win.silenceAlerts = req.silenceAlerts;
      return bumpWindow(win);
    }),
    [`${SVC}/CancelMaintenance`]: handle<CancelMaintenanceRequest>("CancelMaintenance", (req) => {
      const win = findWindow(req.maintenanceId, req.expectedRevision);
      changeGate(win);
      if (statusOf(win) !== StatusMaintenanceStatus.SCHEDULED) throw reasonError(Code.FailedPrecondition, "maintenance_started", "the maintenance window has started; end it instead");
      win.cancelledAt = ts(clock);
      win.silenceId = "";
      win.public = false;
      return bumpWindow(win);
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
    maintenance: (maintenanceId: string) => windows.find((w) => w.id === maintenanceId),
    /** Another writer changes the window's other fields: they change, and its revision moves on. */
    changeMaintenance: (maintenanceId: string, change: { componentIds?: string[]; endsAt?: number; silenceAlerts?: boolean }) => {
      const win = windows.find((w) => w.id === maintenanceId)!;
      if (change.componentIds) win.componentIds = [...change.componentIds];
      if (change.endsAt !== undefined) win.endsAt = ts(change.endsAt);
      if (change.silenceAlerts !== undefined) win.silenceAlerts = change.silenceAlerts;
      win.revision = BigInt(win.revision) + 1n;
    },
    /** Someone else changes the window: its revision moves on. */
    touchMaintenance: (maintenanceId: string) => {
      const win = windows.find((w) => w.id === maintenanceId)!;
      win.revision = BigInt(win.revision) + 1n;
    },
    /** Time passes on the server: a window's status is read from this clock. */
    advance: (ms: number) => {
      clock += ms;
    },
    now: () => clock,
    /** The page's publication as the server holds it. */
    publication: () => pub,
    /** The publisher's pass: writes a public page (last_written_at now), removes a private one's files. */
    publisherPass: () => {
      if (!pub) return;
      if (pub.visibility === StatusPageVisibility.PUBLIC) pub.lastWrittenAt = ts(clock);
      else pub.lastWrittenAt = undefined;
    },
    /** Another person changes the publication (publishes or unpublishes it elsewhere): its revision moves on. */
    changePublication: (change: Partial<Omit<StatusPagePublication, "$typeName">>) => {
      pub = create(StatusPagePublicationSchema, { ...(pub ? { ...pub, $typeName: undefined } : {}), ...change, revision: BigInt(pub?.revision ?? 0n) + 1n });
    },
  };
}
