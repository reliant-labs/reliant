// Copyright (c) 2026 Reliant Labs

/**
 * RELEASES ACROSS SEVERAL APPS, blended (dev-docs/design/group-console.md):
 * the one-app Releases page (ReleasesList) with every app in scope in it.
 *
 *   header    the DORA facts over the whole group: ONE delivery read naming
 *             every shown app (DeliveryScope.projectIds) and the chosen
 *             environment's ids across them.
 *   pipeline  a row per app, its long-lived environments as the one-app
 *             pipeline's cells (the release live there, how far from prod,
 *             who promoted it and when). Each app's release list and
 *             promotion ledgers are its own reads (a per-app probe: no read
 *             returns several apps' ledgers), the promoters' names one read
 *             for the group.
 *   list      ONE newest-first timeline across the apps
 *             (ListReleases.projects, paged by the server's keyset cursor),
 *             each row tagged with its app, live in that app's environments,
 *             and opening the release in its app. Promoting is the release
 *             page's (its row menu links there): a promote plans against the
 *             app's own checkout, so it starts in that app's console.
 *
 * As on the one-app page, a named environment narrows the list to the
 * releases that ran there (`?every` shows the rest); `all` shows every one.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { Tag as TagIcon } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable, { type DataTableColumn } from "@/components/forge-ui/data_table";
import { FilterBar, FilterChip, FilterSearch } from "@/components/forge-ui/filter_bar";
import { useObservabilityOrg } from "@/hooks/observability-queries";
import { useReleasesAcross } from "@/hooks/release-queries";
import type { ReleaseRecord } from "@/services/forge/releases";
import type { AppSummary } from "@/services/forge/apps";

import { AppTag, BlendHeader, blendTagged, useBlendScope, useFanOut, type BlendedApp, type BlendedPageProps } from "../Console/blend";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { StateFrame } from "../Observability/ObsStates";
import { Ago, ChecksMark, INK_BUTTON, Note, ReleaseTags, RowMenu, type MenuItem } from "./releaseParts";
import { ranIn, referenceEnv, shortVersion, type ReleaseEnv, type ReleaseModel, type ReleaseRow } from "./releaseModel";
import { DeliveryFactsOf, Pipeline } from "./ReleasesList";
import { usePromoterNames, useReleaseData } from "./useReleaseData";

/** The search keys this page reads: the one-app page's filter and its "every release" switch. */
interface BlendedReleasesSearch {
  q?: string;
  every?: boolean;
}

/** An app's long-lived environments as the release model takes them, from the org-wide read (useApps). */
export function releaseEnvsOf(summary: AppSummary | undefined): ReleaseEnv[] {
  return (summary?.envs ?? [])
    .filter((env) => !env.preview)
    .map((env) => ({
      id: env.id,
      name: env.name,
      kind: "long" as const,
      current: env.release,
      promotedAt: env.deployedAt,
      // Who promoted comes from the env's ledger (the model's basePromotion), which every long-lived env has read.
      promotedByActor: "",
      promotedByUserId: "",
    }));
}

/** One app's release model, as its probe publishes it. */
export interface AppReleases {
  model: ReleaseModel | null;
  loading: boolean;
  /** The app's release list could not be read: why. */
  error: string | null;
  /** The environments whose promotion history could not be read, joined. */
  ledgerFailed: string;
}

/** A row of the blended list: a release, its app, and what its app's model knows of it. */
interface BlendRow extends Record<string, unknown> {
  key: string;
  app: SeveralApp;
  release: ReleaseRecord;
  /** The app's model row for it; null when it is older than the app's listed window or the model is loading. */
  row: ReleaseRow | null;
  /** Where it runs now, in its app. */
  liveIn: string[];
  /** The release live in the environment its actions name (the scoped one, else the app's reference), to compare with. */
  compare: { env: string; base: string } | null;
}

const releaseHrefOf = (app: string, version: string, extra?: Record<string, unknown>) =>
  extra ? withSearch(consolePath(app, { kind: "release", version }), extra) : consolePath(app, { kind: "release", version });

/** Where `release` runs now in its app: the model's live (and partly live) cells, else the environments' live releases. */
function liveInOf(release: ReleaseRecord, row: ReleaseRow | null, envs: readonly ReleaseEnv[]): string[] {
  if (!row) return envs.filter((env) => env.current === release.version).map((env) => env.name);
  const live = Object.entries(row.cells)
    .filter(([, cell]) => cell.state === "live" || cell.state === "partial")
    .map(([name]) => name);
  return [...live, ...row.previewsLive];
}

/** What a row's Compare names: the release live in the scoped environment of its app (else its reference one), when that is another. */
function compareOf(model: ReleaseModel | null, env: string, version: string): BlendRow["compare"] {
  if (!model) return null;
  const target = model.longEnvs.some((candidate) => candidate.name === env) ? env : referenceEnv(model.longEnvs)?.name;
  const base = target ? model.pipeline.find((cell) => cell.env.name === target)?.base : null;
  return target && base && base !== version ? { env: target, base } : null;
}

export function ReleasesBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as BlendedReleasesSearch;
  const onSearch = useCallback(
    (next: Partial<BlendedReleasesSearch>) =>
      void navigate({ to: ".", search: (prev: Record<string, unknown>) => ({ ...prev, ...next }), replace: true } as never),
    [navigate],
  );

  const org = useObservabilityOrg();
  const shownNames = useMemo(() => scope.shown.map((app) => app.app), [scope.shown]);
  const byApp = useMemo(() => new Map(scope.shown.map((app) => [app.app, app])), [scope.shown]);

  // The promoters' names: one read for every shown app, handed to each app's model.
  const names = usePromoterNames(shownNames, shownNames.length > 0);
  const useAppReleases = (candidate: SeveralApp): AppReleases => {
    const summary = byApp.get(candidate.app)?.summary;
    const envs = useMemo(() => releaseEnvsOf(summary), [summary]);
    const data = useReleaseData(candidate.app, envs, undefined, names);
    const error = data.releases.error ? (data.releases.error as Error).message || "The control plane did not answer." : null;
    const loading = data.releases.isLoading;
    const ledgerFailed = data.ledgerFailed.join(", ");
    return useMemo(() => ({ model: data.model, loading, error, ledgerFailed }), [data.model, loading, error, ledgerFailed]);
  };
  const fan = useFanOut(scope.shown, useAppReleases, { page: props.page });

  // The group's delivery facts: one read over the shown apps, in the chosen environment across them.
  const deliveryScope = useMemo(() => {
    if (!org.orgId || shownNames.length === 0) return null;
    const envIds = scope.env === ENV_ALL ? [] : scope.shown.flatMap((app) => app.envs.map((env) => env.id));
    return { orgId: org.orgId, projectIds: shownNames, envIds };
  }, [org.orgId, shownNames, scope.env, scope.shown]);

  const timeline = useReleasesAcross(shownNames);
  const everyRelease = scope.env === ENV_ALL || !!search.every;
  const query = (search.q ?? "").trim().toLowerCase();
  const { rows, hidden } = useMemo(() => {
    const all: BlendRow[] = [];
    for (const page of timeline.data?.pages ?? []) {
      for (const release of page.releases) {
        const app = byApp.get(release.project);
        if (!app) continue;
        const model = fan.results.get(app.app)?.model ?? null;
        const row = model?.rows.find((candidate) => candidate.release.version === release.version) ?? null;
        const envs = model?.longEnvs ?? releaseEnvsOf(app.summary);
        all.push({ key: `${app.app}/${release.id || release.version}`, app, release, row, liveIn: liveInOf(release, row, envs), compare: compareOf(model, scope.env, release.version) });
      }
    }
    const matching = query
      ? all.filter((r) => [r.release.version, r.release.gitCommit, r.release.subject].some((field) => field.toLowerCase().includes(query)))
      : all;
    if (everyRelease) return { rows: matching, hidden: 0 };
    // Ran in the scoped environment: by the app's model where it knows the release, else only if it is live there now.
    const ran = matching.filter((r) => (r.row ? ranIn(r.row, scope.env) : r.liveIn.includes(scope.env)));
    return { rows: ran, hidden: matching.length - ran.length };
  }, [timeline.data, byApp, fan.results, query, everyRelease, scope.env]);

  // A server from before control-plane#4015 answers one bounded page with no cursor: this list may miss releases.
  const incomplete = (timeline.data?.pages ?? []).some((page) => page.incomplete);

  const ledgerNotes = scope.shown.flatMap((app) => {
    const failed = fan.results.get(app.app)?.ledgerFailed;
    return failed ? [`${app.name} (${failed})`] : [];
  });

  let list: ReactNode;
  if (timeline.error && !timeline.data) {
    list = (
      <Card className="space-y-3" data-testid="releases-blend-error">
        <p className="text-ui font-medium text-ink">These apps&apos; releases could not be read</p>
        <p className="text-ui text-ink-muted">{(timeline.error as Error).message || "The control plane did not answer."}</p>
        <Button variant="outline" size="sm" onClick={() => void timeline.refetch()} loading={timeline.isFetching}>
          Try again
        </Button>
      </Card>
    );
  } else if (timeline.data && !timeline.hasNextPage && rows.length === 0 && hidden === 0 && !query && !incomplete) {
    list = (
      <StateFrame icon={<TagIcon className="h-4 w-4" />} title="No releases yet" testId="releases-blend-empty">
        <p>
          None of these apps has cut a release. A release is cut the first time an app is deployed through Reliant:{" "}
          <code className="font-mono text-ink">reliant forge env deploy &lt;env&gt;</code> from its checkout.
        </p>
      </StateFrame>
    );
  } else {
    list = (
      <BlendedReleaseTable
        rows={rows}
        tagged={blendTagged(scope)}
        loading={!timeline.data && scope.shown.length > 0}
        env={scope.env}
        empty={
          query ? (
            <>
              No release matches this filter.{" "}
              <button type="button" className={INK_BUTTON} onClick={() => onSearch({ q: undefined })}>
                Clear it
              </button>
            </>
          ) : (
            <>
              No release of these apps has run in {scope.env} yet.{" "}
              <button type="button" className={INK_BUTTON} onClick={() => onSearch({ every: true })}>
                Show every release
              </button>
            </>
          )
        }
        footer={
          <>
            {!everyRelease && (
              <>
                Showing the releases that ran in {scope.env}.
                {hidden > 0 && (
                  <>
                    {" "}
                    <button type="button" className={INK_BUTTON} onClick={() => onSearch({ every: true })} data-testid="releases-blend-show-hidden">
                      Show {hidden} more that never did
                    </button>
                  </>
                )}{" "}
              </>
            )}
            {timeline.hasNextPage && (
              <button
                type="button"
                className={INK_BUTTON}
                onClick={() => void timeline.fetchNextPage()}
                disabled={timeline.isFetchingNextPage}
                data-testid="releases-blend-more"
              >
                {timeline.isFetchingNextPage ? "Loading older releases…" : timeline.isFetchNextPageError ? "Older releases could not be read. Try again" : "Show older releases"}
              </button>
            )}
          </>
        }
      />
    );
  }

  return (
    <div className="space-y-6" data-testid="releases-blended" data-state={timeline.data ? "ready" : "loading"}>
      <BlendHeader
        title="Releases"
        scope={scope}
        meta={
          deliveryScope && (
            <span className="flex flex-wrap gap-x-3 text-ui text-ink-muted">
              <DeliveryFactsOf scope={deliveryScope} where={scope.env === ENV_ALL ? "all environments" : scope.env} loading={org.isLoading} />
            </span>
          )
        }
      />
      {fan.probes}

      {scope.shown.length > 0 && <BlendedPipeline apps={scope.shown} results={fan.results} env={scope.env} tagged={blendTagged(scope)} />}

      {incomplete && (
        <Note tone="warning" testId="releases-blend-incomplete">
          This control plane lists releases across apps without paging them, so this list may miss some. Each app&apos;s own Releases page lists all of its releases.
        </Note>
      )}

      {ledgerNotes.length > 0 && (
        <Note tone="warning" testId="releases-blend-ledger-failed">
          The promotion history of {ledgerNotes.join(", ")} could not be read, so those apps show only what is live now, not what ran before.
        </Note>
      )}

      {scope.shown.length > 0 && (
        <div className="space-y-4">
          <FilterBar label="Filter releases" active={search.q ? 1 : 0} onClear={() => onSearch({ q: undefined })} testId="releases-blend-toolbar">
            <FilterSearch
              value={search.q ?? ""}
              onChange={(q) => onSearch({ q: q || undefined })}
              placeholder="Filter by version, sha or subject"
              label="Filter releases"
              className="sm:min-w-80"
              testId="releases-blend-filter"
            />
            {scope.env !== ENV_ALL && (
              <FilterChip
                on={!search.every}
                onClick={() => onSearch({ every: search.every ? undefined : true })}
                testId="releases-blend-chip-env"
                title={search.every ? `Show only the releases that ran in ${scope.env}` : `Showing the releases that ran in ${scope.env}. Click to show every release.`}
              >
                Ran in {scope.env}
              </FilterChip>
            )}
          </FilterBar>
          {list}
        </div>
      )}
    </div>
  );
}

// ── Pipeline: a row per app ─────────────────────────────────────────────────

/** `tagged`: a row leads with its app's tag only when there are several (blendTagged). */
function BlendedPipeline({ apps, results, env, tagged }: { apps: readonly BlendedApp[]; results: ReadonlyMap<string, AppReleases>; env: string; tagged: boolean }) {
  return (
    <div className="divide-y divide-border overflow-hidden rounded-xl border border-border bg-surface" data-testid="releases-blend-pipeline">
      {apps.map((app) => {
        const result = results.get(app.app);
        const releaseHref = (version: string) => releaseHrefOf(app.app, version);
        return (
          <div key={app.key} className="flex min-w-0 items-stretch" data-testid={`releases-pipeline-${app.app}`}>
            {tagged && (
              <div className="flex w-44 shrink-0 items-center border-r border-border px-4 py-3">
                <AppTag app={app} href={consolePath(app.app, { kind: "releases" })} />
              </div>
            )}
            <div className="min-w-0 flex-1">
              {result?.model && (result.model.pipeline.length > 0 || result.model.previews.length > 0) ? (
                <Pipeline model={result.model} env={env} releaseHref={releaseHref} bare />
              ) : result?.error ? (
                <p className="px-4 py-3 text-ui text-ink-muted">Its releases could not be read: {result.error}</p>
              ) : result && !result.loading ? (
                <p className="px-4 py-3 text-ui text-ink-muted">No long-lived environment recorded yet.</p>
              ) : (
                <div className="space-y-2 px-4 py-3" aria-hidden="true" data-testid={`releases-pipeline-${app.app}-loading`}>
                  <div className="h-3 w-16 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
                  <div className="h-4 w-48 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" />
                </div>
              )}
            </div>
          </div>
        );
      })}
    </div>
  );
}

// ── The list ────────────────────────────────────────────────────────────────

function rowMenu(r: BlendRow): MenuItem[] {
  const version = r.release.version;
  const items: MenuItem[] = [
    // Promoting plans against the app's own checkout: it starts on the release's page in that app.
    { label: `Promote in ${r.app.name}…`, href: releaseHrefOf(r.app.app, version), testId: "release-blend-menu-promote" },
  ];
  if (r.compare) {
    items.push({
      label: `Compare with ${r.compare.env}`,
      detail: shortVersion(r.compare.base),
      testId: "release-blend-menu-compare",
      href: releaseHrefOf(r.app.app, version, { tab: "changes", base: r.compare.base }),
    });
  }
  return items;
}

function BlendedReleaseTable({
  rows,
  tagged,
  loading,
  env,
  empty,
  footer,
}: {
  rows: BlendRow[];
  tagged: boolean;
  loading: boolean;
  env: string;
  empty: ReactNode;
  footer: ReactNode;
}) {
  const columns: DataTableColumn<BlendRow>[] = [
    {
      key: "release",
      header: "Release",
      className: "w-full max-w-0",
      render: (_, r) => (
        <>
          <span className="block truncate font-medium" title={r.release.version}>
            {r.release.subject || "No commit subject recorded"}
          </span>
          <span className="mt-1 flex items-center gap-2 text-xs font-normal text-ink-muted">
            <span title={r.release.version}>{shortVersion(r.release.version)}</span>
            {r.row && <ReleaseTags row={r.row} />}
          </span>
        </>
      ),
    },
    ...(tagged
      ? [
          {
            key: "app",
            header: "App",
            interactive: true,
            render: (_: unknown, r: BlendRow) => <AppTag app={r.app} href={consolePath(r.app.app, { kind: "releases" })} />,
          } satisfies DataTableColumn<BlendRow>,
        ]
      : []),
    { key: "checks", header: "Checks", render: (_, r) => (r.row ? <ChecksMark checks={r.row.checks} /> : <span className="text-ink-muted">—</span>) },
    {
      key: "live",
      header: "Live in",
      render: (_, r) =>
        r.liveIn.length ? (
          <span className="whitespace-nowrap text-ink" data-testid="release-blend-live">
            {r.liveIn.map((name, index) => (
              <span key={name} className={name === env ? "font-medium" : undefined}>
                {index > 0 && ", "}
                {name}
              </span>
            ))}
          </span>
        ) : (
          <span className="text-ink-muted">not live</span>
        ),
    },
    {
      key: "author",
      header: "Author",
      render: (_, r) => (
        <>
          {r.release.author ? <span>{r.release.author}</span> : <span className="text-ink-muted">unknown</span>}
          <span className="text-ink-muted">
            {" · "}
            <Ago at={r.release.createdAt} />
          </span>
        </>
      ),
    },
    {
      key: "actions",
      header: "Actions",
      srHeader: true,
      interactive: true,
      width: "2.5rem",
      className: "px-2",
      render: (_, r) => <RowMenu label={`Actions for ${r.app.name} ${r.release.version}`} items={rowMenu(r)} testId={`release-blend-menu-${r.key}`} />,
    },
  ];
  return (
    <Card padding="none" className="overflow-hidden">
      <div data-testid="releases-blend-table">
        <DataTable<BlendRow>
          flush
          stacked
          ariaLabel="Releases across apps"
          columns={columns}
          data={rows}
          loading={loading}
          pageSize={6}
          emptyMessage={<span data-testid="releases-blend-empty-filtered">{empty}</span>}
          getRowKey={(r) => r.key}
          getRowHref={(r) => releaseHrefOf(r.app.app, r.release.version)}
          getRowLabel={(r) => `${r.app.name}: ${r.release.subject || "No commit subject recorded"} · ${r.release.version}`}
          getRowProps={(r) => ({ "data-testid": `release-blend-row-${r.key}`, "data-app": r.app.app })}
        />
      </div>
      <div className="border-t border-border px-4 py-2.5 text-xs text-ink-muted" data-testid="releases-blend-footer">
        {footer}
      </div>
    </Card>
  );
}
