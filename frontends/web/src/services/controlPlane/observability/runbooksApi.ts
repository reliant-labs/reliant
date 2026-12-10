// Copyright (c) 2026 Reliant Labs

/**
 * control-plane `controlplane.v1.RunbooksService`, mapped into the console's
 * model. The only file that knows its wire shape: the views read the model
 * (Runbook, RunbookRevision) and the hooks (hooks/runbook-queries.ts) build
 * their requests here.
 *
 * A page is a file: markdown with YAML frontmatter, the exact document a repo
 * page (`docs/runbooks/`) holds. The server parses the frontmatter on every
 * write and hands it back parsed (kind, binds, links); trust, authorship and
 * sources are never frontmatter, they are the revision's own fields (forge
 * docs/proposals/runbooks.md §3 and §8).
 *
 * Every call is org-scoped (org_id is verified server-side) and names the
 * forge project (`deploy_environments.project`) the page belongs to.
 */

import type { MessageInitShape } from "@bufbuild/protobuf";

import {
  RunbookAuthorKind as WireAuthorKind,
  RunbookKind as WireKind,
  RunbookTrust as WireTrust,
  type ArchivePageRequestSchema,
  type GetPageRequestSchema,
  type ListPagesRequestSchema,
  type ListPagesResponse,
  type ListRevisionsRequestSchema,
  type ListRevisionsResponse,
  type PutPageRequestSchema,
  type ResolvePagesRequestSchema,
  type ResolvePagesResponse,
  type RevertPageRequestSchema,
  type ReviewRevisionRequestSchema,
  type RunbookAuthor as WireAuthor,
  type RunbookPage as WirePage,
  type RunbookRevision as WireRevision,
} from "@/gen/controlplane/services/runbooks/v1/runbooks_pb";

import { msOf } from "./api";
import type { Runbook, RunbookAuthor, RunbookKind, RunbookResolveKeys, RunbookRevision, RunbookTrust } from "./runbooksTypes";

export * from "./runbooksTypes";

const KIND_OF: Record<WireKind, RunbookKind> = {
  // An unknown kind is listed with the plain pages rather than dropped.
  [WireKind.UNSPECIFIED]: "page",
  [WireKind.ALERT]: "alert",
  [WireKind.SERVICE]: "service",
  [WireKind.DEPENDENCY]: "dependency",
  [WireKind.PAGE]: "page",
};

const WIRE_KIND: Record<RunbookKind, WireKind> = {
  alert: WireKind.ALERT,
  service: WireKind.SERVICE,
  dependency: WireKind.DEPENDENCY,
  page: WireKind.PAGE,
};

const WIRE_TRUST: Record<RunbookTrust, WireTrust> = {
  reviewed: WireTrust.REVIEWED,
  unreviewed: WireTrust.UNREVIEWED,
};

/** Anything but REVIEWED is unreviewed: an unknown state is never presented as vouched for. */
const trustOf = (t: WireTrust): RunbookTrust => (t === WireTrust.REVIEWED ? "reviewed" : "unreviewed");

function mapAuthor(a: WireAuthor | undefined): RunbookAuthor | null {
  if (!a) return null;
  return { kind: a.kind === WireAuthorKind.AGENT ? "agent" : "member", userId: a.userId, email: a.email, agentRunId: a.agentRunId, tokenId: a.tokenId };
}

export function mapRevision(r: WireRevision): RunbookRevision {
  const s = r.sources;
  return {
    id: r.id,
    number: r.number,
    content: r.content,
    contentHash: r.contentHash,
    author: mapAuthor(r.author),
    sources: { issueIds: [...(s?.issueIds ?? [])], traceIds: [...(s?.traceIds ?? [])], prUrls: [...(s?.prUrls ?? [])], chatIds: [...(s?.chatIds ?? [])] },
    message: r.message,
    revertedFromRevisionId: r.revertedFromRevisionId,
    trust: trustOf(r.trust),
    review: r.review
      ? { reviewerUserId: r.review.reviewerUserId, reviewerEmail: r.review.reviewerEmail, reviewedMs: msOf(r.review.reviewedAt), contentHash: r.review.contentHash }
      : null,
    createdMs: msOf(r.createdAt),
  };
}

export function mapPage(p: WirePage, matched: readonly string[] = []): Runbook {
  return {
    id: p.id,
    name: p.name,
    description: p.description,
    kind: KIND_OF[p.kind] ?? "page",
    binds: { alerts: [...(p.binds?.alerts ?? [])], services: [...(p.binds?.services ?? [])], issues: [...(p.binds?.issues ?? [])], envs: [...(p.binds?.envs ?? [])] },
    links: [...p.links],
    store: "hosted",
    revision: p.revision ? mapRevision(p.revision) : null,
    createdMs: msOf(p.createdAt),
    updatedMs: msOf(p.updatedAt),
    archivedMs: msOf(p.archivedAt),
    archiveNote: p.archiveNote,
    matched: [...matched],
  };
}

export const toRunbookList = (res: ListPagesResponse): { pages: Runbook[]; nextPageToken: string } => ({
  pages: res.pages.map((p) => mapPage(p)),
  nextPageToken: res.nextPageToken,
});

export const toResolvedRunbooks = (res: ResolvePagesResponse): Runbook[] =>
  res.pages.flatMap((r) => (r.page ? [mapPage(r.page, r.matched)] : []));

export const toRunbookRevisions = (res: ListRevisionsResponse): RunbookRevision[] => res.revisions.map(mapRevision);

/** The index's filters. All optional: none lists every live page. */
export interface RunbookListFilters {
  kind?: RunbookKind;
  trust?: RunbookTrust;
  text?: string;
}

/** The most a page of the index holds (the server's cap). */
export const RUNBOOK_LIST_PAGE_SIZE = 500;

export function listPagesRequest(orgId: string, projectId: string, f: RunbookListFilters = {}): MessageInitShape<typeof ListPagesRequestSchema> {
  return {
    orgId,
    projectId,
    kind: f.kind ? WIRE_KIND[f.kind] : undefined,
    trust: f.trust ? WIRE_TRUST[f.trust] : undefined,
    text: f.text?.trim() || undefined,
    pageSize: RUNBOOK_LIST_PAGE_SIZE,
  };
}

export function hasResolveKey(k: RunbookResolveKeys): boolean {
  return !!(k.alert || k.service || k.issue || k.issueFingerprint);
}

export function resolvePagesRequest(orgId: string, projectId: string, k: RunbookResolveKeys): MessageInitShape<typeof ResolvePagesRequestSchema> {
  return {
    orgId,
    projectId,
    alert: k.alert ?? "",
    service: k.service ?? "",
    issue: k.issue ?? "",
    issueFingerprint: k.issueFingerprint ?? "",
    env: k.env && k.env !== "all" ? k.env : "",
  };
}

export function getPageRequest(orgId: string, projectId: string, name: string, revisionId?: string): MessageInitShape<typeof GetPageRequestSchema> {
  return { orgId, projectId, name, revisionId: revisionId || undefined };
}

/** A page's history, with each revision's content: the diff and the revert read it. */
export function listRevisionsRequest(orgId: string, projectId: string, name: string): MessageInitShape<typeof ListRevisionsRequestSchema> {
  return { orgId, projectId, name, includeContent: true, pageSize: 200 };
}

export function putPageRequest(
  orgId: string,
  projectId: string,
  input: { content: string; baseRevisionId: string; message: string }
): MessageInitShape<typeof PutPageRequestSchema> {
  return { orgId, projectId, content: input.content, baseRevisionId: input.baseRevisionId, message: input.message.trim() };
}

/** The review pins the hash of the content the reviewer read: the revision on screen, never a later one. */
export function reviewRevisionRequest(orgId: string, revision: Pick<RunbookRevision, "id" | "contentHash">): MessageInitShape<typeof ReviewRevisionRequestSchema> {
  return { orgId, revisionId: revision.id, contentHash: revision.contentHash };
}

export function revertPageRequest(
  orgId: string,
  projectId: string,
  input: { name: string; revisionId: string; baseRevisionId: string; message: string }
): MessageInitShape<typeof RevertPageRequestSchema> {
  return { orgId, projectId, name: input.name, revisionId: input.revisionId, baseRevisionId: input.baseRevisionId, message: input.message.trim() };
}

export function archivePageRequest(orgId: string, projectId: string, name: string, note: string): MessageInitShape<typeof ArchivePageRequestSchema> {
  return { orgId, projectId, name, note: note.trim() };
}
