// Copyright (c) 2026 Reliant Labs

/**
 * An in-memory RunbooksService on the wire (lib/test-utils mockTransport), so
 * the views' generated reads and writes, runbooksApi.ts's requests and
 * mapping included, run as they do in production. It keeps the server's
 * rules the views depend on: optimistic writes (a stale base is Aborted,
 * runbook_revision_conflict), the secret scan naming its line
 * (runbook_secret), a review pinning the hash, a revert carrying a reviewed
 * revision's review, and ResolvePages answering reviewed pages first.
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { RunbookAuthorKind, RunbookKind, RunbookTrust } from "@/gen/controlplane/services/runbooks/v1/runbooks_pb";
import type { MockHandlers } from "@/lib/test-utils";

const ts = (ms: number) => ({ seconds: BigInt(Math.floor(ms / 1000)), nanos: 0 });
const reason = (r: string) => new Headers({ "x-forge-error-reason": r });

export interface FakeRevision {
  id: string;
  number: number;
  content: string;
  contentHash: string;
  author: { kind: RunbookAuthorKind; userId: string; email: string; agentRunId: string; tokenId: string };
  sources: { issueIds: string[]; traceIds: string[]; prUrls: string[]; chatIds: string[] };
  message: string;
  revertedFromRevisionId: string;
  trust: RunbookTrust;
  review?: { reviewerUserId: string; reviewerEmail: string; reviewedAt: ReturnType<typeof ts>; contentHash: string };
  createdAt: ReturnType<typeof ts>;
}

export interface FakePage {
  id: string;
  name: string;
  description: string;
  kind: RunbookKind;
  binds: { alerts: string[]; services: string[]; issues: string[]; envs: string[] };
  links: string[];
  revisions: FakeRevision[];
  archived?: string;
}

export interface FakeOptions {
  /** The reader holds runbooks:review: ListOrgMemberGrants answers it in `grantable` (undefined: the list is refused). */
  canReview?: boolean;
  pageSize?: number;
}

let seq = 0;
const hashOf = (content: string) => `sha256:${content.length.toString(16).padStart(8, "0")}${(seq++).toString(16)}`;

export function document(name: string, kind: string, body: string, binds = "{alerts: [], services: [], issues: [], envs: []}"): string {
  return `---\nname: ${name}\ndescription: About ${name}\nkind: ${kind}\nbinds: ${binds}\nlinks: []\n---\n${body}`;
}

export function fakePage(name: string, kind: RunbookKind, over: Partial<FakePage> & { body?: string; trust?: RunbookTrust; agent?: boolean } = {}): FakePage {
  const content = document(name, RunbookKind[kind].toLowerCase(), over.body ?? `# ${name}\n\nCheck the dashboard first.\n`);
  const trust = over.trust ?? RunbookTrust.UNREVIEWED;
  const hash = hashOf(content);
  return {
    id: `pg-${name}`,
    name,
    description: `About ${name}`,
    kind,
    binds: over.binds ?? { alerts: [], services: [], issues: [], envs: [] },
    links: over.links ?? [],
    revisions: over.revisions ?? [
      {
        id: `rev-${name}-1`,
        number: 1,
        content,
        contentHash: hash,
        author: over.agent
          ? { kind: RunbookAuthorKind.AGENT, userId: "u-ana", email: "ana@shop.dev", agentRunId: "run-42", tokenId: "" }
          : { kind: RunbookAuthorKind.MEMBER, userId: "u-ana", email: "ana@shop.dev", agentRunId: "", tokenId: "" },
        sources: { issueIds: ["iss-1"], traceIds: ["trace-abcdef0123456789"], prUrls: ["https://github.com/acme/shop/pull/7"], chatIds: [] },
        message: "First version",
        revertedFromRevisionId: "",
        trust,
        review: trust === RunbookTrust.REVIEWED ? { reviewerUserId: "u-bo", reviewerEmail: "bo@shop.dev", reviewedAt: ts(1_700_000_000_000), contentHash: hash } : undefined,
        createdAt: ts(1_700_000_000_000),
      },
    ],
  };
}

/** The fake's handlers, and its store for assertions. */
export function runbooksFake(initial: FakePage[], opts: FakeOptions = {}) {
  const pages = new Map(initial.map((p) => [p.name, p]));
  const calls: { rpc: string; req: Record<string, unknown> }[] = [];
  const current = (p: FakePage) => p.revisions[p.revisions.length - 1];
  const wirePage = (p: FakePage, rev: FakeRevision = current(p), withContent = true) => ({
    id: p.id,
    orgId: "org-1",
    projectId: "shop",
    name: p.name,
    description: p.description,
    kind: p.kind,
    binds: p.binds,
    links: p.links,
    revision: { ...rev, pageId: p.id, content: withContent ? rev.content : "" },
    createdAt: ts(1_700_000_000_000),
    updatedAt: rev.createdAt,
    archivedAt: p.archived !== undefined ? ts(1_700_000_100_000) : undefined,
    archiveNote: p.archived ?? "",
  });
  const live = () => [...pages.values()].filter((p) => p.archived === undefined);
  const find = (name: string) => {
    const p = pages.get(name);
    if (!p) throw new ConnectError("no such runbook page", Code.NotFound);
    return p;
  };
  const write = (p: FakePage, content: string, message: string, revertedFrom?: FakeRevision): FakeRevision => {
    const rev: FakeRevision = {
      id: `rev-${p.name}-${p.revisions.length + 1}`,
      number: p.revisions.length + 1,
      content,
      contentHash: revertedFrom?.contentHash ?? hashOf(content),
      author: { kind: RunbookAuthorKind.MEMBER, userId: "u-me", email: "me@shop.dev", agentRunId: "", tokenId: "" },
      sources: { issueIds: [], traceIds: [], prUrls: [], chatIds: [] },
      message,
      revertedFromRevisionId: revertedFrom?.id ?? "",
      trust: revertedFrom?.trust ?? RunbookTrust.UNREVIEWED,
      review: revertedFrom?.review,
      createdAt: ts(1_700_000_200_000 + p.revisions.length * 1000),
    };
    p.revisions.push(rev);
    return rev;
  };

  const paginate = <T,>(items: T[], token?: string) => {
    const start = Number(token || 0);
    const end = start + (opts.pageSize ?? items.length);
    return { items: items.slice(start, end), nextPageToken: end < items.length ? String(end) : "" };
  };

  const handlers: MockHandlers = {
    "RunbooksService.ListPages": (req: unknown) => {
      const r = req as { kind?: RunbookKind; trust?: RunbookTrust; text?: string; pageToken?: string };
      calls.push({ rpc: "ListPages", req: r as Record<string, unknown> });
      const text = r.text?.toLowerCase();
      const page = paginate(live()
        .filter((p) => (r.kind === undefined || p.kind === r.kind) && (r.trust === undefined || current(p).trust === r.trust))
        .filter((p) => !text || p.name.includes(text) || p.description.toLowerCase().includes(text))
        .map((p) => wirePage(p, current(p), false)), r.pageToken);
      return { pages: page.items, nextPageToken: page.nextPageToken };
    },
    "RunbooksService.GetPage": (req: unknown) => {
      const r = req as { name: string; revisionId?: string };
      calls.push({ rpc: "GetPage", req: r as Record<string, unknown> });
      const p = find(r.name);
      const rev = r.revisionId ? p.revisions.find((x) => x.id === r.revisionId) : current(p);
      if (!rev) throw new ConnectError("no such revision", Code.NotFound);
      return { page: wirePage(p, rev) };
    },
    "RunbooksService.ListRevisions": (req: unknown) => {
      const r = req as { name: string; pageToken?: string };
      calls.push({ rpc: "ListRevisions", req: r as Record<string, unknown> });
      const p = find(r.name);
      const page = paginate([...p.revisions].reverse().map((rev) => ({ ...rev, pageId: p.id })), r.pageToken);
      return { revisions: page.items, nextPageToken: page.nextPageToken };
    },
    "RunbooksService.PutPage": (req: unknown) => {
      const r = req as { content: string; baseRevisionId: string; message: string };
      calls.push({ rpc: "PutPage", req: r as Record<string, unknown> });
      const lines = r.content.split("\n");
      const secret = lines.findIndex((l) => /AKIA[0-9A-Z]{8,}/.test(l));
      if (secret >= 0) {
        throw new ConnectError(
          `line ${secret + 1} looks like a credential (aws access key): runbooks are read by every member and agent of the project and never hold secrets`,
          Code.InvalidArgument,
          reason("runbook_secret")
        );
      }
      const name = /^name: (.+)$/m.exec(r.content)?.[1]?.trim() ?? "";
      if (!name) throw new ConnectError("frontmatter: name is required", Code.InvalidArgument, reason("runbook_invalid_page"));
      let p = pages.get(name);
      if (!r.baseRevisionId) {
        if (p) throw new ConnectError("a runbook page with this name already exists", Code.AlreadyExists);
        p = { ...fakePage(name, RunbookKind.PAGE), revisions: [] };
        pages.set(name, p);
      } else if (!p) throw new ConnectError("no such runbook page", Code.NotFound);
      else if (current(p).id !== r.baseRevisionId) {
        throw new ConnectError(`the page changed since you read it: it is now at revision ${current(p).id}`, Code.Aborted, reason("runbook_revision_conflict"));
      }
      write(p, r.content, r.message);
      return { page: wirePage(p), warnings: [] };
    },
    "RunbooksService.ReviewRevision": (req: unknown) => {
      const r = req as { revisionId: string; contentHash: string };
      calls.push({ rpc: "ReviewRevision", req: r as Record<string, unknown> });
      if (opts.canReview === false) {
        throw new ConnectError(
          "you do not hold the runbooks:review permission in this organization; an organization admin can grant it",
          Code.PermissionDenied,
          new Headers({ "x-forge-error-reason": "scope_missing", "x-forge-error-scopes": "runbooks:review" })
        );
      }
      for (const p of pages.values()) {
        const rev = p.revisions.find((x) => x.id === r.revisionId);
        if (!rev) continue;
        if (rev.contentHash !== r.contentHash) throw new ConnectError("hash mismatch", Code.Aborted, reason("runbook_hash_mismatch"));
        rev.trust = RunbookTrust.REVIEWED;
        rev.review = { reviewerUserId: "u-me", reviewerEmail: "me@shop.dev", reviewedAt: ts(1_700_000_300_000), contentHash: rev.contentHash };
        return { page: wirePage(p), revision: rev };
      }
      throw new ConnectError("no such revision", Code.NotFound);
    },
    "RunbooksService.RevertPage": (req: unknown) => {
      const r = req as { name: string; revisionId: string; baseRevisionId: string; message: string };
      calls.push({ rpc: "RevertPage", req: r as Record<string, unknown> });
      const p = find(r.name);
      if (current(p).id !== r.baseRevisionId) throw new ConnectError("stale", Code.Aborted, reason("runbook_revision_conflict"));
      const from = p.revisions.find((x) => x.id === r.revisionId)!;
      write(p, from.content, r.message, from);
      return { page: wirePage(p) };
    },
    "RunbooksService.ArchivePage": (req: unknown) => {
      const r = req as { name: string; note: string };
      calls.push({ rpc: "ArchivePage", req: r as Record<string, unknown> });
      const p = find(r.name);
      p.archived = r.note;
      return { page: wirePage(p) };
    },
    "RunbooksService.ResolvePages": (req: unknown) => {
      const r = req as { alert: string; service: string; issue: string; issueFingerprint: string; env: string };
      calls.push({ rpc: "ResolvePages", req: r as Record<string, unknown> });
      const hits = live().flatMap((p) => {
        const matched = [
          r.alert && p.binds.alerts.includes(r.alert) ? "alert" : "",
          r.service && p.binds.services.includes(r.service) ? "service" : "",
          (r.issue && p.binds.issues.includes(r.issue)) || (r.issueFingerprint && p.binds.issues.includes(r.issueFingerprint)) ? "issue" : "",
        ].filter(Boolean);
        const inEnv = !r.env || p.binds.envs.length === 0 || p.binds.envs.includes(r.env);
        return matched.length && inEnv ? [{ page: wirePage(p), matched }] : [];
      });
      hits.sort((a, b) => Number(b.page.revision.trust === RunbookTrust.REVIEWED) - Number(a.page.revision.trust === RunbookTrust.REVIEWED) || a.page.name.localeCompare(b.page.name));
      return { pages: hits };
    },
    "AccessTokenService.ListOrgMemberGrants": () => {
      if (opts.canReview === undefined) throw new ConnectError("needs token:read", Code.PermissionDenied);
      return { members: [], grantable: opts.canReview ? ["obs:read", "runbooks:review"] : ["obs:read"] };
    },
  };

  /** Another writer saves a revision of `name` behind the reader's back. */
  const saveBehind = (name: string, body: string) => {
    const p = find(name);
    return write(p, document(name, RunbookKind[p.kind].toLowerCase(), body), "Someone else's edit");
  };

  return { handlers, pages, calls, saveBehind };
}
