// Copyright (c) 2026 Reliant Labs

/**
 * The console's model of a runbook page (forge docs/proposals/runbooks.md §3,
 * §8): what runbooksApi.ts maps RunbooksService's wire shape into. Its own
 * module, free of the generated client, so the route schemas and the pure
 * model can name the kinds without pulling the client into their chunk.
 */

/** A page's kind (frontmatter `kind`), in the order the index groups them. */
export const RUNBOOK_KINDS = ["alert", "service", "dependency", "page"] as const;
export type RunbookKind = (typeof RUNBOOK_KINDS)[number];

/** A revision's trust state: a person with runbooks:review vouched for exactly this content, or nobody has. */
export const RUNBOOK_TRUSTS = ["reviewed", "unreviewed"] as const;
export type RunbookTrust = (typeof RUNBOOK_TRUSTS)[number];

/**
 * Where a page lives. Hosted pages are this service's; repo pages
 * (`docs/runbooks/` in the project) reach the console only in the running
 * release's bundle, read-only here (repoRunbooks.ts is that seam).
 */
export type RunbookStore = "hosted" | "repo";

export interface RunbookBinds {
  alerts: string[];
  services: string[];
  issues: string[];
  /** Narrows the others to these environments; empty means every environment. */
  envs: string[];
}

export interface RunbookAuthor {
  kind: "member" | "agent";
  /** The member: the person who wrote it, or the one the agent acts for. Empty for an org credential acting for no one. */
  userId: string;
  email: string;
  agentRunId: string;
  tokenId: string;
}

export interface RunbookSources {
  issueIds: string[];
  traceIds: string[];
  prUrls: string[];
  chatIds: string[];
}

export interface RunbookReview {
  reviewerUserId: string;
  reviewerEmail: string;
  reviewedMs: number;
  contentHash: string;
}

export interface RunbookRevision {
  id: string;
  /** 1 for the page's first revision, then 2, 3, ... */
  number: number;
  /** The whole document, frontmatter and body; empty when the read did not carry it. */
  content: string;
  contentHash: string;
  author: RunbookAuthor | null;
  sources: RunbookSources;
  message: string;
  /** Set when a revert wrote this revision: the revision it restored. */
  revertedFromRevisionId: string;
  trust: RunbookTrust;
  review: RunbookReview | null;
  createdMs: number;
}

export interface Runbook {
  id: string;
  name: string;
  description: string;
  kind: RunbookKind;
  binds: RunbookBinds;
  links: string[];
  store: RunbookStore;
  /**
   * The current revision. A repo page's carries only its content (and no id):
   * the PR that merged it is its review and its history.
   */
  revision: RunbookRevision | null;
  createdMs: number;
  updatedMs: number;
  /** Set on an archived page. */
  archivedMs: number;
  archiveNote: string;
  /** From a resolve: which of the asked keys it binds ("alert", "service", "issue"). */
  matched: string[];
}

/** What a resolve asks about. At least one of alert, service, issue and issueFingerprint. */
export interface RunbookResolveKeys {
  alert?: string;
  service?: string;
  issue?: string;
  issueFingerprint?: string;
  /** An environment name; unset (or `all`) applies no env narrowing. */
  env?: string;
}
