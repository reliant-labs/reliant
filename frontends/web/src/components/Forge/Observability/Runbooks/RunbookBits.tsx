// Copyright (c) 2026 Reliant Labs

/**
 * The small parts every Runbooks surface shares: the trust badge, the store
 * and kind tags, a page's bindings, who wrote a revision and what it was
 * written from. Routing-free: links come in as `RunbookHrefs`.
 */

import type { ReactNode } from "react";
import { Bot, Cloud, ExternalLink, FileCode2, UserRound } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import Tag from "@/components/forge-ui/tag";
import type { Runbook, RunbookAuthor, RunbookSources, RunbookStore, RunbookTrust } from "@/services/controlPlane/observability/runbooksApi";

import { authorLabel, bindingChips, STORE_LABEL, TRUST_LABEL } from "./runbookModel";

/** Where a Runbooks surface links: a page, and the evidence a revision cites. */
export interface RunbookHrefs {
  /** `app`: the member a page is of, over a set of apps (hooks/appSet.tsx); absent, the console's. */
  page: (name: string, app?: string) => string;
  issue: (issueId: string) => string;
  trace: (traceId: string) => string;
  chat: (chatId: string) => string;
}

/**
 * Reviewed or unreviewed, as a state (a dot and a word). Unreviewed is a
 * warning, never an error: it is the normal state of an agent's fresh notes,
 * and says "verify before acting", not "wrong".
 */
export function TrustBadge({ trust, testId }: { trust: RunbookTrust; testId?: string }) {
  return (
    <span data-testid={testId} data-trust={trust} className="inline-flex">
      <Status tone={trust === "reviewed" ? "success" : "warning"} label={TRUST_LABEL[trust]} size="sm" />
    </span>
  );
}

export function StoreTag({ store }: { store: RunbookStore }) {
  return (
    <Tag
      icon={store === "repo" ? <FileCode2 /> : <Cloud />}
      title={store === "repo" ? "In the repo (docs/runbooks/), from the running release: reviewed by its PR" : "Hosted: written in the console, the CLI or by an agent"}
    >
      {STORE_LABEL[store]}
    </Tag>
  );
}

/** A page's bindings: what alerts, services and issues it applies to, and in which environments. */
export function BindingChips({ page, max = 4 }: { page: Pick<Runbook, "binds">; max?: number }) {
  const chips = bindingChips(page);
  if (chips.length === 0) return <span className="text-xs text-ink-muted">Unbound</span>;
  const shown = chips.slice(0, max);
  return (
    <span className="flex flex-wrap gap-1" data-testid="runbook-binds">
      {shown.map((chip) => (
        <Tag key={chip.key} className="font-mono">
          {chip.label}
        </Tag>
      ))}
      {chips.length > shown.length && <span className="text-xs text-ink-muted">+{chips.length - shown.length} more</span>}
    </span>
  );
}

/** Who wrote it: a person, or an agent run and the person it acts for. */
export function AuthorLine({ author }: { author: RunbookAuthor | null }) {
  const Icon = author?.kind === "agent" ? Bot : UserRound;
  return (
    <span className="inline-flex items-center gap-1" data-testid="runbook-author" data-author-kind={author?.kind ?? ""}>
      <Icon className="h-3 w-3 shrink-0" aria-hidden="true" />
      {authorLabel(author)}
    </span>
  );
}

function hasSources(s: RunbookSources): boolean {
  return s.issueIds.length + s.traceIds.length + s.prUrls.length + s.chatIds.length > 0;
}

const SOURCE_LINK = "font-mono text-xs text-ink underline-offset-2 hover:underline";

/** What a revision was written from: the evidence a reader checks it against. */
export function SourcesList({ sources, hrefs }: { sources: RunbookSources; hrefs: RunbookHrefs }) {
  if (!hasSources(sources)) return <p className="text-xs text-ink-muted">No sources were recorded for this revision.</p>;
  const rows: { label: string; items: { key: string; node: ReactNode }[] }[] = [
    {
      label: "Issues",
      items: sources.issueIds.map((id) => ({ key: id, node: <Link href={hrefs.issue(id)} className={SOURCE_LINK}>{id}</Link> })),
    },
    {
      label: "Traces",
      items: sources.traceIds.map((id) => ({ key: id, node: <Link href={hrefs.trace(id)} className={SOURCE_LINK}>{id.slice(0, 16)}</Link> })),
    },
    {
      label: "Pull requests",
      items: sources.prUrls.map((url) => ({
        key: url,
        node: (
          <a href={url} target="_blank" rel="noopener noreferrer" className={`${SOURCE_LINK} inline-flex items-center gap-1`}>
            {prLabel(url)}
            <ExternalLink className="h-3 w-3" aria-hidden="true" />
          </a>
        ),
      })),
    },
    {
      label: "Chats",
      items: sources.chatIds.map((id) => ({ key: id, node: <Link href={hrefs.chat(id)} className={SOURCE_LINK}>{id.slice(0, 12)}</Link> })),
    },
  ];
  return (
    <dl className="grid grid-cols-[auto_1fr] gap-x-4 gap-y-1 text-xs" data-testid="runbook-sources">
      {rows
        .filter((row) => row.items.length > 0)
        .map((row) => (
          <div key={row.label} className="contents">
            <dt className="text-ink-muted">{row.label}</dt>
            <dd className="flex flex-wrap gap-x-3 gap-y-1">
              {row.items.map((item) => (
                <span key={item.key}>{item.node}</span>
              ))}
            </dd>
          </div>
        ))}
    </dl>
  );
}

/** "reliant-labs/reliant#4321" for a GitHub PR URL; the URL otherwise. */
export function prLabel(url: string): string {
  const m = /github\.com\/([^/]+\/[^/]+)\/pull\/(\d+)/.exec(url);
  return m ? `${m[1]}#${m[2]}` : url;
}
