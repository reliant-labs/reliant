// Copyright (c) 2026 Reliant Labs

/**
 * Observability › Runbooks: the project's runbook pages, grouped by kind
 * (alerts, services, dependencies, pages), each with its description,
 * bindings, store, trust and last revision.
 *
 * Two modes, by the URL:
 *
 *  - the whole index (ListPages), narrowed by text, kind and trust;
 *  - one binding's pages (`?alert=`, `?service=`, `?issue=`, with the
 *    console's `env` scope): ResolvePages, reviewed first. This is what an
 *    alert's runbook_url opens.
 *
 * Hosted pages come from RunbooksService; repo pages (docs/runbooks/) from
 * the running release, through repoRunbooks.ts, which answers none until
 * releases carry them. Routing-free: the console adapter (RunbooksPages.tsx)
 * hands it the scope, the search and the hrefs.
 */

import { useMemo, type ReactNode } from "react";
import { BookOpen, Plus } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterChip, FilterSearch } from "@/components/forge-ui/filter_bar";
import { runbookApp, runbookLabel, useResolvedRunbooks, useRunbookIndex, type RunbookScope } from "@/hooks/runbook-queries";
import { RUNBOOK_KINDS, RUNBOOK_TRUSTS, type Runbook } from "@/services/controlPlane/observability/runbooksApi";

import { formatAgo, formatWhen } from "../format";
import { ObsLoadingRows, StateFrame } from "../ObsStates";
import { useRepoRunbooks } from "./repoRunbooks";
import { AuthorLine, BindingChips, StoreTag, TrustBadge, type RunbookHrefs } from "./RunbookBits";
import { bindingLabel, bindingOf, filterRepoPages, groupByKind, KIND_LABEL, trustOf, TRUST_LABEL, type RunbooksSearch } from "./runbookModel";
import { RunbooksError } from "./RunbookStates";

export interface RunbooksIndexProps {
  scope: RunbookScope;
  /** The console's environment scope: a resolve narrows by it (`all`: no narrowing). */
  env: string;
  search: RunbooksSearch;
  onSearch: (next: RunbooksSearch) => void;
  hrefs: RunbookHrefs;
  /** Start a new hosted page; absent, no New page action. */
  onNew?: () => void;
}

export function RunbooksIndex(props: RunbooksIndexProps) {
  const binding = bindingOf(props.search, props.env);
  return binding ? <BoundPages {...props} keys={binding} /> : <AllPages {...props} />;
}

type Row = { page: Runbook };


/** The index's columns, for any row holding a page (the blended page's rows carry their app too). */
export function runbookColumns<R extends Row>(now: number): DataTableColumn<R>[] {
  return [
    {
      key: "name",
      header: "Page",
      stackTitle: true,
      render: (_, { page }) => (
        <span className="block min-w-0">
          <span className="block truncate font-mono text-sm text-ink group-hover:underline">{runbookLabel(page)}</span>
          {page.description && <span className="block truncate text-xs text-ink-muted">{page.description}</span>}
        </span>
      ),
    },
    { key: "binds", header: "Applies to", render: (_, { page }) => <BindingChips page={page} max={3} /> },
    { key: "store", header: "Store", render: (_, { page }) => <StoreTag store={page.store} /> },
    { key: "trust", header: "Trust", render: (_, { page }) => <TrustBadge trust={trustOf(page)} testId={`runbook-trust-${page.name}`} /> },
    {
      key: "revision",
      header: "Last revision",
      render: (_, { page }) =>
        page.revision ? (
          <span className="block text-xs text-ink-muted">
            <span title={formatWhen(page.revision.createdMs, now)}>
              #{page.revision.number} · {formatAgo(page.revision.createdMs, now)}
            </span>
            <span className="block truncate">
              <AuthorLine author={page.revision.author} />
            </span>
          </span>
        ) : (
          <span className="text-xs text-ink-muted">{page.store === "repo" ? "In the running release" : "—"}</span>
        ),
    },
  ];
}

function PagesTable({ pages, hrefs, label }: { pages: Runbook[]; hrefs: RunbookHrefs; label: string }) {
  const now = Date.now();
  const cols = useMemo(() => runbookColumns<Row>(now), [now]);
  return (
    <DataTable<Row>
      flush
      stacked
      ariaLabel={label}
      columns={cols}
      data={pages.map((page) => ({ page }))}
      getRowKey={({ page }) => `${page.store}:${runbookApp(page) ?? ""}:${page.name}`}
      getRowHref={({ page }) => hrefs.page(page.name, runbookApp(page))}
      getRowLabel={({ page }) => runbookLabel(page)}
      getRowProps={({ page }) => ({ "data-testid": `runbook-row-${page.name}`, "data-store": page.store })}
    />
  );
}

function AllPages({ scope, search, onSearch, hrefs, onNew }: RunbooksIndexProps) {
  const filters = { kind: search.kind, trust: search.trust, text: search.q };
  const hosted = useRunbookIndex(scope, filters);
  const repo = useRepoRunbooks(scope);
  const pages = useMemo(() => [...filterRepoPages(repo.pages, search), ...(hosted.data?.pages ?? [])], [repo.pages, search, hosted.data]);
  const groups = useMemo(() => groupByKind(pages), [pages]);
  const active = [search.q, search.kind, search.trust].filter(Boolean).length;

  const bar = (
    <FilterBar
      label="Filter runbooks"
      active={active}
      onClear={() => onSearch({})}
      testId="runbooks-filters"
      trailing={
        onNew && (
          <Button variant="outline" size="sm" leftIcon={<Plus className="h-3.5 w-3.5" />} onClick={onNew} data-testid="runbooks-new">
            New page
          </Button>
        )
      }
    >
      <FilterSearch value={search.q ?? ""} onChange={(q) => onSearch({ ...search, q: q || undefined })} placeholder="Search names and descriptions" testId="runbooks-search" />
      {RUNBOOK_KINDS.map((kind) => (
        <FilterChip key={kind} on={search.kind === kind} onClick={() => onSearch({ ...search, kind: search.kind === kind ? undefined : kind })} testId={`runbooks-kind-${kind}`}>
          {KIND_LABEL[kind]}
        </FilterChip>
      ))}
      {RUNBOOK_TRUSTS.map((trust) => (
        <FilterChip key={trust} on={search.trust === trust} onClick={() => onSearch({ ...search, trust: search.trust === trust ? undefined : trust })} testId={`runbooks-trust-${trust}`}>
          {TRUST_LABEL[trust]}
        </FilterChip>
      ))}
    </FilterBar>
  );

  let body: ReactNode;
  if (hosted.isLoading) {
    body = (
      <Card padding="none">
        <ObsLoadingRows rows={5} testId="runbooks-loading" />
      </Card>
    );
  } else if (hosted.error && !hosted.data) {
    body = <RunbooksError error={hosted.error} subject="this project's runbooks" onRetry={() => void hosted.refetch()} retrying={hosted.isFetching} />;
  } else if (groups.length === 0) {
    body = active ? (
      <StateFrame icon={<BookOpen className="h-4 w-4" />} title="No pages match these filters" testId="runbooks-none-match" />
    ) : (
      <StateFrame icon={<BookOpen className="h-4 w-4" />} title="No runbook pages yet" testId="runbooks-empty">
        <p>
          A runbook page records what your team knows about an alert, a service or a dependency: what it means, what to check first, what fixed it
          last time. Agents write them after an incident; you can write one here, or with <code className="font-mono text-ink">forge runbook new</code>.
        </p>
      </StateFrame>
    );
  } else {
    body = (
      <div className="space-y-5" data-testid="runbooks-groups">
        {groups.map((group) => (
          <section key={group.kind} className="space-y-2" data-testid={`runbooks-group-${group.kind}`} aria-labelledby={`runbooks-group-${group.kind}-title`}>
            <h2 id={`runbooks-group-${group.kind}-title`} className="text-ui font-medium text-ink-muted">
              {KIND_LABEL[group.kind]} <span className="tabular-nums">· {group.pages.length}</span>
            </h2>
            <Card padding="none">
              <PagesTable pages={group.pages} hrefs={hrefs} label={`${KIND_LABEL[group.kind]} runbooks`} />
            </Card>
          </section>
        ))}
      </div>
    );
  }

  return (
    <div className="space-y-4" data-testid="runbooks-index" data-mode="all">
      {bar}
      {body}
      {hosted.isFetchNextPageError && <p role="alert">More runbooks could not be loaded. Try again.</p>}
      {hosted.hasNextPage && <Button onClick={() => void hosted.fetchNextPage()} disabled={hosted.isFetchingNextPage}>{hosted.isFetchNextPageError ? "Retry loading runbooks" : "Load more runbooks"}</Button>}
      {!repo.available && (
        <p className="text-meta text-ink-muted" data-testid="runbooks-repo-note">
          These are the project&apos;s hosted pages. Pages in the repo (<code className="font-mono">docs/runbooks/</code>) show here too once releases
          carry them; until then <code className="font-mono">forge runbook list</code> lists both.
        </p>
      )}
    </div>
  );
}

function BoundPages({ scope, search, onSearch, hrefs, keys }: RunbooksIndexProps & { keys: NonNullable<ReturnType<typeof bindingOf>> }) {
  const resolved = useResolvedRunbooks(scope, keys);
  const clear = () => onSearch({ ...search, alert: undefined, service: undefined, issue: undefined });
  const pages = resolved.data ?? [];
  return (
    <div className="space-y-4" data-testid="runbooks-index" data-mode="bound">
      <div className="flex flex-wrap items-center gap-2 text-sm" data-testid="runbooks-binding">
        <span className="text-ink-muted">
          Pages for <span className="font-mono text-ink">{bindingLabel(keys)}</span>, reviewed first
        </span>
        <Button variant="ghost" size="sm" onClick={clear} data-testid="runbooks-binding-clear">
          Show every page
        </Button>
      </div>
      {resolved.isLoading ? (
        <Card padding="none">
          <ObsLoadingRows rows={3} testId="runbooks-loading" />
        </Card>
      ) : resolved.error && !resolved.data ? (
        <RunbooksError error={resolved.error} subject="the runbooks for this alert" onRetry={() => void resolved.refetch()} retrying={resolved.isFetching} />
      ) : pages.length === 0 ? (
        <StateFrame icon={<BookOpen className="h-4 w-4" />} title="No runbook page applies to this yet" testId="runbooks-bound-empty">
          <p>
            No live page binds {bindingLabel(keys)}. Write one with what you learn, and bind it in its frontmatter
            {keys.alert ? (
              <>
                {" "}
                (<code className="font-mono text-ink">binds: {`{alerts: [${keys.alert}]}`}</code>)
              </>
            ) : null}
            , so the next responder starts from it.
          </p>
        </StateFrame>
      ) : (
        <Card padding="none">
          <PagesTable pages={pages} hrefs={hrefs} label="Runbooks for this binding" />
        </Card>
      )}
    </div>
  );
}
