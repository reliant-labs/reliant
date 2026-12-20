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
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { timestampMs, type Timestamp } from "@bufbuild/protobuf/wkt";

import type { StatusTone } from "@/components/forge-ui/status";
import {
  StatusComponentState,
  StatusIncidentImpact,
  StatusIncidentStatus,
  StatusUpdateState,
  type StatusIncident,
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
 * the allowlist of the public projection (summary.json posted_incidents,
 * forge.status/v1): the incident's title, impact and affected components by
 * NAME, then the update's step and text. Never its author, never whether an
 * agent wrote it, never a draft, never an id.
 */
export interface PublicPreview {
  /** Whether publishing this makes the incident public (its first published update). */
  firstPublish: boolean;
  title: string;
  impact: string;
  components: string[];
  status: string;
  paragraphs: string[];
}

export function publicPreview(incident: StatusIncident, update: Pick<StatusUpdate, "status">, body: string, components: readonly StatusPageComponent[]): PublicPreview {
  const names = new Map(components.map((component) => [component.id, component.name]));
  return {
    firstPublish: !incident.publishedAt,
    title: incident.title,
    impact: IMPACT_LABELS[incident.impact],
    components: incident.components.map((component) => names.get(component.componentId) ?? component.componentId),
    status: STATUS_LABELS[update.status],
    paragraphs: paragraphs(body),
  };
}

// ── Time and revisions ──────────────────────────────────────────────────────

export const tsMs = (ts: Timestamp | undefined): number | null => (ts ? timestampMs(ts) : null);

/** The newer of two reads of one incident, by revision: a write's answer may arrive before the refetch does. */
export function newerIncident(read: StatusIncident | undefined, written: StatusIncident | undefined): StatusIncident | undefined {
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
 *   denied            any other PermissionDenied / Unauthenticated.
 *   invalid           any other InvalidArgument / FailedPrecondition.
 *   not-found         NotFound: no such environment or incident (or not this org's).
 *   unavailable       everything else.
 */
export type StatusErrorKind = "not-declared" | "not-available" | "conflict" | "session-required" | "component" | "denied" | "invalid" | "not-found" | "unavailable";

export function statusErrorKind(error: unknown): StatusErrorKind {
  if (!(error instanceof ConnectError)) return "unavailable";
  if (hasErrorReason(error, "status_page_not_declared")) return "not-declared";
  if (hasErrorReason(error, "status_revision_conflict")) return "conflict";
  if (hasErrorReason(error, "console_session_required")) return "session-required";
  if (hasErrorReason(error, "component_not_declared")) return "component";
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

/** One sentence for a failed read or write, in the page's words. */
export function describeStatusError(error: unknown): string {
  switch (statusErrorKind(error)) {
    case "not-declared":
      return "This environment's current release declares no status page.";
    case "not-available":
      return "This control plane doesn't run status pages yet.";
    case "conflict":
      return "Someone else changed this incident while you were working on it, so nothing was saved. It now shows the latest: check it, then try again.";
    case "session-required":
      return "Only a person signed in to the console in a browser can publish, override a component or hide an update. This session can't (a CLI login, a token, or an agent acting for you): open the console in your browser and do it there.";
    case "component":
      return "That component isn't on this environment's status page any more. Reload the page to see what the current release declares.";
    case "denied":
      return "You don't have permission to do that here: drafting needs status:write, and publishing needs status:publish.";
    case "not-found":
      return "That incident or environment isn't there any more.";
    case "invalid":
      return serverWords(error) || "The control plane refused that.";
    default:
      return serverWords(error) || "The control plane didn't answer. Try again in a moment.";
  }
}
