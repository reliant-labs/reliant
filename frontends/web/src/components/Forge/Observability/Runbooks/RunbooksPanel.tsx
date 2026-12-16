// Copyright (c) 2026 Reliant Labs

/**
 * The Runbooks panel on an issue and an alert: the pages bound to it
 * (ResolvePages), REVIEWED FIRST, each with its trust and what it binds,
 * openable in place so a responder reads what the team knows without leaving
 * the incident. An unreviewed page says so before its body.
 *
 * Shown only while the console shows Runbooks (lib/runbooksFeature.ts), and
 * only in a project: a page belongs to one project, and an org-wide view
 * does not know which.
 */

import type { ReactNode } from "react";
import { ChevronRight } from "lucide-react";

import Card from "@/components/forge-ui/card";
import Link from "@/components/forge-ui/link";
import { runbookApp, runbookLabel, useResolvedRunbooks } from "@/hooks/runbook-queries";
import { runbooksUIEnabled } from "@/lib/runbooksFeature";
import type { RunbookResolveKeys } from "@/services/controlPlane/observability/runbooksApi";

import { ObsLoadingRows } from "../ObsStates";
import { StoreTag, TrustBadge } from "./RunbookBits";
import { RunbookMarkdown } from "./RunbookMarkdown";
import { splitDocument, trustOf } from "./runbookModel";
import { runbooksErrorKind } from "./RunbookStates";

export interface RunbooksPanelProps {
  orgId: string | null;
  /** The forge project the pages belong to; absent (an org-wide view), the panel is not drawn. */
  projectId: string | undefined;
  keys: RunbookResolveKeys;
  /** One page's href. */
  /** One page's href; `app`: the member it is of, over a set of apps (hooks/appSet.tsx). */
  pageHref: (name: string, app?: string) => string;
  /** The index narrowed to these keys. */
  indexHref: string;
  /** What the panel is about, for its empty state: "this issue", "this alert". */
  subject: string;
  testId?: string;
}

/** The panel, or nothing while Runbooks are off or there is no project. */
export function RunbooksPanel(props: RunbooksPanelProps) {
  if (!runbooksUIEnabled() || !props.projectId) return null;
  return <Panel {...props} projectId={props.projectId} />;
}

function Panel({ orgId, projectId, keys, pageHref, indexHref, subject, testId = "runbooks-panel" }: RunbooksPanelProps & { projectId: string }) {
  const resolved = useResolvedRunbooks({ orgId, projectId }, keys);
  let body: ReactNode;
  if (resolved.isLoading) body = <ObsLoadingRows rows={2} testId={`${testId}-loading`} />;
  else if (resolved.error && !resolved.data) {
    body = (
      <p className="px-4 py-3 text-xs text-ink-muted" data-testid={`${testId}-error`}>
        {runbooksErrorKind(resolved.error) === "not-configured" ? "This control plane doesn't serve runbooks yet." : "The runbooks didn't load."}
      </p>
    );
  } else if (!resolved.data?.length) {
    body = (
      <p className="px-4 py-3 text-xs text-ink-muted" data-testid={`${testId}-empty`}>
        No runbook page applies to {subject} yet. When it&apos;s fixed, write down what fixed it, bound to it, so the next responder starts there.
      </p>
    );
  } else {
    body = (
      <ul className="divide-y divide-border-subtle" data-testid={`${testId}-pages`}>
        {resolved.data.map((page) => {
          const trust = trustOf(page);
          const { body: text } = splitDocument(page.revision?.content ?? "");
          return (
            <li key={`${page.store}:${runbookApp(page) ?? ""}:${page.name}`} data-testid={`${testId}-page-${page.name}`} data-trust={trust}>
              <details className="group/runbook">
                <summary className="flex cursor-pointer list-none items-start gap-2 px-4 py-2.5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring [&::-webkit-details-marker]:hidden">
                  <ChevronRight className="mt-0.5 h-3.5 w-3.5 shrink-0 text-ink-muted transition-transform group-open/runbook:rotate-90" aria-hidden="true" />
                  <span className="min-w-0 flex-1 space-y-0.5">
                    <span className="flex flex-wrap items-center gap-2">
                      <span className="break-all font-mono text-xs font-medium text-ink">{runbookLabel(page)}</span>
                      <TrustBadge trust={trust} />
                      {page.store === "repo" && <StoreTag store="repo" />}
                    </span>
                    {page.description && <span className="block text-xs text-ink-muted">{page.description}</span>}
                    {page.matched.length > 0 && <span className="block text-meta text-ink-muted">Bound to its {page.matched.join(" and ")}</span>}
                  </span>
                </summary>
                <div className="space-y-2 px-4 pb-3 pl-9">
                  {trust === "unreviewed" && (
                    <p className="text-xs text-warning-ink">Unreviewed: verify it against its sources before acting on it.</p>
                  )}
                  {text.trim() ? <RunbookMarkdown body={text} hrefOf={(name) => pageHref(name, runbookApp(page))} /> : <p className="text-xs text-ink-muted">This page has no body.</p>}
                  <Link href={pageHref(page.name, runbookApp(page))} className="inline-block text-xs text-ink underline underline-offset-2 hover:no-underline">
                    Open the page, its sources and history
                  </Link>
                </div>
              </details>
            </li>
          );
        })}
      </ul>
    );
  }
  return (
    <Card padding="none" role="region" data-testid={testId} aria-label="Runbooks">
      <div className="flex items-baseline justify-between gap-2 border-b border-border/60 px-4 py-3">
        <div>
          <h4 className="text-sm font-medium text-ink">Runbooks</h4>
          <p className="text-xs text-ink-muted">What the team knows about it, reviewed first.</p>
        </div>
        <Link href={indexHref} className="shrink-0 text-xs text-ink underline-offset-2 hover:underline" data-testid={`${testId}-index`}>
          All runbooks
        </Link>
      </div>
      {body}
    </Card>
  );
}
