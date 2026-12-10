// Copyright (c) 2026 Reliant Labs

/**
 * Who may use a connection, who asked, and every use of it: the grants,
 * access requests and use log of a connection (ConnectionService grants
 * RPCs), on the generated hooks. Components read the plain frontend types
 * mapped here, never the proto messages.
 *
 * A connection pinned to hosts is in GRANTS mode: only a granted workflow
 * version (a workflow and the digest of its definition, sub-workflows
 * included) may use it, and members' agent chats only once an admin turns
 * that on. An edited workflow needs a new grant. A run that is refused files
 * an access request, which the connection's administrators approve or deny
 * here. Approving re-computes the workflow's digest and is refused when the
 * workflow changed since it was requested.
 *
 * Who administers a connection: its owner for a personal one; an owner or
 * admin of its organization for an org's one. Only they get grants and
 * requests; every member reads the use log, and the server answers a member
 * with their own rows only. Decisions are a person's (the server refuses an
 * agent credential), so nothing here is reachable from an agent.
 *
 * Every write is the generated mutation, which invalidates every
 * ConnectionService read.
 */

import { useContext, useMemo } from "react";
import { QueryClientContext, keepPreviousData, useQuery, type QueryClient } from "@tanstack/react-query";
import { timestampDate, timestampFromDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import {
  ConnectionAccessMode,
  ConnectionGrantRequestStatus,
  WorkflowSource as ProtoWorkflowSource,
  type ConnectionEvent as ProtoConnectionEvent,
  type ConnectionGrant as ProtoConnectionGrant,
  type ConnectionGrantRequest as ProtoConnectionGrantRequest,
  type GetConnectionResponse,
  type ListConnectionEventsResponse,
  type ListConnectionGrantRequestsResponse,
  type ListConnectionGrantsResponse,
  type PreviewWorkflowDigestResponse,
  type WorkflowPrincipal as ProtoWorkflowPrincipal,
} from "../gen/reliant/v1/connection_pb";
import type { ListWorkflowsResponse } from "../gen/reliant/v1/workflow_pb";
import type { ListSharedWorkflowDraftsResponse } from "../gen/reliant/v1/sharing_pb";
import { orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "../lib/orgScope";
import { useAuthIdentity } from "../lib/auth/use-auth";
import { hasErrorReason } from "../lib/errorReasons";
import { queryClient as appQueryClient } from "../lib/query-client";
import { hasControlPlane } from "../services/controlPlane/config";
import { canAdministerMembers } from "../services/controlPlane/members";
import { toMyOrgs } from "../services/controlPlane/orgs";
import { organizationServiceQueries } from "./controlplane/organization-service-hooks_gen";
import {
  connectionServiceQueries,
  useDecideConnectionGrantRequest as useDecideConnectionGrantRequestRpc,
  useGrantConnection as useGrantConnectionRpc,
  useRevokeConnectionGrant as useRevokeConnectionGrantRpc,
  useSetAttendedAgentAccess as useSetAttendedAgentAccessRpc,
} from "./connection-service-hooks_gen";
import { sharingServiceQueries } from "./sharing-service-hooks_gen";
import { workflowServiceQueries } from "./workflow-service-hooks_gen";
import { WORKFLOW_STALE_TIME_MS } from "./workflow-queries";
import type { Connection } from "./connection-queries";

// ── Frontend types ──────────────────────────────────────────────────────────

/** Where a granted workflow is defined. */
export type GrantWorkflowSource = "account" | "project";

/**
 * A workflow to grant or preview: an account workflow by its id, or a
 * project's workflow file by project and path (relative to the project root).
 */
export type WorkflowTarget =
  /**
   * An account workflow. `projectId` is a hint, not part of its identity: the
   * project whose catalog the workflows it runs resolve against, as a run in
   * that project would. Without one, a workflow that runs others has no
   * digest (`unfrozen_catalog`).
   */
  | { source: "account"; workflowId: string; projectId?: string }
  | { source: "project"; projectId: string; path: string };

/** One workflow at one version, as a grant, request or event names it. */
export interface WorkflowVersion {
  source: GrantWorkflowSource | "unknown";
  workflowId: string;
  projectId: string;
  path: string;
  /** "wfc1:" and hex; "" when the server sent none. */
  digest: string;
  /** The workflow's current name, from the server; "" when it has none. */
  displayName: string;
}

export type GrantPrincipal = ({ kind: "workflow" } & WorkflowVersion) | { kind: "attended_agent" } | { kind: "unknown" };

export interface ConnectionGrant {
  id: string;
  connectionId: string;
  principal: GrantPrincipal;
  /** The user id of the person who granted it. */
  grantedBy: string;
  /** RFC 3339. */
  createdAt: string;
  /** RFC 3339; "" while live. */
  revokedAt: string;
  /** The access request it approved; "" for a direct grant. */
  requestId: string;
}

export type GrantRequestStatus = "pending" | "approved" | "denied" | "stale" | "unknown";

export interface ConnectionGrantRequest {
  id: string;
  connectionId: string;
  workflow: WorkflowVersion | null;
  /** The user id of the person whose run or action asked. */
  requestedBy: string;
  /** The run that was refused; "" when a person asked. */
  runId: string;
  status: GrantRequestStatus;
  /** RFC 3339. */
  createdAt: string;
}

/** One row of a connection's use log. It never holds a request's path or query: none is stored. */
export interface ConnectionUseEvent {
  id: string;
  kind: string;
  /** "allowed", "denied", "sent" or "error"; "" for an event recorded before outcomes. */
  outcome: string;
  host: string;
  method: string;
  /** 0 until the response arrived, and on events that sent nothing. */
  httpStatus: number;
  runId: string;
  /** "user:<id>", "worker" or "trigger:<id>". */
  actor: string;
  /** The person it is attributed to. */
  userId: string;
  /** RFC 3339. */
  at: string;
  /** The workflow version the use was matched against; null for an agent chat and unmatched uses. */
  principal: WorkflowVersion | null;
  /** Why it was denied or failed (a closed set, see REASON_LABELS); "". */
  reason: string;
}

/** A step of a workflow, or of a workflow it runs, that names the connection. */
export interface ConnectionReference {
  workflowRef: string;
  nodeId: string;
  nodeKind: string;
  urlHosts: string[];
  /** 1-based line in its workflow's definition (WorkflowDefinition.yaml); 0 when unknown. */
  line: number;
  /**
   * The step takes its connection from an expression that does not resolve
   * to this connection from the workflow's defaults: it MAY use it at run
   * time. Read it; the absence of a literal match proves nothing.
   */
  mayName: boolean;
}

/** One project preset the digest covers: an edit to it changes the digest. */
export interface PresetDigest {
  name: string;
  contentHash: string;
  /** Its definition, when the server sends it; "". */
  yaml: string;
}

/** One workflow's definition in a preview: the root, or a workflow it runs. */
export interface WorkflowDefinition {
  /** The workflow's ref; "" for the root. */
  workflowRef: string;
  /** Its name for the heading: the root's display name, else the ref or file. */
  label: string;
  /** Where it is defined ("project", "user", "builtin"); "" when the server did not say. */
  source: string;
  /** A project workflow's file; "". */
  path: string;
  yaml: string;
  /** The steps of this definition that name the connection, each at its line here. */
  references: ConnectionReference[];
}

/** What a grant made now would bind to, for the admin to review. */
export interface DigestPreview {
  /** "" when the workflow cannot be granted (unavailableReason says why). */
  digest: string;
  /** Every step, in any of the definitions, that names the connection. */
  references: ConnectionReference[];
  /**
   * The definitions the digest covers, root first, each with the references
   * whose lines are in it. Today the server sends the root's alone (and a
   * sub-workflow's step with line 0); a server that sends each workflow's
   * definition fills one entry per workflow here.
   */
  definitions: WorkflowDefinition[];
  /** Why it has no digest ("dynamic_ref", "unfrozen_catalog", …; see unavailableMessage); "". */
  unavailableReason: string;
  displayName: string;
  /** The project presets the digest covers, when the closure chooses one at run time. */
  presets: PresetDigest[];
  /** Whether the digest includes the project's presets. */
  presetsCovered: boolean;
}

/**
 * Whether an account workflow's preview, read with no project, shows it runs
 * other workflows: no digest until a project fixes them (`unfrozen_catalog`),
 * or a sub-workflow among its definitions, steps or presets. Only then is the
 * project it runs in asked for: a workflow that runs none is the same in
 * every project.
 */
export function runsOtherWorkflows(preview: DigestPreview): boolean {
  if (preview.unavailableReason === "unfrozen_catalog") return true;
  if (preview.definitions.length > 1 || preview.presets.length > 0) return true;
  const rootRef = preview.definitions[0]?.workflowRef ?? "";
  return preview.references.some((r) => r.nodeKind === "workflow" || (!!r.workflowRef && r.workflowRef !== rootRef));
}

/** The connection fields only its detail read carries until the list does. */
export interface ConnectionAccessDetail {
  /** Who may use it: OWNER (as before access modes) or GRANTS (only granted principals). */
  accessMode: "owner" | "grants";
  allowedHosts: string[];
}

/** A host as the allowed list holds it: lower case, no trailing dot. */
export function normalizeHost(host: string): string {
  return host.trim().toLowerCase().replace(/\.$/, "");
}

/**
 * Whether a step's host is one the credential may be sent to. Unknown
 * (`null`) while the connection's allowed list has not been read: never
 * guessed either way.
 */
export function hostAllowed(host: string, allowedHosts: readonly string[] | null): boolean | null {
  if (allowedHosts === null) return null;
  const wanted = normalizeHost(host);
  return allowedHosts.some((h) => normalizeHost(h) === wanted);
}

/**
 * Whether a person may decide about a connection's grants in this session:
 * only a signed-in person, never an API-key (agent) session, which the
 * server refuses anyway.
 */
export function isPersonSession(identity: { isApiKey: boolean } | null | undefined): boolean {
  return !!identity && !identity.isApiKey;
}

// ── Display helpers ─────────────────────────────────────────────────────────

/** "wfc1:3f9a1c…": a digest's scheme and its first six hex digits. */
export function shortDigest(digest: string): string {
  if (!digest) return "";
  const at = digest.indexOf(":");
  const scheme = at >= 0 ? digest.slice(0, at + 1) : "";
  const hex = at >= 0 ? digest.slice(at + 1) : digest;
  return hex.length > 6 ? `${scheme}${hex.slice(0, 6)}…` : digest;
}

/** A workflow version's name for people: its name, else its file, else its id. */
export function workflowLabel(workflow: WorkflowVersion | null | undefined): string {
  if (!workflow) return "A workflow";
  if (workflow.displayName) return workflow.displayName;
  if (workflow.source === "project" && workflow.path) return workflow.path;
  return workflow.workflowId || "A workflow";
}

/** Where the workflow lives, in a few words: "Account workflow" or "Project shop · .reliant/workflows/x.yaml". */
export function workflowWhere(workflow: WorkflowVersion, projectName?: (id: string) => string | undefined): string {
  if (workflow.source === "account") return "Account workflow";
  if (workflow.source === "project") {
    const name = projectName?.(workflow.projectId) || "a project";
    return `Project ${name}${workflow.path ? ` · ${workflow.path}` : ""}`;
  }
  return "Workflow";
}

/** Why a use was denied or failed, in words (ConnectionEvent.reason). */
export const REASON_LABELS: Readonly<Record<string, string>> = {
  not_granted: "Not granted to this workflow version",
  host_not_allowed: "Host not in the allowed list",
  no_run_source: "The run recorded no workflow source",
  dynamic_ref: "Runs sub-workflows chosen at run time",
  unpinned_expired: "Connection is not pinned to hosts",
};

export function reasonLabel(reason: string): string {
  return REASON_LABELS[reason] ?? reason;
}

/** The kinds the Activity filter offers, in the order it lists them. */
export const EVENT_KIND_OPTIONS: ReadonlyArray<{ value: string; label: string }> = [
  { value: "sent", label: "Request sent" },
  { value: "used", label: "Used" },
  { value: "denied", label: "Denied" },
  { value: "grant_created", label: "Granted" },
  { value: "grant_revoked", label: "Grant revoked" },
  { value: "grant_requested", label: "Access requested" },
  { value: "grant_denied", label: "Request denied" },
];

const KIND_LABELS: Readonly<Record<string, string>> = {
  ...Object.fromEntries(EVENT_KIND_OPTIONS.map((o) => [o.value, o.label])),
  created: "Created",
  refreshed: "Refreshed",
  refresh_failed: "Refresh failed",
  needs_reauth: "Needs sign-in again",
  reconnected: "Reconnected",
  renamed: "Renamed",
  revoked: "Revoked",
  deleted: "Deleted",
  default_changed: "Default changed",
};

export function eventKindLabel(kind: string): string {
  return KIND_LABELS[kind] ?? kind;
}

// ── Errors ──────────────────────────────────────────────────────────────────

/**
 * Whether a decide was refused because the workflow changed since the request
 * was filed (`connection_grant_request_stale`): approving would grant a
 * version nobody reviewed, and the next run files a new request. Branch on
 * the reason, never the message.
 */
export function isStaleGrantRequest(err: unknown): boolean {
  return hasErrorReason(err, "connection_grant_request_stale");
}

/**
 * Whether a grant or an approval was refused because the workflow's digest is
 * no longer the one the admin reviewed (`connection_grant_digest_changed` on
 * GrantConnection, `connection_grant_reviewed_digest_mismatch` on Decide).
 */
export function isReviewedDigestChanged(err: unknown): boolean {
  return hasErrorReason(err, ["connection_grant_digest_changed", "connection_grant_reviewed_digest_mismatch"]);
}

/** Whether an approval or grant was refused for naming no reviewed digest (`connection_grant_review_required`): it needs the review. */
export function isReviewRequired(err: unknown): boolean {
  return hasErrorReason(err, "connection_grant_review_required");
}

/**
 * Whether a preview was refused because the workflow runs a private workflow
 * of its owner (`connection_grant_workflow_not_readable`). Its message says
 * what to do and is shown as the server wrote it.
 */
export function isWorkflowNotReadable(err: unknown): boolean {
  return hasErrorReason(err, "connection_grant_workflow_not_readable");
}

// ── Proto mapping ───────────────────────────────────────────────────────────

const isoOf = (ts: Timestamp | undefined): string => (ts ? timestampDate(ts).toISOString() : "");

function sourceFromProto(source: ProtoWorkflowSource): WorkflowVersion["source"] {
  switch (source) {
    case ProtoWorkflowSource.ACCOUNT:
      return "account";
    case ProtoWorkflowSource.PROJECT:
      return "project";
    default:
      return "unknown";
  }
}

export function workflowVersionFromProto(proto: ProtoWorkflowPrincipal): WorkflowVersion {
  return {
    source: sourceFromProto(proto.source),
    workflowId: proto.workflowId,
    projectId: proto.projectId,
    path: proto.path,
    digest: proto.definitionDigest,
    displayName: proto.displayName,
  };
}

export function grantFromProto(proto: ProtoConnectionGrant): ConnectionGrant {
  const principal: GrantPrincipal =
    proto.principal.case === "workflow"
      ? { kind: "workflow", ...workflowVersionFromProto(proto.principal.value) }
      : proto.principal.case === "attendedAgent"
        ? { kind: "attended_agent" }
        : { kind: "unknown" };
  return {
    id: proto.id,
    connectionId: proto.connectionId,
    principal,
    grantedBy: proto.grantedBy,
    createdAt: isoOf(proto.createdAt),
    revokedAt: isoOf(proto.revokedAt),
    requestId: proto.requestId,
  };
}

function requestStatusFromProto(status: ConnectionGrantRequestStatus): GrantRequestStatus {
  switch (status) {
    case ConnectionGrantRequestStatus.PENDING:
      return "pending";
    case ConnectionGrantRequestStatus.APPROVED:
      return "approved";
    case ConnectionGrantRequestStatus.DENIED:
      return "denied";
    case ConnectionGrantRequestStatus.STALE:
      return "stale";
    default:
      return "unknown";
  }
}

export function grantRequestFromProto(proto: ProtoConnectionGrantRequest): ConnectionGrantRequest {
  return {
    id: proto.id,
    connectionId: proto.connectionId,
    workflow: proto.workflow ? workflowVersionFromProto(proto.workflow) : null,
    requestedBy: proto.requestedBy,
    runId: proto.runId,
    status: requestStatusFromProto(proto.status),
    createdAt: isoOf(proto.createdAt),
  };
}

export function logEventFromProto(proto: ProtoConnectionEvent): ConnectionUseEvent {
  return {
    id: proto.id.toString(),
    kind: proto.kind,
    outcome: proto.outcome,
    host: proto.host,
    method: proto.method,
    httpStatus: proto.httpStatus,
    runId: proto.runId,
    actor: proto.actor,
    userId: proto.userId,
    at: proto.at,
    principal: proto.principal ? workflowVersionFromProto(proto.principal) : null,
    reason: proto.reason,
  };
}

export function previewFromProto(proto: PreviewWorkflowDigestResponse): DigestPreview {
  const references: ConnectionReference[] = proto.references.map((r) => ({
    workflowRef: r.workflowRef,
    nodeId: r.nodeId,
    nodeKind: r.nodeKind,
    urlHosts: [...r.urlHosts],
    line: r.line,
    mayName: r.mayName,
  }));
  return {
    digest: proto.definitionDigest,
    references,
    definitions: definitionsOf(proto, references),
    unavailableReason: proto.digestUnavailableReason,
    displayName: proto.displayName,
    // A preset's yaml is empty when the caller may not read the project: its name and hash still say what is covered.
    presets: proto.presets.map((p) => ({ name: p.name, contentHash: p.contentHash, yaml: p.yaml })),
    presetsCovered: proto.presetsCovered,
  };
}

/**
 * The definitions to show, one per workflow, each with the references whose
 * lines are in it (keyed by workflow_ref). The root comes first: the
 * definition whose yaml is the response's own, else the first one. A
 * reference with no ref is the root's. An older server sends no definitions:
 * then the root alone, from the response's yaml, with the references that
 * have a line.
 */
function definitionsOf(proto: PreviewWorkflowDigestResponse, references: readonly ConnectionReference[]): WorkflowDefinition[] {
  if (proto.definitions.length === 0) {
    return [{ workflowRef: "", label: proto.displayName, source: "", path: "", yaml: proto.yaml, references: references.filter((r) => r.line > 0) }];
  }
  const rootIndex = Math.max(0, proto.definitions.findIndex((d) => d.yaml === proto.yaml));
  const ordered = [proto.definitions[rootIndex], ...proto.definitions.filter((_, i) => i !== rootIndex)];
  const rootRef = ordered[0].workflowRef;
  return ordered.map((d, i) => ({
    workflowRef: d.workflowRef,
    label: i === 0 ? proto.displayName || d.path || d.workflowRef : d.workflowRef || d.path,
    source: d.source,
    path: d.path,
    yaml: d.yaml,
    references: references.filter((r) => r.line > 0 && (r.workflowRef || rootRef) === d.workflowRef),
  }));
}

/**
 * Why a workflow has no digest, in words: the server's own wording for each
 * reason (its refusal of a grant says the same), so the dialog and a refused
 * grant agree.
 */
export const UNAVAILABLE_MESSAGES: Readonly<Record<string, string>> = {
  dynamic_ref: "it runs workflows chosen at run time, so what it can run is not known",
  unresolvable_ref: "a workflow it runs cannot be found or does not parse",
  closure_too_large: "it runs too many workflows, or nests them too deep, to review",
  unfrozen_catalog: "the workflows it runs are only fixed for a run inside a project: preview or request it with the project it runs in",
  builtin_refs_user_workflow: "a builtin workflow it runs runs one of yours",
  presets_unreadable: "the project's presets could not be read",
  shadowed: "another workflow of the same name takes its place when it runs",
  // The server refuses such a preview (connection_grant_workflow_not_readable); its message is shown as written.
};

export function unavailableMessage(reason: string): string {
  return `This workflow cannot be granted a connection: ${UNAVAILABLE_MESSAGES[reason] ?? "its definition cannot be digested"}.`;
}

/** The request's workflow, as the RPCs name one: the server ignores a digest sent in it. */
export function workflowPrincipalOf(target: WorkflowTarget) {
  return target.source === "account"
    ? { source: ProtoWorkflowSource.ACCOUNT, workflowId: target.workflowId, ...(target.projectId ? { projectId: target.projectId } : {}) }
    : { source: ProtoWorkflowSource.PROJECT, projectId: target.projectId, path: target.path };
}

/** The workflow a request asks for, as a target to preview again. */
export function targetOfVersion(workflow: WorkflowVersion): WorkflowTarget | null {
  if (workflow.source === "account" && workflow.workflowId) return { source: "account", workflowId: workflow.workflowId };
  if (workflow.source === "project" && workflow.projectId && workflow.path) return { source: "project", projectId: workflow.projectId, path: workflow.path };
  return null;
}

/** What the grants RPCs need of a connection: which one, and whose. */
export type ConnectionRef = Pick<Connection, "id" | "ownerKind" | "orgId">;

/** An org connection is acted on as that org's (owner_org_id); a personal one names none. */
export function ownerOrgIdOf(connection: Pick<Connection, "ownerKind" | "orgId">): string | undefined {
  return connection.ownerKind === "org" && connection.orgId ? connection.orgId : undefined;
}

// ── Reads ───────────────────────────────────────────────────────────────────

const selectDetail = (response: GetConnectionResponse): ConnectionAccessDetail => ({
  accessMode: response.connection?.accessMode === ConnectionAccessMode.GRANTS ? "grants" : "owner",
  allowedHosts: [...(response.connection?.allowedHosts ?? [])],
});

/** Its access mode and hosts (GetConnection): UNSPECIFIED, from an older server, reads as OWNER. */
export function useConnectionAccessDetail(connection: ConnectionRef, enabled = true) {
  return useQuery(
    connectionServiceQueries.getConnection(
      { id: connection.id, ownerOrgId: ownerOrgIdOf(connection) },
      { enabled, staleTime: 30_000, select: selectDetail },
    ),
  );
}

const selectGrants = (response: ListConnectionGrantsResponse) => response.grants.map(grantFromProto);

/** The connection's live grants. Its administrators only: the server refuses anyone else. */
export function useConnectionGrants(connection: ConnectionRef, enabled = true) {
  return useQuery(
    connectionServiceQueries.listConnectionGrants(
      { connectionId: connection.id, ownerOrgId: ownerOrgIdOf(connection) },
      { enabled, staleTime: 15_000, select: selectGrants },
    ),
  );
}

const selectRequestPage = (response: ListConnectionGrantRequestsResponse) => ({
  requests: response.requests.map(grantRequestFromProto),
  more: response.nextPageToken !== "",
});

/** The connection's pending access requests, newest first (the first 100; `more` when there are others). Its administrators only. */
export function useConnectionGrantRequests(connection: ConnectionRef, enabled = true) {
  return useQuery(
    connectionServiceQueries.listConnectionGrantRequests(
      { connectionId: connection.id, ownerOrgId: ownerOrgIdOf(connection), status: ConnectionGrantRequestStatus.PENDING, limit: 100 },
      { enabled, staleTime: 15_000, select: selectRequestPage },
    ),
  );
}

/** The access requests waiting on the caller, and how many per connection. */
export interface PendingGrantRequests {
  count: number;
  /** More are waiting than one page holds (100): show "100+". */
  more: boolean;
  byConnection: ReadonlyMap<string, number>;
}

/** A count as people read it: "100+" when more are waiting than were counted. */
export function countLabel(count: number, more: boolean): string {
  return more ? `${count}+` : String(count);
}

/**
 * The access requests that wait on the caller: the pending requests of their
 * own connections, plus their active org's when they administer it
 * (`orgAdminOf`). Asked only where they show (`ask`): the Connections nav
 * item's count, and each connection's. Nothing while it loads or when the
 * server refuses, so neither shows a stale or wrong count.
 */
export function usePendingGrantRequests({
  ask,
  orgAdminOf,
  client,
}: {
  ask: boolean;
  orgAdminOf?: string | null;
  /** The QueryClient to read with, for a caller outside a provider (the nav). */
  client?: QueryClient;
}): PendingGrantRequests {
  const pending = { status: ConnectionGrantRequestStatus.PENDING, limit: 100 };
  const options = { enabled: ask, staleTime: 60_000, select: selectRequestPage };
  const mine = useQuery(connectionServiceQueries.listConnectionGrantRequests(pending, options), client);
  const org = useQuery(
    connectionServiceQueries.listConnectionGrantRequests({ ...pending, ownerOrgId: orgAdminOf ?? "" }, { ...options, enabled: ask && !!orgAdminOf }),
    client,
  );
  const mineData = mine.data;
  const orgData = orgAdminOf ? org.data : undefined;
  return useMemo(() => {
    const byConnection = new Map<string, number>();
    const seen = new Set<string>();
    for (const request of [...(mineData?.requests ?? []), ...(orgData?.requests ?? [])]) {
      if (seen.has(request.id)) continue;
      seen.add(request.id);
      byConnection.set(request.connectionId, (byConnection.get(request.connectionId) ?? 0) + 1);
    }
    return { count: seen.size, more: !!mineData?.more || !!orgData?.more, byConnection };
  }, [mineData, orgData]);
}

/**
 * The Connections nav item's count: the access requests waiting on the
 * viewer, their own connections' and, when they administer the active org,
 * its connections'. Asked only where it shows (`ask`: a Settings page).
 */
export function useConnectionRequestsBadge({ ask }: { ask: boolean }): { count: number; more: boolean } {
  // Outside a QueryClientProvider (a nav rendered on its own) it reads the app's one client, as useEngineAppsAccess does.
  const client = useContext(QueryClientContext) ?? appQueryClient;
  // Only a person decides a request, so only a person's nav counts them.
  const identity = useAuthIdentity();
  const asking = ask && isPersonSession(identity);
  const scope = useOrgScope();
  const orgId = scope.ready ? scope.orgId : null;
  // The same query as useMyOrgs (one cache entry), asked only when it matters.
  const orgs = useQuery(
    organizationServiceQueries.listMyOrganizations({}, { enabled: asking && hasControlPlane && orgId !== null, staleTime: 60_000, select: toMyOrgs }),
    client,
  );
  const org = orgs.data?.orgs.find((o) => o.id === orgId);
  const orgAdminOf = org && canAdministerMembers(org.role) ? org.id : null;
  const { count, more } = usePendingGrantRequests({ ask: asking, orgAdminOf, client });
  return useMemo(() => ({ count, more }), [count, more]);
}

/** The Activity tab's filters. */
export interface UseLogFilters {
  /** Keep only these kinds; empty keeps every kind. */
  kinds: string[];
  /** Keep only events at or after this instant (epoch ms); null keeps every one. */
  sinceMs: number | null;
  /** Keep only one run's events; "" keeps every run's. */
  runId: string;
}

export const NO_USE_LOG_FILTERS: UseLogFilters = { kinds: [], sinceMs: null, runId: "" };

export const USE_LOG_PAGE_SIZE = 25;

const selectUseLog = (response: ListConnectionEventsResponse) => ({
  events: response.events.map(logEventFromProto),
  nextPageToken: response.nextPageToken,
});

/**
 * One page of the connection's use log, newest first (`pageToken` "" is the
 * newest page). The previous page stays on screen while the next loads.
 */
export function useConnectionUseLog(connection: ConnectionRef, filters: UseLogFilters, pageToken: string, enabled = true) {
  const request = {
    id: connection.id,
    ownerOrgId: ownerOrgIdOf(connection),
    limit: USE_LOG_PAGE_SIZE,
    kinds: filters.kinds,
    ...(filters.sinceMs !== null ? { since: timestampFromDate(new Date(filters.sinceMs)) } : {}),
    ...(filters.runId.trim() ? { runId: filters.runId.trim() } : {}),
    ...(pageToken ? { pageToken } : {}),
  };
  return useQuery(
    connectionServiceQueries.listConnectionEvents(request, {
      enabled,
      staleTime: 15_000,
      placeholderData: keepPreviousData,
      select: selectUseLog,
    }),
  );
}

/**
 * The digest a grant of `target` would bind to now, with its YAML and the
 * steps that name the connection: what the admin reviews before granting or
 * approving. Not cached for long: the point is that it is current.
 *
 * `requestId` reviews an access request: the server previews the workflow as
 * the request's run had it (its project, machine and precedence), so the
 * digest is the one approving the request recomputes.
 */
export function useWorkflowDigestPreview(connection: ConnectionRef, target: WorkflowTarget | null, requestId?: string) {
  return useQuery(
    connectionServiceQueries.previewWorkflowDigest(
      {
        connectionId: connection.id,
        ownerOrgId: ownerOrgIdOf(connection),
        workflow: target ? workflowPrincipalOf(target) : undefined,
        ...(requestId ? { requestId } : {}),
      },
      // Never refetched behind the admin's back: a digest that changes while they review is a re-review (useReviewedDigest).
      { enabled: !!target, staleTime: 0, gcTime: 30_000, refetchOnWindowFocus: false, select: previewFromProto },
    ),
  );
}

/** A workflow an admin may grant: an account workflow by id. */
export interface AccountWorkflowChoice {
  workflowId: string;
  name: string;
  /** Who saved it, for a teammate's shared workflow; "" for the caller's own. */
  ownerUserId: string;
}

/** A project workflow an admin may grant: its file in the project. */
export interface ProjectWorkflowChoice {
  name: string;
  /** The file, relative to the project root, as ListWorkflows reports it. */
  path: string;
}

/**
 * The account workflows of `orgId` an admin can name in a grant: their own
 * saved workflows in it (ListWorkflows, read in `projectId` because the list
 * is a project's) and the ones teammates shared with it.
 */
export function useAccountWorkflowChoices(projectId: string | undefined, orgId: string | undefined, enabled: boolean) {
  const org = useOrgScope();
  const own = useQuery(
    withOrgFailure(
      workflowServiceQueries.listWorkflows(orgRequest({ projectId: projectId ?? "", includeHidden: true }, org.orgId), {
        enabled: enabled && !!projectId && orgQueryEnabled(org),
        staleTime: WORKFLOW_STALE_TIME_MS,
      }),
      org,
    ),
  );
  const shared = useQuery(
    sharingServiceQueries.listSharedWorkflowDrafts({ orgId: orgId ?? "", limit: 100 }, { enabled: enabled && !!orgId, staleTime: WORKFLOW_STALE_TIME_MS }),
  );
  const choices = useMemo(() => accountChoicesOf(own.data, shared.data, orgId), [own.data, shared.data, orgId]);
  return { choices, isLoading: own.isLoading || shared.isLoading };
}

export function accountChoicesOf(
  own: ListWorkflowsResponse | undefined,
  shared: ListSharedWorkflowDraftsResponse | undefined,
  orgId: string | undefined,
): AccountWorkflowChoice[] {
  const out: AccountWorkflowChoice[] = [];
  // An org's connection is granted only to that org's workflows; a personal one only to workflows in no org.
  const inScope = (workflowOrg: string | undefined) => (orgId ? workflowOrg === orgId : !workflowOrg);
  for (const w of own?.workflows ?? []) {
    if (w.source !== "user" || !w.draftId) continue;
    if (!inScope(w.orgId)) continue;
    out.push({ workflowId: w.draftId, name: w.title || w.name, ownerUserId: "" });
  }
  for (const w of shared?.workflows ?? []) {
    if (!inScope(w.orgId)) continue;
    if (out.some((c) => c.workflowId === w.id)) continue;
    out.push({ workflowId: w.id, name: w.name || w.slug, ownerUserId: w.userId });
  }
  return out.sort((a, b) => a.name.localeCompare(b.name));
}

/** A project's own workflow files (ListWorkflows, source "project"). */
export function useProjectWorkflowChoices(projectId: string | undefined, enabled: boolean) {
  const org = useOrgScope();
  const query = useQuery(
    withOrgFailure(
      workflowServiceQueries.listWorkflows(orgRequest({ projectId: projectId ?? "", includeHidden: true }, org.orgId), {
        enabled: enabled && !!projectId && orgQueryEnabled(org),
        staleTime: WORKFLOW_STALE_TIME_MS,
      }),
      org,
    ),
  );
  const choices = useMemo(() => projectChoicesOf(query.data), [query.data]);
  return { choices, isLoading: query.isLoading };
}

/**
 * A project's workflow files, by the path ListWorkflows reports: the path a
 * grant names the workflow by. A workflow listed without one (a server from
 * before paths) cannot be named, so it is not offered.
 */
export function projectChoicesOf(response: ListWorkflowsResponse | undefined): ProjectWorkflowChoice[] {
  return (response?.workflows ?? [])
    .filter((w) => w.source === "project" && !!w.path)
    .map((w) => ({ name: w.title || w.name, path: w.path! }))
    .sort((a, b) => a.name.localeCompare(b.name));
}

// ── Writes ──────────────────────────────────────────────────────────────────

/** Grant a workflow, bound to the digest the admin reviewed (`reviewedDigest`). */
export function useGrantConnection() {
  return useGrantConnectionRpc();
}

/** End a grant; it takes effect on the next use. */
export function useRevokeConnectionGrant() {
  return useRevokeConnectionGrantRpc();
}

/**
 * A DecideConnectionGrantRequest request. An approval names the digest the
 * admin reviewed (PreviewWorkflowDigest with this request's id): the server
 * refuses one without it (`connection_grant_review_required`) and one that is
 * not both the request's digest and the workflow's current one
 * (`connection_grant_reviewed_digest_mismatch`). A denial needs none.
 */
export function decideRequestOf({
  requestId,
  approve,
  connection,
  reviewedDigest,
}: {
  requestId: string;
  approve: boolean;
  connection: ConnectionRef;
  reviewedDigest?: string;
}) {
  return { id: requestId, approve, ownerOrgId: ownerOrgIdOf(connection), ...(approve && reviewedDigest ? { reviewedDigest } : {}) };
}

/** Approve or deny an access request. Approving is refused when the workflow changed since (isStaleGrantRequest). */
export function useDecideConnectionGrantRequest() {
  return useDecideConnectionGrantRequestRpc();
}

/**
 * Turn members' agent chats' use of the connection on or off.
 *
 * Interim: the Connections list's own hooks (connection-queries.ts) gain a
 * `useSetAttendedAgentAccess` with this signature; this one goes once they do.
 */
export function useSetAttendedAgentAccess() {
  return useSetAttendedAgentAccessRpc();
}
