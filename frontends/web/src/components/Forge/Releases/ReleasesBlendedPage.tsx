// Copyright (c) 2026 Reliant Labs

/**
 * RELEASES ACROSS SEVERAL APPS, blended (dev-docs/design/group-console.md):
 * the one-app Releases page (ReleasesList) with every app in scope in it.
 *
 *   header    the DORA figures over the whole group as one StatStrip: ONE
 *             delivery read naming every shown app (DeliveryScope.projectIds)
 *             and the chosen environment's ids across them.
 *   live      what is live where is the Environments page's one matrix
 *             (Overview/EnvironmentsBlendedPage.tsx): with several apps this
 *             page links there ("Where each release is live"); with one it
 *             draws that app's row, as its own Releases page does. Each app's
 *             release list and promotion ledgers are its own reads (a per-app
 *             probe: no read returns several apps' ledgers), the promoters'
 *             names one read for the group.
 *   list      ONE newest-first timeline across the apps
 *             (ListReleases.projects, paged by the server's keyset cursor),
 *             one line per release in the one-app list's columns
 *             (releaseListColumns) plus the app after the version, live in
 *             that app's environments, and opening the release in its app.
 *             Promoting is the release page's (its row menu links there): a
 *             promote plans against the app's own checkout, so it starts in
 *             that app's console.
 *
 * As on the one-app page, a named environment narrows the list to the
 * releases that ran there (`?every` shows the rest); `all` shows every one.
 */

import { useCallback, useMemo, type ReactNode } from "react";
import { useNavigate, useSearch } from "@tanstack/react-router";
import { ArrowRight, Tag as TagIcon } from "lucide-react";

import Button from "@/components/forge-ui/button";
import Card from "@/components/forge-ui/card";
import DataTable from "@/components/forge-ui/data_table";
import { FilterBar, FilterSearch } from "@/components/forge-ui/filter_bar";
import { useObservabilityOrg } from "@/hooks/observability-queries";
import { useReleasesAcross } from "@/hooks/release-queries";
import type { ReleaseRecord } from "@/services/forge/releases";
import type { AppSummary } from "@/services/forge/apps";

import { AppTag, BlendHeader, GroupLink, blendTagged, useBlendScope, useFanOut, type BlendedPageProps } from "../Console/blend";
import { useConsoleNavExtras } from "../Console/consoleNavExtras";
import { orderEnvsBy } from "../Console/envOrder";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import type { SeveralApp } from "../Console/severalProjects";
import { StateFrame } from "../Observability/ObsStates";
import { ReleaseTestsMark, useReleaseTestsColumn } from "../Tests/surfaces/ReleaseTestsColumn";
import { INK_BUTTON, Note, RanInToggle, RowMenu, livePlacesOf, releaseListColumns, type LivePlace, type MenuItem, type ReleaseListRow } from "./releaseParts";
import { ranIn, referenceEnv, shortVersion, type ReleaseEnv, type ReleaseModel, type ReleaseRow } from "./releaseModel";
import { DeliveryStrip, Pipeline, PipelineSkeleton } from "./ReleasesList";
import { usePromoterNames, useReleaseData } from "./useReleaseData";

/** The search keys this page reads: the one-app page's filter and its "every release" switch. */
interface BlendedReleasesSearch {
  q?: string;
  every?: boolean;
}

/** An app's long-lived environments as the release model takes them, from the org-wide read (useApps), in the console's order (`lead` first). */
export function releaseEnvsOf(summary: AppSummary | undefined, lead?: readonly string[]): ReleaseEnv[] {
  const long = (summary?.envs ?? []).filter((env) => !env.preview);
  return orderEnvsBy(long, (env) => ({ name: env.name }), { lead })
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
interface BlendRow extends ReleaseListRow {
  app: SeveralApp;
  /** The release live in the environment its actions name (the scoped one, else the app's reference), to compare with. */
  compare: { env: string; base: string } | null;
}

const releaseHrefOf = (app: string, version: string, extra?: Record<string, unknown>) =>
  extra ? withSearch(consolePath(app, { kind: "release", version }), extra) : consolePath(app, { kind: "release", version });

/** Where `release` runs now in its app: the model's live (and partly live) cells, else the environments' live releases. */
function liveInOf(release: ReleaseRecord, row: ReleaseRow | null, envs: readonly ReleaseEnv[]): LivePlace[] {
  if (!row) return envs.filter((env) => env.current === release.version).map((env) => ({ name: env.name }));
  return livePlacesOf(row, envs);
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
  const { envOrder } = useConsoleNavExtras();
  const shownNames = useMemo(() => scope.shown.map((app) => app.app), [scope.shown]);
  const byApp = useMemo(() => new Map(scope.shown.map((app) => [app.app, app])), [scope.shown]);

  // The promoters' names: one read for every shown app, handed to each app's model.
  const names = usePromoterNames(shownNames, shownNames.length > 0);
  const useAppReleases = (candidate: SeveralApp): AppReleases => {
    const summary = byApp.get(candidate.app)?.summary;
    const lead = useConsoleNavExtras().envOrder;
    const envs = useMemo(() => releaseEnvsOf(summary, lead), [summary, lead]);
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
        const envs = model?.longEnvs ?? releaseEnvsOf(app.summary, envOrder);
        all.push({
          key: `${app.app}/${release.id || release.version}`,
          version: release.version,
          app,
          release,
          row,
          live: liveInOf(release, row, envs),
          compare: compareOf(model, scope.env, release.version),
        });
      }
    }
    const matching = query
      ? all.filter((r) => [r.release.version, r.release.gitCommit, r.release.subject].some((field) => field.toLowerCase().includes(query)))
      : all;
    if (everyRelease) return { rows: matching, hidden: 0 };
    // Ran in the scoped environment: by the app's model where it knows the release, else only if it is live there now.
    const ran = matching.filter((r) => (r.row ? ranIn(r.row, scope.env) : r.live.some((place) => place.name === scope.env)));
    return { rows: ran, hidden: matching.length - ran.length };
  }, [timeline.data, byApp, fan.results, query, everyRelease, scope.env, envOrder]);

  // A server from before control-plane#4015 answers one bounded page with no cursor: this list may miss releases.
  const incomplete = (timeline.data?.pages ?? []).some((page) => page.incomplete);

  const ledgerNotes = scope.shown.flatMap((app) => {
    const failed = fan.results.get(app.app)?.ledgerFailed;
    return failed ? [`${app.name} (${failed})`] : [];
  });

  const tagged = blendTagged(scope);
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
        tagged={tagged}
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
          (!everyRelease && hidden > 0) || timeline.hasNextPage ? (
            <>
              {!everyRelease && hidden > 0 && (
                <>
                  Showing the releases that ran in {scope.env}.{" "}
                  <button type="button" className={INK_BUTTON} onClick={() => onSearch({ every: true })} data-testid="releases-blend-show-hidden">
                    Show {hidden} more that never did
                  </button>{" "}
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
          ) : null
        }
      />
    );
  }

  // One app shown: its own row of what is live where, as on its own Releases page.
  // Several: the Environments page draws them all, in one matrix.
  const solo = tagged ? null : scope.shown[0];
  const soloResult = solo ? fan.results.get(solo.app) : undefined;
  const environmentsHref = withSearch(consolePath(scope.shown[0]?.app ?? props.apps[0]?.app ?? "", { kind: "environments" }), {
    env: scope.env === ENV_ALL ? undefined : scope.env,
  });

  return (
    <div className="space-y-4" data-testid="releases-blended" data-state={timeline.data ? "ready" : "loading"}>
      <BlendHeader title="Releases" scope={scope} />
      {fan.probes}

      {deliveryScope && <DeliveryStrip scope={deliveryScope} where={scope.env === ENV_ALL ? "all environments" : scope.env} loading={org.isLoading} />}

      {solo &&
        (soloResult?.model ? (
          <Pipeline model={soloResult.model} env={scope.env} releaseHref={(version) => releaseHrefOf(solo.app, version)} />
        ) : soloResult?.error ? null : (
          <PipelineSkeleton />
        ))}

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
        <div className="space-y-3">
          <FilterBar
            label="Filter releases"
            active={search.q ? 1 : 0}
            onClear={() => onSearch({ q: undefined })}
            testId="releases-blend-toolbar"
            trailing={
              tagged ? (
                <GroupLink
                  href={environmentsHref}
                  className="group inline-flex h-8 items-center gap-1 text-ui font-medium text-primary-ink hover:underline"
                  data-testid="releases-blend-where-live"
                >
                  Where each release is live
                  <ArrowRight className="size-3.5 transition-transform group-hover:translate-x-0.5" aria-hidden="true" />
                </GroupLink>
              ) : undefined
            }
          >
            <FilterSearch
              value={search.q ?? ""}
              onChange={(q) => onSearch({ q: q || undefined })}
              placeholder="Filter releases"
              label="Filter releases by version, sha or subject"
              className="sm:min-w-64"
              testId="releases-blend-filter"
            />
            {scope.env !== ENV_ALL && (
              <RanInToggle env={scope.env} every={everyRelease} onChange={(every) => onSearch({ every: every || undefined })} testId="releases-blend-chip-env" />
            )}
          </FilterBar>
          {list}
        </div>
      )}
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
  // The Tests column shows once the newest release's tests answer, as on one app's page (Tests/surfaces).
  const probe = useReleaseTestsColumn<ReleaseListRow>(rows[0]?.app.app ?? "", rows[0]?.version);
  const columns = releaseListColumns<BlendRow>({
    env,
    app: tagged ? (r) => <AppTag app={r.app} href={consolePath(r.app.app, { kind: "releases" })} /> : null,
    tests: probe ? { key: "tests", header: "Tests", render: (_, r) => <ReleaseTestsMark project={r.app.app} version={r.version} /> } : null,
    menu: (r) => <RowMenu label={`Actions for ${r.app.name} ${r.release.version}`} items={rowMenu(r)} testId={`release-blend-menu-${r.key}`} />,
  });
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
      {footer && (
        <div className="border-t border-border-subtle px-4 py-2.5 text-meta text-ink-muted" data-testid="releases-blend-footer">
          {footer}
        </div>
      )}
    </Card>
  );
}
