// GitHub's side: the webhook signature, and the few payload fields the
// reviewer reads (https://docs.github.com/webhooks/webhook-events-and-payloads).

/** The repository a delivery is about. */
export interface GitHubRepository {
  /** owner/repo, as GitHub spells it. */
  full_name: string;
}

export interface GitHubUser {
  login: string;
  /** "User", "Bot" or "Organization". */
  type?: string;
}

/** A `pull_request` delivery. */
export interface PullRequestEvent {
  /** opened, ready_for_review, labeled, synchronize, closed, ... */
  action: string;
  pull_request: {
    number: number;
    draft?: boolean;
    state?: string;
    head: { sha: string };
  };
  /** The label a `labeled` action added. */
  label?: { name: string };
  repository: GitHubRepository;
  sender?: GitHubUser;
}

/** An `issue_comment` delivery: a comment on an issue, or on a pull request's conversation. */
export interface IssueCommentEvent {
  /** created, edited or deleted. */
  action: string;
  issue: {
    number: number;
    /** Present only when the issue is a pull request. */
    pull_request?: { url?: string };
  };
  comment: {
    id: number;
    body: string;
    html_url: string;
    /** The commenter's relation to the repository: OWNER, MEMBER, COLLABORATOR, CONTRIBUTOR, NONE, ... */
    author_association: string;
    user: GitHubUser;
  };
  repository: GitHubRepository;
}

/**
 * Whether `header` (X-Hub-Signature-256: `sha256=<hex>`) is the HMAC-SHA256
 * of `rawBody` under `secret`. Compared in constant time by WebCrypto.
 */
export async function verifyGitHubSignature(rawBody: string, header: string | null, secret: string): Promise<boolean> {
  const m = /^sha256=([0-9a-f]{64})$/i.exec(header?.trim() ?? "");
  if (!m || !secret) return false;
  const signature = new Uint8Array(32);
  for (let i = 0; i < 32; i++) signature[i] = parseInt(m[1]!.slice(i * 2, i * 2 + 2), 16);
  const subtle = await webCrypto();
  const enc = new TextEncoder();
  const key = await subtle.importKey("raw", enc.encode(secret), { name: "HMAC", hash: "SHA-256" }, false, ["verify"]);
  return subtle.verify("HMAC", key, signature, enc.encode(rawBody));
}

// globalThis.crypto is WebCrypto everywhere but Node 18, where it is
// node:crypto's webcrypto.
export async function webCrypto(): Promise<SubtleCrypto> {
  const subtle = (globalThis as { crypto?: Crypto }).crypto?.subtle;
  if (subtle) return subtle;
  const { webcrypto } = await import("node:crypto");
  return webcrypto.subtle as SubtleCrypto;
}
