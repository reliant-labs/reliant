// Copyright (c) 2026 Reliant Labs

/**
 * ACTIVITY ACROSS SEVERAL APPS, blended (dev-docs/design/group-console.md):
 * the one-app audit log (ActivityPage) as ONE feed, newest first, every
 * event tagged with its app.
 *
 * ActivityService's scope names one project or the whole org (ActivityScope
 * has no project_ids), so each shown app's feed is its own read (a per-app
 * probe, the app's environment in scope), and the page merges them by time.
 * Each app's feed carries the org-wide events too (a token, an alert
 * receiver): they are listed once, tagged as the organization's.
 *
 * Merging paged feeds: an event is shown only once every feed that has more
 * has been read back past it (the WATERMARK, the newest of those feeds'
 * oldest loaded events), so a quiet app's older event never lands above a
 * busy app's newer one still to be read. "Show older" reads the next page of
 * each feed that has one.
 *
 * The audit log's search and filters (Activity/activityUrl-model.ts, in the
 * URL) go to every app's read alike, so each feed and each of its pages is
 * searched by the server, and the merge only orders what they return. Each
 * app's pickers are its own ListActivityFacets, merged by value: across
 * several apps they are not counted, since every app's answer counts the
 * org-wide events again.
 *
 * The same event in several apps (one person promoting the same version to
 * each, Reliant seeing the same issue in each of a monorepo's apps) is ONE
 * row with each app's mark stacked in the app column (foldEvents). Folding
 * is display-only: the feeds, their paging and the filters are unchanged.
 */

import { useEffect, useMemo, useState } from "react";

import Button from "@/components/forge-ui/button";
import { useActivity, useObservabilityOrg } from "@/hooks/observability-queries";
import type { ActivityEvent } from "@/services/controlPlane/observability/activityApi";

import { ProjectMark } from "../../Layout/ProjectMark";
import { ActivityRow } from "../Activity/ActivityFeed";
import {
  ActivityDroppedNote,
  ActivityFilterBar,
  ActivityQueryError,
  activitySearchView,
  combinedSupport,
  pickerFacets,
  useActivitySearch,
  useFeedFacets,
  useLoadedFacets,
  type FeedFacets,
  type SearchSupport,
} from "../Activity/ActivityFilterBar";
import { ACTIVITY_ABOUT, activitySentence } from "../Activity/activityText";
import { ObsLoadingRows } from "../Observability/ObsStates";
import { AppTag, BlendHeader, blendTagged, useBlendScope, useFanOut, type BlendedPageProps } from "./blend";
import { ENV_ALL } from "./envScope";
import { consolePath } from "./paths";
import type { SeveralApp } from "./severalProjects";

/** One app's feed, as its probe publishes it. */
export interface AppActivity {
  /** Newest first: every page read so far. */
  events: readonly ActivityEvent[] | undefined;
  loading: boolean;
  error: string | null;
  hasMore: boolean;
  fetchingMore: boolean;
  more: () => void;
  /** The app's pickers (ListActivityFacets), and whether its control plane applies search. */
  facets: FeedFacets;
}

/** A merged feed's event, with the app it is from (null: an org-wide event). */
export interface BlendedEvent {
  event: ActivityEvent;
  app: SeveralApp | null;
}

/**
 * The feeds merged, newest first, each event once, down to the watermark:
 * the newest oldest-loaded event of the feeds that have more. `held` counts
 * the events read but held below it.
 */
export function mergeFeeds(apps: readonly SeveralApp[], feeds: ReadonlyMap<string, AppActivity>): { events: BlendedEvent[]; held: number } {
  const byProject = new Map(apps.map((app) => [app.app, app]));
  const seen = new Set<string>();
  const all: BlendedEvent[] = [];
  let watermark = -Infinity;
  for (const app of apps) {
    const feed = feeds.get(app.app);
    if (!feed?.events) continue;
    const oldest = feed.events.at(-1);
    if (feed.hasMore && oldest) watermark = Math.max(watermark, oldest.atMs);
    for (const event of feed.events) {
      if (seen.has(event.id)) continue;
      seen.add(event.id);
      // An org-wide event (no project) is the organization's; one of an app out of the page's scope is never listed.
      if (event.project && !byProject.has(event.project)) continue;
      all.push({ event, app: event.project ? byProject.get(event.project)! : null });
    }
  }
  all.sort((a, b) => b.event.atMs - a.event.atMs || a.event.id.localeCompare(b.event.id));
  const events = all.filter((entry) => entry.event.atMs >= watermark);
  return { events, held: all.length - events.length };
}

/** How far apart the same event in several apps may be and still read as one: a fan-out deploy, a triage across a monorepo's apps. */
export const FOLD_WINDOW_MS = 2 * 60_000;

/** One row of the merged feed: its newest event, and the same event in other apps folded into it (newest first). */
export interface BlendedFold {
  first: BlendedEvent;
  also: BlendedEvent[];
}

/**
 * The merged feed (newest first) as rows: the same event in several apps —
 * the same actor, verb and sentence, each from another app, within
 * FOLD_WINDOW_MS of the row's newest — folds into one row at the newest's
 * place. Display-only: the events and each app's own feed are unchanged. An
 * org-wide event is already listed once (mergeFeeds), so it never folds.
 */
export function foldEvents(events: readonly BlendedEvent[]): BlendedFold[] {
  const rows: BlendedFold[] = [];
  const open = new Map<string, BlendedFold>();
  for (const entry of events) {
    const { event, app } = entry;
    const key = app ? `${event.actor.id || event.actor.name || event.actor.kind}\u0000${event.verb}\u0000${activitySentence(event)}` : null;
    const row = key ? open.get(key) : undefined;
    if (row && row.first.event.atMs - event.atMs <= FOLD_WINDOW_MS && ![row.first, ...row.also].some((other) => other.app?.app === app!.app)) {
      row.also.push(entry);
      continue;
    }
    const fresh = { first: entry, also: [] };
    rows.push(fresh);
    if (key) open.set(key, fresh);
  }
  return rows;
}

/** The app column of a folded row: marks wrap within the column; the count keeps its own line. */
function FoldedApps({ apps }: { apps: readonly SeveralApp[] }) {
  const names = apps.map((app) => app.name).join(", ");
  return (
    <span className="inline-flex w-full min-w-0 flex-col items-start gap-1 text-meta text-ink-muted" title={names} aria-label={names} data-testid="activity-blend-apps">
      <span className="flex max-w-full flex-wrap gap-0.5">
        {apps.map((app) => (
          <ProjectMark key={app.app} name={app.name} id={app.key} />
        ))}
      </span>
      <span className="shrink-0">{apps.length} apps</span>
    </span>
  );
}

export function ActivityBlendedPage(props: BlendedPageProps) {
  const scope = useBlendScope(props);
  const org = useObservabilityOrg();
  const orgId = org.orgId;
  // Each shown app's feed scope: its project, in its environment of the page's scope (every one under `all`).
  const feedScopes = useMemo(
    () =>
      new Map(
        scope.shown.map((app) => [app.app, orgId ? { orgId, projectId: app.app, envIds: scope.env === ENV_ALL ? [] : app.envs.map((env) => env.id) } : null]),
      ),
    [orgId, scope.shown, scope.env],
  );
  const { search, onSearch, onFilter } = useActivitySearch();
  // Every feed reads one control plane: what one app's facets say of it is what the page sends to all (activitySearchView).
  const [support, setSupport] = useState<SearchSupport>("pending");
  const { applied, dropped, queryError, filters, filtered } = activitySearchView(search, support);

  const useAppActivity = (app: SeveralApp): AppActivity => {
    const facets = useFeedFacets(feedScopes.get(app.app) ?? null, search);
    const feed = useActivity(feedScopes.get(app.app) ?? null, filters, { enabled: !queryError });
    const pages = feed.data?.pages;
    const events = useMemo(() => pages?.flatMap((page) => page.events), [pages]);
    const error = feed.error && !feed.data ? (feed.error as Error).message || "The control plane did not answer." : null;
    const { isLoading: loading, hasNextPage, isFetchingNextPage: fetchingMore, fetchNextPage } = feed;
    return useMemo(
      () => ({ events, loading, error, hasMore: !!hasNextPage, fetchingMore, more: () => void fetchNextPage(), facets }),
      [events, loading, error, hasNextPage, fetchingMore, fetchNextPage, facets],
    );
  };
  const fan = useFanOut(scope.shown, useAppActivity, { page: props.page });

  const { events } = useMemo(() => mergeFeeds(scope.shown, fan.results), [scope.shown, fan.results]);
  const rows = useMemo(() => foldEvents(events), [events]);
  const feeds = scope.shown.map((app) => ({ app, feed: fan.results.get(app.app) }));
  const failed = feeds.filter(({ feed }) => feed?.error);
  const withMore = feeds.filter(({ feed }) => feed?.hasMore);
  const loading = scope.loading || feeds.some(({ feed }) => !feed || feed.loading);
  const now = Date.now();
  const tagged = blendTagged(scope);
  const loaded = useLoadedFacets(
    useMemo(() => events.map(({ event }) => event), [events]),
    `${orgId}|${scope.shown.map((app) => app.app).join(",")}`,
  );
  const served = useMemo(() => scope.shown.flatMap((app) => fan.results.get(app.app)?.facets ?? []), [scope.shown, fan.results]);
  const facets = pickerFacets(served, loaded);
  const known = combinedSupport(served.map((feed) => feed.support));
  useEffect(() => {
    if (known !== support) setSupport(known);
  }, [known, support]);

  return (
    <div className="space-y-4" data-testid="activity-blended">
      <BlendHeader
        title="Activity"
        scope={scope}
        meta={
          <span className="text-ui text-ink-muted" data-testid="activity-blend-about">
            {ACTIVITY_ABOUT}
          </span>
        }
      />
      {fan.probes}
      {scope.shown.length > 0 && <ActivityFilterBar search={applied} onSearch={onSearch} facets={facets} support={support} />}
      {scope.shown.length > 0 && <ActivityDroppedNote dropped={dropped} testId="activity-blend-dropped" />}
      {scope.shown.length > 0 && (
        <section className="min-w-0 border-t border-border" data-testid="activity-blend-stream">
          {failed.length > 0 && (
            <p className="border-b border-border-subtle px-4 py-2.5 text-meta text-ink-muted" data-testid="activity-blend-failed">
              The activity of {failed.map(({ app }) => app.name).join(", ")} could not be read, so it is not in this feed.
            </p>
          )}
          {queryError ? (
            <ActivityQueryError message={queryError} testId="activity-blend-query-error" />
          ) : events.length === 0 && loading ? (
            <ObsLoadingRows rows={3} testId="activity-blend-loading" />
          ) : events.length === 0 ? (
            <p className="px-4 py-5 text-sm text-ink-muted" data-testid="activity-blend-empty">
              {filtered ? "No events match these filters in" : "Nothing recorded yet in"} {scope.shown.length === 1 ? scope.shown[0]!.name : "these apps"}.
            </p>
          ) : (
            <div data-testid="activity-blend-feed">
              <ol className="divide-y divide-border-subtle">
                {rows.map(({ first: { event, app }, also }) => {
                  // Several apps shown: every row's app in one column (an org-wide event says so there); one app: no column.
                  const from = app ? (
                    also.length > 0 ? (
                      <FoldedApps apps={scope.shown.filter((shown) => shown.app === app.app || also.some((other) => other.app?.app === shown.app))} />
                    ) : (
                      <AppTag app={app} href={consolePath(app.app, { kind: "activity" })} className="max-w-full" />
                    )
                  ) : (
                    <span className="inline-flex h-5 shrink-0 items-center rounded-md border border-border-subtle px-1.5 text-meta text-ink-muted" data-testid="activity-blend-org">
                      Organization
                    </span>
                  );
                  return (
                    <ActivityRow
                      key={event.id}
                      event={event}
                      folded={also.map((other) => other.event)}
                      now={now}
                      onFilter={onFilter}
                      mark={tagged ? from : undefined}
                      tag={!tagged && !app ? from : undefined}
                    />
                  );
                })}
              </ol>
              {withMore.length > 0 && (
                <div className="border-t border-border-subtle px-4 py-2">
                  <Button
                    variant="ghost"
                    size="sm"
                    onClick={() => withMore.forEach(({ feed }) => feed!.more())}
                    loading={withMore.some(({ feed }) => feed!.fetchingMore)}
                    data-testid="activity-blend-more"
                  >
                    Show older
                  </Button>
                </div>
              )}
            </div>
          )}
        </section>
      )}
    </div>
  );
}
