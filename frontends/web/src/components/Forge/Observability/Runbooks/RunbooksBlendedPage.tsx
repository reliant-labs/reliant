// Copyright (c) 2026 Reliant Labs

/**
 * RUNBOOKS ACROSS SEVERAL APPS, blended (dev-docs/design/group-console.md):
 * the one-app index (RunbooksIndex) with every shown app's pages in it,
 * grouped by kind as there, each row tagged with its app and opening the
 * page in that app. RunbooksService lists one project's pages a call, so
 * each app's index is its own read (a per-app probe), narrowed by the same
 * text, kind and trust.
 *
 * With a binding in the URL (`?alert=`, `?service=`, `?issue=`) it is that
 * binding's pages in every app, reviewed first within each, as one list.
 * Writing a page belongs to one app: "New page" is its Runbooks page.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { BookOpen } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterChip, FilterSearch } from "@/components/forge-ui/filter_bar";
import Link from "@/components/forge-ui/link";
import { useObservabilityOrg } from "@/hooks/observability-queries";
import { useResolvedRunbooks, useRunbookIndex } from "@/hooks/runbook-queries";
import { RUNBOOK_KINDS, RUNBOOK_TRUSTS, type Runbook } from "@/services/controlPlane/observability/runbooksApi";

import { AppTag, BlendHeader, blendTagged, mergeTagged, useBlendScope, useFanOut, type BlendedPageProps } from "../../Console/blend";
import { consolePath } from "../../Console/paths";
import type { SeveralApp } from "../../Console/severalProjects";
import { ObsLoadingRows, StateFrame } from "../ObsStates";
import { runbookColumns } from "./RunbooksIndex";
import { bindingLabel, bindingOf, groupByKind, KIND_LABEL, pickRunbooksSearch, TRUST_LABEL, type RunbooksSearch } from "./runbookModel";

/** One app's pages, as its probe publishes them. */
export interface AppRunbooks {
  pages: readonly Runbook[] | undefined;
  loading: boolean;
  error: string | null;
  /** The app has more pages than its first read listed: its own page lists them all. */
  more: boolean;
}

type Row = { page: Runbook; app: SeveralApp };

const pageHref = (row: Row) => consolePath(row.app.app, { kind: "runbook", name: row.page.name });

/** `tagged`: an App column after the name (blendTagged). */
function TaggedPages({ rows, label, tagged }: { rows: Row[]; label: string; tagged: boolean }) {
  const now = Date.now();
  const columns = useMemo<DataTableColumn<Row>[]>(() => {
    const [name, ...rest] = runbookColumns<Row>(now);
    if (!tagged) return [name!, ...rest];
    const app: DataTableColumn<Row> = {
      key: "app",
      header: "App",
      interactive: true,
      render: (_, row) => <AppTag app={row.app} href={consolePath(row.app.app, { kind: "runbooks" })} />,
    };
    return [name!, app, ...rest];
  }, [now, tagged]);
  return (
    <DataTable<Row>
      flush
      stacked
      ariaLabel={label}
      columns={columns}
      data={rows}
      getRowKey={(row) => `${row.app.app}:${row.page.store}:${row.page.name}`}
      getRowHref={pageHref}
      getRowLabel={(row) => `${row.app.name}: ${row.page.name}`}
      getRowProps={(row) => ({ "data-testid": `runbook-row-${row.app.app}-${row.page.name}`, "data-app": row.app.app, "data-store": row.page.store })}
    />
  );
}

export function RunbooksBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const tagged = blendTagged(scope);
  const org = useObservabilityOrg();
  const orgId = org.orgId;
  const raw = useSearch({ strict: false }) as Record<string, unknown>;
  const search = useMemo(() => pickRunbooksSearch(raw), [raw]);
  const navigate = useNavigate();
  const onSearch = useCallback(
    (next: RunbooksSearch) =>
      void navigate({
        to: ".",
        // The scope (env, the app filter) survives; every filter is the new view's.
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, only: prev.only as string | undefined, ...next }),
        replace: true,
      } as never),
    [navigate],
  );
  const binding = bindingOf(search, scope.env);
  const { kind, trust, q } = search;

  const runbookScopes = useMemo(() => new Map(scope.shown.map((app) => [app.app, { orgId, projectId: app.app }])), [orgId, scope.shown]);
  const useAppRunbooks = (app: SeveralApp): AppRunbooks => {
    const runbookScope = runbookScopes.get(app.app) ?? { orgId, projectId: app.app };
    const hosted = useRunbookIndex(runbookScope, { kind, trust, text: q }, !binding);
    const resolved = useResolvedRunbooks(runbookScope, binding ?? {}, !!binding);
    const read = binding ? resolved : hosted;
    const pages = binding ? resolved.data : hosted.data?.pages;
    const error = read.error && !read.data ? (read.error as Error).message || "The control plane did not answer." : null;
    const loading = read.isLoading;
    const more = !binding && !!hosted.hasNextPage;
    return useMemo(() => ({ pages, loading, error, more }), [pages, loading, error, more]);
  };
  const fan = useFanOut(scope.shown, useAppRunbooks, { page: props.page });

  const rows = useMemo(
    () => mergeTagged(scope.shown, fan.results, (result) => result.pages).map(({ app, item }): Row => ({ app, page: item })),
    [scope.shown, fan.results],
  );
  const groups = useMemo(() => {
    const byKind = groupByKind(rows.map((row) => row.page));
    // groupByKind orders each kind's pages by name; the tagged rows follow it, an app's own order within a name.
    return byKind.map((group) => ({ kind: group.kind, rows: group.pages.flatMap((page) => rows.filter((row) => row.page === page)) }));
  }, [rows]);
  const results = scope.shown.map((app) => ({ app, result: fan.results.get(app.app) }));
  const failed = results.filter(({ result }) => result?.error);
  const withMore = results.filter(({ result }) => result?.more);
  const loading = scope.loading || results.some(({ result }) => !result || result.loading);
  const active = [q, kind, trust].filter(Boolean).length;

  let body: ReactNode;
  if (rows.length === 0 && loading) {
    body = (
      <Card padding="none">
        <ObsLoadingRows rows={5} testId="runbooks-blend-loading" />
      </Card>
    );
  } else if (rows.length === 0 && failed.length === results.length) {
    // Every app's read failed: the line above says so; "no pages yet" would be a guess.
    body = null;
  } else if (rows.length === 0) {
    body = binding ? (
      <StateFrame icon={<BookOpen className="h-4 w-4" />} title="No runbook page applies to this yet" testId="runbooks-blend-bound-empty">
        <p>No live page of these apps binds {bindingLabel(binding)}.</p>
      </StateFrame>
    ) : active ? (
      <StateFrame icon={<BookOpen className="h-4 w-4" />} title="No pages match these filters" testId="runbooks-blend-none-match" />
    ) : (
      <StateFrame icon={<BookOpen className="h-4 w-4" />} title="No runbook pages yet" testId="runbooks-blend-empty">
        <p>
          A runbook page records what your team knows about an alert, a service or a dependency. Agents write them after an incident; write one
          in an app&apos;s Runbooks, or with <code className="font-mono text-ink">forge runbook new</code>.
        </p>
      </StateFrame>
    );
  } else if (binding) {
    body = (
      <Card padding="none">
        <TaggedPages rows={rows} label="Runbooks for this binding" tagged={tagged} />
      </Card>
    );
  } else {
    body = (
      <div className="space-y-5" data-testid="runbooks-blend-groups">
        {groups.map((group) => (
          <section key={group.kind} className="space-y-2" data-testid={`runbooks-group-${group.kind}`} aria-labelledby={`runbooks-blend-group-${group.kind}-title`}>
            <h2 id={`runbooks-blend-group-${group.kind}-title`} className="text-ui font-medium text-ink-muted">
              {KIND_LABEL[group.kind]} <span className="tabular-nums">· {group.rows.length}</span>
            </h2>
            <Card padding="none">
              <TaggedPages rows={group.rows} label={`${KIND_LABEL[group.kind]} runbooks`} tagged={tagged} />
            </Card>
          </section>
        ))}
      </div>
    );
  }

  return (
    <div className="space-y-6" data-testid="runbooks-blended">
      <BlendHeader title="Runbooks" scope={scope} />
      {fan.probes}
      {scope.shown.length > 0 && (
        <div className="space-y-4" data-testid="runbooks-index" data-mode={binding ? "bound" : "all"}>
          {binding ? (
            <div className="flex flex-wrap items-center gap-2 text-sm" data-testid="runbooks-binding">
              <span className="text-ink-muted">
                Pages for <span className="font-mono text-ink">{bindingLabel(binding)}</span>, reviewed first in each app
              </span>
              <Button variant="ghost" size="sm" onClick={() => onSearch({ q, kind, trust })} data-testid="runbooks-binding-clear">
                Show every page
              </Button>
            </div>
          ) : (
            <FilterBar label="Filter runbooks" active={active} onClear={() => onSearch({})} testId="runbooks-filters">
              <FilterSearch value={q ?? ""} onChange={(next) => onSearch({ ...search, q: next || undefined })} placeholder="Search names and descriptions" className="sm:min-w-72" testId="runbooks-search" />
              {RUNBOOK_KINDS.map((candidate) => (
                <FilterChip key={candidate} on={kind === candidate} onClick={() => onSearch({ ...search, kind: kind === candidate ? undefined : candidate })} testId={`runbooks-kind-${candidate}`}>
                  {KIND_LABEL[candidate]}
                </FilterChip>
              ))}
              {RUNBOOK_TRUSTS.map((candidate) => (
                <FilterChip key={candidate} on={trust === candidate} onClick={() => onSearch({ ...search, trust: trust === candidate ? undefined : candidate })} testId={`runbooks-trust-${candidate}`}>
                  {TRUST_LABEL[candidate]}
                </FilterChip>
              ))}
            </FilterBar>
          )}
          {failed.length > 0 && (
            <p className="text-meta text-ink-muted" data-testid="runbooks-blend-failed">
              The runbooks of {failed.map(({ app }) => app.name).join(", ")} could not be read, so they are not listed.
            </p>
          )}
          {body}
          {withMore.length > 0 && (
            <p className="text-meta text-ink-muted" data-testid="runbooks-blend-more">
              More pages than listed here in{" "}
              {withMore.map(({ app }, index) => (
                <span key={app.key}>
                  {index > 0 && ", "}
                  <Link className="text-ink underline decoration-ink-muted/25 underline-offset-4 hover:decoration-ink" href={consolePath(app.app, { kind: "runbooks" })}>
                    {app.name}
                  </Link>
                </span>
              ))}
              : each lists all of its own.
            </p>
          )}
        </div>
      )}
    </div>
  );
}
