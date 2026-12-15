// Copyright (c) 2026 Reliant Labs

/**
 * The Runbooks pages' pure model: the URL's search state, how the index
 * groups pages, a document's frontmatter and body, `[[name]]` links, who
 * wrote a revision, the diff between two revisions, and what a refused write
 * says. Pure, so every rule is testable without rendering.
 *
 * The design is forge docs/proposals/runbooks.md: a page is markdown with YAML
 * frontmatter (§3), hosted pages carry revisions with a trust state and
 * provenance (§8), and telemetry a page quotes sits in a ```telemetry fence,
 * evidence and never instructions (§8, "Prompt injection").
 */

import { diffLines } from "diff";

import type { Runbook, RunbookAuthor, RunbookKind, RunbookResolveKeys, RunbookStore, RunbookTrust } from "@/services/controlPlane/observability/runbooksTypes";
import { RUNBOOK_KINDS, RUNBOOK_TRUSTS } from "@/services/controlPlane/observability/runbooksTypes";

export const KIND_LABEL: Record<RunbookKind, string> = { alert: "Alerts", service: "Services", dependency: "Dependencies", page: "Pages" };
/** One page's kind, in a sentence or a tag. */
export const KIND_NOUN: Record<RunbookKind, string> = { alert: "alert", service: "service", dependency: "dependency", page: "page" };
export const TRUST_LABEL: Record<RunbookTrust, string> = { reviewed: "Reviewed", unreviewed: "Unreviewed" };
export const STORE_LABEL: Record<RunbookStore, string> = { hosted: "Hosted", repo: "Repo" };

// ── The URL ─────────────────────────────────────────────────────────────────

/**
 * The index's search state. `alert`, `service` and `issue` narrow it to the
 * pages bound to one (ResolvePages): an alert's runbook_url is
 * `<console>/forge/p/<project>/observability/runbooks?alert=<rule id>&env=<env>`,
 * and `env` is the console's scope, which the resolve narrows by.
 */
export interface RunbooksSearch {
  q?: string;
  kind?: RunbookKind;
  trust?: RunbookTrust;
  alert?: string;
  service?: string;
  issue?: string;
}

/** One page's search state: an earlier revision to read (`rev`). */
export interface RunbookSearch {
  rev?: string;
}

const isKind = (v: unknown): v is RunbookKind => typeof v === "string" && (RUNBOOK_KINDS as readonly string[]).includes(v);
const isTrust = (v: unknown): v is RunbookTrust => typeof v === "string" && (RUNBOOK_TRUSTS as readonly string[]).includes(v);
const str = (v: unknown): string | undefined => (typeof v === "string" && v.trim() ? v.trim() : undefined);

/** The index's keys out of a raw search, each dropped when it is not one. */
export function pickRunbooksSearch(raw: Record<string, unknown>): RunbooksSearch {
  return {
    q: str(raw.q),
    kind: isKind(raw.kind) ? raw.kind : undefined,
    trust: isTrust(raw.trust) ? raw.trust : undefined,
    alert: str(raw.alert),
    service: str(raw.service),
    issue: str(raw.issue),
  };
}

/** The binding the index is narrowed to, as a resolve's keys, or null for the whole index. */
export function bindingOf(search: RunbooksSearch, env: string): RunbookResolveKeys | null {
  if (!search.alert && !search.service && !search.issue) return null;
  return { alert: search.alert, service: search.service, issue: search.issue, issueFingerprint: search.issue, env };
}

/** "alert error-rate in prod": what a narrowed index is narrowed to. */
export function bindingLabel(keys: RunbookResolveKeys): string {
  const parts = [keys.alert && `alert ${keys.alert}`, keys.service && `service ${keys.service}`, keys.issue && `issue ${keys.issue}`].filter(Boolean);
  const env = keys.env && keys.env !== "all" ? ` in ${keys.env}` : "";
  return `${parts.join(", ")}${env}`;
}

// ── The index ───────────────────────────────────────────────────────────────

export interface RunbookGroup {
  kind: RunbookKind;
  pages: Runbook[];
}

/**
 * Pages grouped by kind, in kind order (alerts, services, dependencies,
 * pages), each group by name. A repo page and a hosted page of one name both
 * show (§4: one owner per page, and a hosted page may shadow a repo one during
 * an incident), the repo page first.
 */
export function groupByKind(pages: readonly Runbook[]): RunbookGroup[] {
  return RUNBOOK_KINDS.flatMap((kind) => {
    const inKind = pages
      .filter((p) => p.kind === kind)
      .sort((a, b) => a.name.localeCompare(b.name) || (a.store === b.store ? 0 : a.store === "repo" ? -1 : 1));
    return inKind.length ? [{ kind, pages: inKind }] : [];
  });
}

/** Repo pages narrowed as the server narrows hosted ones: kind, trust (a repo page is reviewed by its PR) and text. */
export function filterRepoPages(pages: readonly Runbook[], search: Pick<RunbooksSearch, "q" | "kind" | "trust">): Runbook[] {
  const text = search.q?.toLowerCase();
  return pages.filter(
    (p) =>
      (!search.kind || p.kind === search.kind) &&
      (!search.trust || search.trust === "reviewed") &&
      (!text || p.name.toLowerCase().includes(text) || p.description.toLowerCase().includes(text))
  );
}

/** A page's trust: a repo page is reviewed by the PR that merged it; a hosted page by its current revision's review. */
export function trustOf(page: Runbook): RunbookTrust {
  if (page.store === "repo") return "reviewed";
  return page.revision?.trust ?? "unreviewed";
}

/** Every binding of a page as `kind value` chips, envs last. */
export function bindingChips(page: Pick<Runbook, "binds">): { key: string; label: string }[] {
  const { alerts, services, issues, envs } = page.binds;
  return [
    ...alerts.map((v) => ({ key: `alert:${v}`, label: `alert ${v}` })),
    ...services.map((v) => ({ key: `service:${v}`, label: `service ${v}` })),
    ...issues.map((v) => ({ key: `issue:${v}`, label: `issue ${v}` })),
    ...envs.map((v) => ({ key: `env:${v}`, label: `env ${v}` })),
  ];
}

// ── The document ────────────────────────────────────────────────────────────

const FRONTMATTER = /^---\r?\n([\s\S]*?)\r?\n---[ \t]*(?:\r?\n|$)/;

/** A page document's YAML frontmatter and markdown body. A document without frontmatter is all body. */
export function splitDocument(content: string): { frontmatter: string; body: string } {
  const match = FRONTMATTER.exec(content);
  if (!match) return { frontmatter: "", body: content };
  return { frontmatter: match[1], body: content.slice(match[0].length).replace(/^\r?\n/, "") };
}

const FENCE = /^\s{0,3}(`{3,}|~{3,})/;
const WIKI_LINK = /\[\[([^\]\n|]+?)\]\]/g;

/**
 * The body with each `[[name]]` turned into a markdown link to that page,
 * outside code: a fenced block (a ```telemetry quote above all) and an inline
 * code span keep their text verbatim.
 */
export function linkBody(body: string, hrefOf: (name: string) => string): string {
  let fence: string | null = null;
  return body
    .split("\n")
    .map((line) => {
      const opener = FENCE.exec(line);
      if (opener) {
        if (fence === null) fence = opener[1][0];
        else if (opener[1][0] === fence) fence = null;
        return line;
      }
      if (fence !== null) return line;
      // Inline code spans are left alone: split on them and link only the text between.
      return line
        .split(/(`[^`]*`)/)
        .map((part) => (part.startsWith("`") ? part : part.replace(WIKI_LINK, (_, name: string) => `[${name.trim()}](${hrefOf(name.trim())})`)))
        .join("");
    })
    .join("\n");
}

/** What a new hosted page starts as: the format's frontmatter, ready to fill. */
export function newPageTemplate(kind: RunbookKind = "page"): string {
  return [
    "---",
    "name: notes/my-page",
    "description: One line the index shows",
    `kind: ${kind}`,
    "binds: {alerts: [], services: [], issues: [], envs: []}",
    "links: []",
    "---",
    "# What this is",
    "",
    "What to check first, and why.",
    "",
  ].join("\n");
}

// ── Provenance ──────────────────────────────────────────────────────────────

/**
 * Who wrote a revision: "ana@shop.dev", or "Agent run r-42 for ana@shop.dev".
 * An org credential acting for no one is an agent with no person.
 */
export function authorLabel(author: RunbookAuthor | null): string {
  if (!author) return "Unknown author";
  const person = author.email || author.userId;
  if (author.kind === "member") return person || "A member";
  const run = author.agentRunId ? `Agent run ${author.agentRunId}` : "An agent";
  return person ? `${run} for ${person}` : `${run} (an organization credential)`;
}

// ── History ─────────────────────────────────────────────────────────────────

export interface DiffLine {
  kind: "added" | "removed" | "same";
  text: string;
}

/** `before` → `after`, line by line. */
export function diffDocuments(before: string, after: string): DiffLine[] {
  return diffLines(before, after).flatMap((part) =>
    part.value
      .replace(/\n$/, "")
      .split("\n")
      .map((text): DiffLine => ({ kind: part.added ? "added" : part.removed ? "removed" : "same", text }))
  );
}

/** "+4 −1": how much a diff changes. */
export function diffCounts(lines: readonly DiffLine[]): { added: number; removed: number } {
  return { added: lines.filter((l) => l.kind === "added").length, removed: lines.filter((l) => l.kind === "removed").length };
}

// ── Refused writes ──────────────────────────────────────────────────────────

const SECRET_LINE = /\bline (\d+)\b/;

/**
 * The line a runbook_secret refusal names ("line 12 looks like a credential
 * (aws access key): …"), with that line of the document the writer sent, or
 * null when the message names none (a secret in the revision's message or
 * sources).
 */
export function secretLineOf(message: string, content: string): { line: number; text: string } | null {
  const match = SECRET_LINE.exec(message);
  if (!match) return null;
  const line = Number(match[1]);
  const text = content.split("\n")[line - 1];
  return text === undefined ? null : { line, text };
}
