// Copyright (c) 2026 Reliant Labs

/**
 * The words and rules of Observability › Uptime & Status page, pure so they
 * are testable without rendering: what each state is called, which tone it
 * shows in, what an update's place in its life is, what exactly goes public,
 * and what a StatusService failure means to the reader.
 *
 * The contract is control-plane's StatusService (services/status/v1/
 * status.proto; its header comment is the lifecycle): an incident is drafted
 * (by a person or an agent), becomes public when a person publishes its first
 * update, and is resolved by publishing a RESOLVED update. Updates are
 * append-only: a draft may be edited or discarded, a published update never
 * changes and may only be hidden, with a reason.
 *
 * A maintenance window is planned downtime of some components, from
 * starts_at to ends_at. It is scheduled as a draft with a draft first update
 * (by a person or an agent) and becomes public when a person publishes that
 * update; its updates go through the same rpcs as an incident's, naming
 * maintenance_id instead. Its status is read from the clock by the server:
 * scheduled, in progress, completed, or cancelled (only before it starts).
 * While it is unpublished, status:write changes it; once published, what
 * publishing needs.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { StatusTone } from "@/components/forge-ui/status";
import {
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentStatus,
  StatusMaintenanceStatus,
  StatusUpdateState,
  type StatusIncident,
  type StatusMaintenance,
  type StatusPageComponent,
  type StatusUpdate,
} from "@/gen/controlplane/services/status/v1/status_pb";
import { hasErrorReason } from "@/lib/errorReasons";

/** How long the public page takes to show a publish: summary.json and status.json are re-read every 60s. */
export const PUBLIC_DELAY = "within about a minute";

// ── States ──────────────────────────────────────────────────────────────────

export const COMPONENT_STATES: Record<StatusComponentState, { label: string; tone: StatusTone }> = {
  [StatusComponentState.UNSPECIFIED]: { label: "Not measured", tone: "neutral" },
  [StatusComponentState.OPERATIONAL]: { label: "Operational", tone: "success" },
  [StatusComponentState.DEGRADED]: { label: "Degraded", tone: "warning" },
  [StatusComponentState.OUTAGE]: { label: "Outage", tone: "danger" },
  [StatusComponentState.MAINTENANCE]: { label: "Maintenance", tone: "neutral" },
  [StatusComponentState.NO_DATA]: { label: "No data", tone: "neutral" },
};

/** The states a person may override a component to; UNSPECIFIED clears the override. */
export const OVERRIDE_STATES = [StatusComponentState.OPERATIONAL, StatusComponentState.DEGRADED, StatusComponentState.OUTAGE] as const;

export const IMPACTS = [StatusIncidentImpact.MINOR, StatusIncidentImpact.MAJOR, StatusIncidentImpact.CRITICAL] as const;

export const IMPACT_LABELS: Record<StatusIncidentImpact, string> = {
  [StatusIncidentImpact.UNSPECIFIED]: "Unknown impact",
  [StatusIncidentImpact.MINOR]: "Minor",
  [StatusIncidentImpact.MAJOR]: "Major",
  [StatusIncidentImpact.CRITICAL]: "Critical",
};

export const IMPACT_HINTS: Record<(typeof IMPACTS)[number], string> = {
  [StatusIncidentImpact.MINOR]: "Some people notice: slower, or one feature misbehaves.",
  [StatusIncidentImpact.MAJOR]: "Many people can't do something important.",
  [StatusIncidentImpact.CRITICAL]: "The app is down or unusable for most people.",
};

/** The lifecycle steps an update announces, in order. */
export const STATUS_STEPS = [
  StatusIncidentStatus.INVESTIGATING,
  StatusIncidentStatus.IDENTIFIED,
  StatusIncidentStatus.MONITORING,
  StatusIncidentStatus.RESOLVED,
] as const;

/** The steps a new incident's first update may announce: not RESOLVED (the proto refuses it). */
export const FIRST_STEPS = STATUS_STEPS.filter((step) => step !== StatusIncidentStatus.RESOLVED);

export const STATUS_LABELS: Record<StatusIncidentStatus, string> = {
  [StatusIncidentStatus.UNSPECIFIED]: "Draft",
  [StatusIncidentStatus.INVESTIGATING]: "Investigating",
  [StatusIncidentStatus.IDENTIFIED]: "Identified",
  [StatusIncidentStatus.MONITORING]: "Monitoring",
  [StatusIncidentStatus.RESOLVED]: "Resolved",
};

export const STATUS_HINTS: Record<StatusIncidentStatus, string> = {
  [StatusIncidentStatus.UNSPECIFIED]: "",
  [StatusIncidentStatus.INVESTIGATING]: "You know something is wrong and are looking into it.",
  [StatusIncidentStatus.IDENTIFIED]: "You know the cause and are working on a fix.",
  [StatusIncidentStatus.MONITORING]: "A fix is out; you are watching that it holds.",
  [StatusIncidentStatus.RESOLVED]: "It is over. Publishing this closes the incident.",
};

/** An incident's step for the reader: "Draft" until its first update is published. */
export function incidentStatusLabel(incident: Pick<StatusIncident, "status" | "publishedAt">): string {
  if (!incident.publishedAt) return "Draft";
  return STATUS_LABELS[incident.status];
}

export function incidentTone(incident: Pick<StatusIncident, "status" | "publishedAt" | "impact">): StatusTone {
  if (!incident.publishedAt) return "neutral";
  if (incident.status === StatusIncidentStatus.RESOLVED) return "success";
  return incident.impact === StatusIncidentImpact.MINOR ? "warning" : "danger";
}

export const isResolved = (incident: Pick<StatusIncident, "status">) => incident.status === StatusIncidentStatus.RESOLVED;

// ── Maintenance windows ─────────────────────────────────────────────────────

/** What an update is of: an incident or a maintenance window. Both carry their updates and a revision. */
export type StatusSubject = StatusIncident | StatusMaintenance;

export const isMaintenance = (subject: StatusSubject): subject is StatusMaintenance => subject.$typeName === "controlplane.v1.StatusMaintenance";

/** The request fields naming `subject`: exactly one of incident_id and maintenance_id, and the revision read. */
export const subjectRef = (subject: StatusSubject) =>
  isMaintenance(subject) ? { maintenanceId: subject.id, expectedRevision: subject.revision } : { incidentId: subject.id, expectedRevision: subject.revision };

/** The steps a window's update announces, in order (never CANCELLED). */
export const MAINTENANCE_STEPS = [StatusMaintenanceStatus.SCHEDULED, StatusMaintenanceStatus.IN_PROGRESS, StatusMaintenanceStatus.COMPLETED] as const;

export const MAINTENANCE_LABELS: Record<StatusMaintenanceStatus, string> = {
  [StatusMaintenanceStatus.UNSPECIFIED]: "Unknown",
  [StatusMaintenanceStatus.SCHEDULED]: "Scheduled",
  [StatusMaintenanceStatus.IN_PROGRESS]: "In progress",
  [StatusMaintenanceStatus.COMPLETED]: "Completed",
  [StatusMaintenanceStatus.CANCELLED]: "Cancelled",
};

export const MAINTENANCE_HINTS: Record<StatusMaintenanceStatus, string> = {
  [StatusMaintenanceStatus.UNSPECIFIED]: "",
  [StatusMaintenanceStatus.SCHEDULED]: "Announce the work ahead of time: what changes, and what your users may notice.",
  [StatusMaintenanceStatus.IN_PROGRESS]: "The work has started.",
  [StatusMaintenanceStatus.COMPLETED]: "The work is done and everything is back.",
  [StatusMaintenanceStatus.CANCELLED]: "",
};

export function maintenanceTone(w: Pick<StatusMaintenance, "status">): StatusTone {
  return w.status === StatusMaintenanceStatus.COMPLETED ? "success" : "neutral";
}

/** The step an update announces, for the reader: an incident's or a window's. */
export function updateStepLabel(update: Pick<StatusUpdate, "maintenanceId" | "maintenanceStatus" | "status">): string {
  return update.maintenanceId ? MAINTENANCE_LABELS[update.maintenanceStatus] : STATUS_LABELS[update.status];
}

/** The step an update announces, as a number to compare: a window's maintenance_status, else an incident's status. */
export const updateStep = (update: Pick<StatusUpdate, "maintenanceId" | "maintenanceStatus" | "status">): number => (update.maintenanceId ? update.maintenanceStatus : update.status);

/**
 * Whether the reader may change a window (edit it, end it, cancel it):
 * status:write while it is unpublished; once published its title and times
 * are public words, so what publishing needs (status.proto, WHO MAY DO WHAT).
 */
export function mayChangeMaintenance(w: Pick<StatusMaintenance, "publishedAt">, canDraft: boolean, canPublish: boolean): boolean {
  return w.publishedAt ? canPublish : canDraft;
}

/** A window's list, as the page reads it: in progress, then scheduled (soonest first), then the past (newest end first). */
export function groupMaintenance(windows: readonly StatusMaintenance[]) {
  const by = (status: StatusMaintenanceStatus) => windows.filter((w) => w.status === status);
  const start = (w: StatusMaintenance) => tsMs(w.startsAt) ?? 0;
  const end = (w: StatusMaintenance) => tsMs(w.endsAt) ?? 0;
  return {
    inProgress: by(StatusMaintenanceStatus.IN_PROGRESS),
    scheduled: by(StatusMaintenanceStatus.SCHEDULED).sort((a, b) => start(a) - start(b)),
    past: windows.filter((w) => w.status === StatusMaintenanceStatus.COMPLETED || w.status === StatusMaintenanceStatus.CANCELLED).sort((a, b) => end(b) - end(a)),
  };
}

const WINDOW_DAY: Intl.DateTimeFormatOptions = { month: "short", day: "numeric" };
const WINDOW_TIME: Intl.DateTimeFormatOptions = { hour: "2-digit", minute: "2-digit", hour12: false };

/** A window's times in the reader's time zone: "Dec 18, 02:00 – 04:00 UTC", the date repeated only when it changes. */
export function formatWindow(startMs: number | null, endMs: number | null): string {
  if (startMs === null || endMs === null) return "";
  const start = new Date(startMs);
  const end = new Date(endMs);
  const day = (date: Date) => date.toLocaleDateString(undefined, WINDOW_DAY);
  const time = (date: Date) => date.toLocaleTimeString(undefined, WINDOW_TIME);
  const zone = new Intl.DateTimeFormat(undefined, { timeZoneName: "short" }).formatToParts(end).find((part) => part.type === "timeZoneName")?.value ?? "";
  const ends = start.toDateString() === end.toDateString() ? time(end) : `${day(end)}, ${time(end)}`;
  return `${day(start)}, ${time(start)} – ${ends}${zone ? ` ${zone}` : ""}`;
}

/** The longest a window may be, and how far ahead it may start (status.proto, MAINTENANCE WINDOWS). */
export const MAINTENANCE_MAX_MS = 7 * 24 * 3_600_000;
export const MAINTENANCE_AHEAD_MS = 365 * 24 * 3_600_000;

/** Why a window's times will be refused, in the page's words; null when they are fine. */
export function windowProblem(startMs: number | null, endMs: number | null, now: number): string | null {
  if (startMs === null || endMs === null) return "Pick when it starts and when it ends.";
  if (endMs <= startMs) return "It has to end after it starts.";
  if (endMs - startMs > MAINTENANCE_MAX_MS) return "A maintenance window is at most 7 days long.";
  if (startMs > now + MAINTENANCE_AHEAD_MS) return "A maintenance window starts at most a year ahead.";
  if (endMs <= now) return "That window is already over: pick an end in the future.";
  return null;
}

/** A time as a `datetime-local` input's value, in the reader's time zone (minutes). */
export function toLocalInput(ms: number): string {
  const date = new Date(ms);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${date.getFullYear()}-${pad(date.getMonth() + 1)}-${pad(date.getDate())}T${pad(date.getHours())}:${pad(date.getMinutes())}`;
}

/** A `datetime-local` input's value as a time, or null when it is empty or not one. */
export function fromLocalInput(value: string): number | null {
  if (!value) return null;
  const ms = new Date(value).getTime();
  return Number.isNaN(ms) ? null : ms;
}

/** Where one update is in its life. A hidden update was published, then taken off the page. */
export type UpdatePhase = "draft" | "published" | "hidden" | "discarded";

export function updatePhase(update: Pick<StatusUpdate, "state" | "hiddenAt">): UpdatePhase {
  switch (update.state) {
    case StatusUpdateState.DRAFT:
      return "draft";
    case StatusUpdateState.DISCARDED:
      return "discarded";
    default:
      return update.hiddenAt ? "hidden" : "published";
  }
}

export const PHASE_LABELS: Record<UpdatePhase, string> = {
  draft: "Draft",
  published: "Published",
  hidden: "Hidden",
  discarded: "Discarded",
};

/** Who wrote it, in the console's words: an agent (a token, or a person's token an agent holds) or a person. */
export function authorLabel(update: Pick<StatusUpdate, "authorKind" | "authorEmail" | "authorId">): { kind: string; who: string } {
  const kind = update.authorKind === "agent" ? "Agent" : "Person";
  return { kind, who: update.authorEmail || update.authorId || "unknown" };
}

/** The drafts waiting on a person, oldest first. */
export const draftsOf = (incident: Pick<StatusIncident, "updates">) => incident.updates.filter((update) => update.state === StatusUpdateState.DRAFT);

// ── Text ────────────────────────────────────────────────────────────────────

/** An update's paragraphs: plain text, a blank line starts one (never HTML). */
export function paragraphs(body: string): string[] {
  return body
    .replace(/\r\n/g, "\n")
    .split(/\n\s*\n/)
    .map((part) => part.trim())
    .filter(Boolean);
}

/** The most an update's body may hold (status.proto: max_len 5000). */
export const BODY_MAX = 5000;
export const TITLE_MAX = 200;
export const HIDE_REASON_MAX = 500;

/**
 * EXACTLY what publishing `update` (with `body`) puts on the public page:
 * the allowlist of the public projection (summary.json posted_incidents and
 * maintenance, forge.status/v1): the incident's title, impact and affected
 * components by NAME (a window's title, times and components), then the
 * update's step and text. Never its author, never whether an agent wrote
 * it, never a draft, never an id.
 */
export interface PublicPreview {
  kind: "incident" | "maintenance";
  /** Whether publishing this makes the incident (or the window) public: its first published update. */
  firstPublish: boolean;
  title: string;
  /** What the page says beside the title: an incident's impact ("Major impact"), a window's times. */
  detail: string;
  components: string[];
  status: string;
  paragraphs: string[];
}

export function publicPreview(
  subject: StatusSubject,
  update: Pick<StatusUpdate, "status" | "maintenanceId" | "maintenanceStatus">,
  body: string,
  components: readonly StatusPageComponent[]
): PublicPreview {
  const names = componentNames(components);
  const maintenance = isMaintenance(subject);
  return {
    kind: maintenance ? "maintenance" : "incident",
    firstPublish: !subject.publishedAt,
    title: subject.title,
    detail: maintenance ? formatWindow(tsMs(subject.startsAt), tsMs(subject.endsAt)) : `${IMPACT_LABELS[subject.impact]} impact`,
    components: maintenance
      ? subject.componentIds.map((id) => names.get(id) ?? id)
      : subject.components.map((component) => names.get(component.componentId) ?? component.componentId),
    status: updateStepLabel(update),
    paragraphs: paragraphs(body),
  };
}

// ── Time and revisions ──────────────────────────────────────────────────────

export const tsMs = (ts: Timestamp | undefined): number | null => (ts ? timestampMs(ts) : null);

/** The newer of two reads of one incident (or window), by revision: a write's answer may arrive before the refetch does. */
export function newerIncident<T extends StatusSubject>(read: T | undefined, written: T | undefined): T | undefined {
  if (!written || (read && read.id !== written.id)) return read;
  if (!read) return written;
  return written.revision > read.revision ? written : read;
}

/** The component ids a page declares, by id, for names. */
export const componentNames = (components: readonly StatusPageComponent[]) => new Map(components.map((component) => [component.id, component.name]));

// ── Failures ────────────────────────────────────────────────────────────────

/**
 * What a StatusService failure MEANS to the reader, from its Connect code and
 * the reason the server names (lib/errorReasons), never its prose:
 *
 *   not-declared      NotFound "status_page_not_declared": the env's current
 *                     release declares no forge.StatusPage (the page is opt-in).
 *   not-available     Unimplemented: a control plane without StatusService yet.
 *   conflict          FailedPrecondition "status_revision_conflict": the
 *                     incident moved since it was read; nothing was written.
 *   session-required  PermissionDenied "console_session_required": publish,
 *                     override and hide need a person in a browser session.
 *   component         InvalidArgument "component_not_declared".
 *   started           FailedPrecondition "maintenance_started": the window
 *                     began, so it can't be cancelled (or its start moved);
 *                     it can be ended now instead.
 *   denied            any other PermissionDenied / Unauthenticated.
 *   invalid           any other InvalidArgument / FailedPrecondition.
 *   not-found         NotFound: no such environment or incident (or not this org's).
 *   unavailable       everything else.
 */
export type StatusErrorKind = "not-declared" | "not-available" | "conflict" | "session-required" | "component" | "started" | "denied" | "invalid" | "not-found" | "unavailable";

/** What a write was about, so a failure names it: an incident, or a maintenance window. */
export type StatusWriteSubject = "incident" | "maintenance";

export function statusErrorKind(error: unknown): StatusErrorKind {
  if (!(error instanceof ConnectError)) return "unavailable";
  if (hasErrorReason(error, "status_page_not_declared")) return "not-declared";
  if (hasErrorReason(error, "status_revision_conflict")) return "conflict";
  if (hasErrorReason(error, "console_session_required")) return "session-required";
  if (hasErrorReason(error, "component_not_declared")) return "component";
  if (hasErrorReason(error, "maintenance_started")) return "started";
  switch (error.code) {
    case Code.Unimplemented:
      return "not-available";
    case Code.PermissionDenied:
    case Code.Unauthenticated:
      return "denied";
    case Code.InvalidArgument:
    case Code.FailedPrecondition:
      return "invalid";
    case Code.NotFound:
      return "not-found";
    default:
      return "unavailable";
  }
}

/** The server's own words, without Connect's `[code]` prefix. */
function serverWords(error: unknown): string {
  if (error instanceof ConnectError) return error.rawMessage || error.message.replace(/^\[[^\]]+\]\s*/, "");
  if (error instanceof Error) return error.message;
  return "";
}

/** One sentence for a failed read or write, in the page's words; `subject` names what the write was about. */
export function describeStatusError(error: unknown, subject: StatusWriteSubject = "incident"): string {
  const noun = subject === "maintenance" ? "maintenance window" : "incident";
  switch (statusErrorKind(error)) {
    case "not-declared":
      return "This environment's current release declares no status page.";
    case "not-available":
      return subject === "maintenance" ? "This control plane doesn't run maintenance windows yet." : "This control plane doesn't run status pages yet.";
    case "conflict":
      return `Someone else changed this ${noun} while you were working on it, so nothing was saved. It now shows the latest: check it, then try again.`;
    case "session-required":
      return subject === "maintenance"
        ? "Only a person signed in to the console in a browser can publish a maintenance window's updates, or change or cancel a window that is published. This session can't (a CLI login, a token, or an agent acting for you): open the console in your browser and do it there."
        : "Only a person signed in to the console in a browser can publish, override a component or hide an update. This session can't (a CLI login, a token, or an agent acting for you): open the console in your browser and do it there.";
    case "component":
      return "That component isn't on this environment's status page any more. Reload the page to see what the current release declares.";
    case "started":
      return "This maintenance window has already started, so it can't be cancelled. End it now instead.";
    case "denied":
      return subject === "maintenance"
        ? "You don't have permission to do that here: scheduling needs status:write, and publishing, or changing a published window, needs status:publish."
        : "You don't have permission to do that here: drafting needs status:write, and publishing needs status:publish.";
    case "not-found":
      return `That ${noun} or environment isn't there any more.`;
    case "invalid":
      return serverWords(error) || "The control plane refused that.";
    default:
      return serverWords(error) || "The control plane didn't answer. Try again in a moment.";
  }
}
