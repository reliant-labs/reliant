// Copyright (c) 2025 Reliant Labs

/**
 * The Observability views: Errors · Sessions · Logs · Traces · AI sessions · Review queues · Profiles over
 * one time window for one SCOPE, and Alerts (what fires, the rules each
 * environment declares, silences and receivers). Errors is the issue inbox
 * (IssuesService), browser and server; Sessions are real-user browser
 * sessions with their masked replays (RumService).
 *
 * Every time-series chart carries the release markers of its scope (one
 * ListReleases per scope and window, through ObsChartMarkersProvider), and any
 * promotion opens a before/after comparison over the current view — the
 * server's release-health verdict (GetReleaseHealth).
 *
 * ── ONE PAGE OF THE CONSOLE ─────────────────────────────────────────────────
 *
 * The panel is mounted by a console (Console/ObservabilityHost, a
 * workload's tabs, and the org's Org/OrgObservabilityPage): the console nav
 * picks the view, so the panel draws no view tabs. In an app's console its
 * top bar is the environment scope, so the panel draws no environment
 * picker; org-wide, where apps and environments are filters on the page, it
 * draws both. There is one component and one URL shape (obsSearch.ts).
 *
 * It is the default export of its own chunk, loaded only when a page shows it,
 * so uPlot, TanStack Table and every view here cost the rest of the app nothing.
 *
 * ── ONE "NOT SET UP" ANSWER, SAID ONCE ──────────────────────────────────────
 *
 * Until control-plane provisions the org's telemetry store, every RPC answers
 * FailedPrecondition. That is a fact about the organization, not about a view,
 * so the panel asks once (the overview, a cache entry every view shares) and,
 * when that is the answer, shows the explanation in place of all the views
 * rather than one copy each.
 *
 * "Set up, but nothing has arrived yet" is the same kind of fact (about the
 * scope, not a view), so it is asked once too (useNothingArrived, a week of
 * GetServiceSignals) and answered once, in place of the telemetry views. Both
 * lead with what the current view will show (ObsStates' OBS_TOPICS), then how
 * to get data onto it.
 */

import { useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { RefreshCw } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { observabilityServiceKeys } from "@/hooks/controlplane/observability-service-hooks_gen";
import { activityKeys, deliveryKeys, invalidateObsScope, issueKeys, useObservabilityOrg, useServiceOverview } from "@/hooks/observability-queries";
import { rumServiceKeys } from "@/hooks/controlplane/rum-service-hooks_gen";
import { scoresServiceKeys } from "@/hooks/controlplane/scores-service-hooks_gen";
import type { Promotion } from "@/services/controlPlane/observability/deliveryTypes";
import type { ObsScope } from "@/services/controlPlane/observability/types";
import { obsErrorKind } from "@/services/controlPlane/observability/errors";
import { RANGE_LABELS, RANGE_PRESETS, rangeOf, type RangeRead } from "@/services/controlPlane/observability/window";
import { RangeCapNote } from "./RangeCapNote";

/** The views that read telemetry kept for less than the longest preset, and what they call it. */
const VIEW_RANGE_READS: Partial<Record<string, { read: RangeRead; subject: string }>> = {
  overview: { read: "overview", subject: "Requests and errors are" },
  logs: { read: "logs", subject: "Logs are" },
  traces: { read: "traces", subject: "Traces are" },
  ai: { read: "traces", subject: "AI traces are" },
};
import { AlertNotifications } from "./AlertNotifications";
import { ObsAskContextValue } from "./AskReliant/askReliantContext";
import { AlertsView } from "./AlertsView";
import { ObsChartMarkersProvider } from "./charts/UPlotChart";
import { compareParam, healthWindowOf, parseCompareParam } from "./deliveryScope";
import { ErrorsView } from "./Errors/ErrorsView";
import { LogsView } from "./LogsView";
import { filterParam, filterTokensOf, groupByOf, groupByParam, scopeFiltersOf } from "./obsFilters";
import {
  alertsTabOf,
  GROUPABLE_VIEWS,
  issuePlatformOf,
  issueSortOf,
  issueStatusesOf,
  OBS_VIEW_LABELS,
  severitiesOf,
  viewOf,
  type ObsNavigate,
  type ObsSearch,
  type ObsView,
} from "./obsSearch";
import { Foldable } from "./detailDensity";
import { envIdsOf, orgPickerEnvironments, orgSelectionIsEmpty, placeEnvironments, type ObsPlace } from "./obsPlace";
import { ObsScopeBar } from "./ObsScopeBar";
import { ObsQuotaBanner, ObsError, ObsLoadingRows, ObsNoAppEnvironments, ObsNothingYet, ObsNotSetUp } from "./ObsStates";
import { OverviewView } from "./OverviewView";
import { ProfilesView } from "./ProfilesView";
import { ReleaseComparison } from "./ReleaseComparison";
import { useReleaseMarkers } from "./releaseMarkers";
import { ReleaseStrip } from "./ReleaseStrip";
import { ReleaseSkewChart } from "./ReleaseSkewChart";
import { useNothingArrived } from "./serviceSignals";
import { SessionsView } from "./Sessions/SessionsView";
import { TracesView } from "./TracesView";
import { AISessionsView } from "./genai/AISessionsView";
import { ReviewInboxView } from "./genai/ReviewInboxView";
import { GraphView } from "./Graph/GraphView";
import { NO_CLIENT_FILTERS } from "./ClientFilters";
import { CONTROL_FIELD } from "../controlStyles";

export type { ObsEnvironment, ObsPlace } from "./obsPlace";

/** The views with time-series charts, where release markers are drawn and listed. */
const MARKED_VIEWS: readonly ObsView[] = ["overview"];

/**
 * The views that read the scope's telemetry, so "nothing has arrived yet" is
 * true of them (not Alerts). Not Sessions: its own empty state says how to turn
 * replay on, which a brand-new project needs most.
 */
const NOTHING_YET_VIEWS: readonly ObsView[] = ["overview", "errors", "logs", "traces", "ai", "profiles"];

export interface ObservabilityPanelProps {
  place: ObsPlace;
  search: ObsSearch;
  navigate: ObsNavigate;
}

export default function ObservabilityPanel({ place, search, navigate }: ObservabilityPanelProps) {
  const view = viewOf(search.view);
  const range = rangeOf(search.range);
  const [graphRefresh, setGraphRefresh] = useState(0);
  const queryClient = useQueryClient();
  const org = useObservabilityOrg();

  const filterTokens = useMemo(() => filterTokensOf(search.f), [search.f]);
  const groupBy = useMemo(() => groupByOf(search.groupBy), [search.groupBy]);
  const envIdsKey = envIdsOf(place, search.envs, search.apps).join(",");
  // Apps picked that own no environment: an empty id list would read the whole org, so nothing is queried.
  const noEnvironments = orgSelectionIsEmpty(place, search.envs, search.apps);
  const selectedApps = useMemo(() => (place.kind === "org" ? (search.apps ?? []) : []), [place.kind, search.apps]);
  const projectId =
    place.kind === "project" ? place.project : place.kind === "org" && selectedApps.length === 1 && selectedApps[0] ? selectedApps[0] : undefined;
  const scope = useMemo<ObsScope | null>(
    () =>
      org.orgId
        ? { orgId: org.orgId, projectId, envIds: envIdsKey ? envIdsKey.split(",") : [], filters: scopeFiltersOf(filterTokens) }
        : null,
    [org.orgId, projectId, envIdsKey, filterTokens]
  );
  const subject =
    place.kind === "env"
      ? place.env.name
      : place.kind === "project"
        ? place.project
        : selectedApps.length
          ? selectedApps.join(", ")
          : "All apps";
  const queryScope = noEnvironments ? null : scope;
  const overview = useServiceOverview(queryScope, range);
  const notSetUp = !!overview.error && obsErrorKind(overview.error) === "not-set-up";
  const groupable = (GROUPABLE_VIEWS as readonly ObsView[]).includes(view);
  const environments = useMemo(() => placeEnvironments(place), [place]);
  const comparing = parseCompareParam(search.compare);
  const marked = !!queryScope && !notSetUp && !comparing && MARKED_VIEWS.includes(view);
  const releases = useReleaseMarkers(queryScope, range, environments, marked);
  /** A comparison opens over the view (Back returns to it); a push, so the browser's Back closes it too. */
  const openCompare = (promotion: Promotion) => navigate({ compare: compareParam(promotion) });
  const closeCompare = () => navigate({ compare: undefined, cmpWindow: undefined });

  /**
   * A view switch keeps what a reader carries between views — the window, the
   * service, the environments, the filters and the group-by — and drops the
   * rest, which belonged to the view they left (a log query means nothing to
   * the trace list).
   */
  const selectView = (next: ObsView) => {
    if (next === view) return;
    navigate({
      view: next === "overview" ? undefined : next,
      q: undefined,
      severity: undefined,
      trace: undefined,
      span: undefined,
      live: undefined,
      errors: undefined,
      minDuration: undefined,
      lat: undefined,
      alerts: undefined,
      rule: undefined,
      compare: undefined,
      cmpWindow: undefined,
      issue: undefined,
      istatus: undefined,
      platform: undefined,
      isort: undefined,
      assignee: undefined,
      session: undefined,
      t: undefined,
      user: undefined,
      rsession: undefined,
      ...NO_CLIENT_FILTERS,
      cursor: undefined,
      aiBy: undefined,
      queue: undefined,
    });
  };
  const envName = (id: string) => placeEnvironments(place).find((env) => env.id === id)?.name;
  const askContext = useMemo(() => ({ environments, forgeProject: place.kind === "project" ? place.project : undefined }), [environments, place]);

  // Set up, but nothing in scope has sent anything this week: the views say
  // how to get data here, once, instead of each one "nothing in this window".
  // Asked only when the window's overview came back empty: a service in it
  // already answers "something has arrived", so a scope with data never pays
  // for the week's probe. A deep link (an issue, a session, a trace) still
  // opens: issues outlive the week, and the link is what the reader came for.
  const deepLink = !!(search.issue || search.session || search.trace);
  const windowEmpty = !notSetUp && overview.data?.services.length === 0;
  const nothingYet = useNothingArrived(scope && windowEmpty ? scope : null) && !deepLink && NOTHING_YET_VIEWS.includes(view);
  /** The one environment in scope, so a quoted command names it; none when it is all of them. */
  const envHint = place.kind === "env" ? place.env.name : search.envs?.length === 1 ? search.envs[0] : undefined;

  // The window, Refresh and the alert bell. They end the scope bar's row
  // (filters, group-by, time on ONE line); drawn on a row of their own only
  // when there is no scope bar. A row holding three small controls was empty
  // space above every view.
  // A view whose telemetry is kept for less than the picked range reads what there is, and says so.
  const capped = VIEW_RANGE_READS[view];
  const controls = (
    <div className="flex items-center gap-2" data-testid="obs-controls">
      {org.orgId && <AlertNotifications orgId={org.orgId} envName={envName} onOpenAlerts={() => selectView("alerts")} />}
      {/* A comparison has its own windows (around the promotion). */}
      {!comparing && (
        <>
          <label htmlFor="obs-range" className="sr-only">
            Time range
          </label>
          <select
            id="obs-range"
            value={range}
            onChange={(event) => navigate({ range: rangeOf(event.target.value) }, { replace: true })}
            className={`${CONTROL_FIELD} h-8 min-h-[32px] touch:h-11 px-2 text-sm`}
            data-testid="obs-range"
          >
            {RANGE_PRESETS.filter((preset) => (view !== "graph" && view !== "rpc") || preset === "15m" || preset === "1h" || preset === range).map((preset) => (
              <option key={preset} value={preset}>
                {RANGE_LABELS[preset]}
              </option>
            ))}
          </select>
          {capped && <RangeCapNote range={range} read={capped.read} subject={capped.subject} testId="obs-range-cap" />}
        </>
      )}
      <Button
        variant="ghost"
        size="md"
        className="min-h-[32px] touch:h-11"
        onClick={() => {
          if (view === "graph" || view === "rpc") setGraphRefresh((n) => n + 1);
          void invalidateObsScope(queryClient, scope);
          if (scope && search.trace) void queryClient.invalidateQueries({
            queryKey: scoresServiceKeys.listScores.all,
            predicate: (query) => query.meta?.traceScoresOrgId === scope.orgId && query.meta?.traceScoresTraceId === search.trace,
          });
          void queryClient.invalidateQueries({ queryKey: deliveryKeys.root() });
          // Release health and each frontend's replay switch: every one, as the delivery and session roots are.
          void queryClient.invalidateQueries({ queryKey: observabilityServiceKeys.getReleaseHealth.all });
          void queryClient.invalidateQueries({ queryKey: observabilityServiceKeys.listFrontendReplay.all });
          void queryClient.invalidateQueries({ queryKey: issueKeys.root() });
          void queryClient.invalidateQueries({ queryKey: activityKeys.root() });
          void queryClient.invalidateQueries({ queryKey: rumServiceKeys.all });
        }}
        leftIcon={<RefreshCw className="h-3.5 w-3.5" />}
        data-testid="obs-refresh"
      >
        Refresh
      </Button>
    </div>
  );
  const scopeBarShown = !!scope && (!notSetUp || view === "alerts") && !nothingYet;

  return (
    <ObsAskContextValue.Provider value={askContext}>
    <div className="space-y-4" data-testid="obs-panel" data-view={view} data-place={place.kind}>
      {!scopeBarShown && <div className="flex flex-wrap items-center justify-end gap-3">{controls}</div>}

      {/* App and org console layouts own the quota banner. An embedded env panel has no such layout. */}
      {place.kind === "env" && <ObsQuotaBanner />}

      {/* Attribute filters and group-by mean nothing on Alerts. */}
      {/* Only the org place draws app and environment pickers: in an app's console the top bar is the scope. */}
      {scope && scopeBarShown && (
        // On an open trace the scope bar is the list's: a host may fold it behind its title (detailDensity's "trace-toolbar").
        <Foldable id={view === "traces" && search.trace ? "trace-toolbar" : ""} title="Filters and time range" hint="for the list of traces">
        <ObsScopeBar
          scope={scope}
          trailing={controls}
          range={range}
          environments={place.kind === "org" ? orgPickerEnvironments(place, selectedApps) : undefined}
          apps={place.kind === "org" ? place.apps : undefined}
          selectedApps={selectedApps}
          onAppsChange={(names) => {
            // Picked environments that no longer belong to a selected app are dropped with it.
            const inApps = new Set(orgPickerEnvironments(place, names).map((env) => env.name));
            const envs = (search.envs ?? []).filter((name) => inApps.has(name));
            navigate({ apps: names.length ? names : undefined, envs: envs.length ? envs : undefined, cursor: undefined }, { replace: true });
          }}
          selectedEnvs={search.envs ?? []}
          onEnvsChange={(names) => navigate({ envs: names.length ? names : undefined, cursor: undefined }, { replace: true })}
          pinnedEnv={place.kind === "env" ? place.env.name : undefined}
          onWiden={place.kind === "env" && place.onWiden ? () => place.onWiden!({ ...search, envs: [place.env.name] }) : undefined}
          filters={filterTokens}
          onFiltersChange={(tokens) => navigate({ f: filterParam(tokens), cursor: undefined }, { replace: true })}
          groupBy={groupBy}
          onGroupByChange={(keys) => navigate({ groupBy: groupByParam(keys) }, { replace: true })}
          groupable={groupable && !noEnvironments}
          filterable={view !== "alerts" && view !== "errors" && view !== "sessions" && view !== "review" && !noEnvironments}
        />
        </Foldable>
      )}

      {marked && (
        <ReleaseStrip
          key={view}
          releases={releases}
          rangeLabel={RANGE_LABELS[range].toLowerCase()}
          onCompare={openCompare}
        />
      )}

      {/* One environment in view: which releases its browsers still run. */}
      {marked && scope && scope.envIds.length === 1 && (
        <ReleaseSkewChart orgId={scope.orgId} projectId={scope.projectId} envId={scope.envIds[0]!} />
      )}

      <div id="obs-view-panel">
        <ObsChartMarkersProvider markers={releases.markers}>
        {!scope ? (
          org.isLoading ? (
            <ObsLoadingRows testId="obs-org-loading" />
          ) : org.error ? (
            <ObsError error={org.error} subject={subject} onRetry={() => void org.refetch()} />
          ) : (
            // Signed in, but no organization resolved yet (mid-provisioning):
            // there is no tenant to read, which is the not-set-up answer.
            <ObsNotSetUp subject={subject} topic={view} env={envHint} />
          )
        ) : noEnvironments ? (
          <ObsNoAppEnvironments apps={selectedApps} />
        ) : view === "alerts" ? (
          // Alerting answers for itself (AlertingService, its own "not
          // configured"), and the declared rules come from the release shape,
          // so it stays available before the telemetry store exists.
          <AlertsView
            orgId={scope.orgId}
            place={place}
            envIds={scope.envIds}
            range={range}
            tab={alertsTabOf(search.alerts)}
            rule={search.rule}
            navigate={navigate}
          />
        ) : view === "graph" || view === "rpc" ? (
          <GraphView key={`${scope.orgId}/${scope.projectId}/${scope.envIds.join(",")}/${range}/${graphRefresh}`} scope={scope} range={range} search={search} navigate={navigate} subject={subject} />
        ) : comparing ? (
          <ReleaseComparison
            scope={scope}
            subject={subject}
            target={comparing}
            envName={envName(comparing.envId)}
            width={healthWindowOf(search.cmpWindow)}
            back={{ label: OBS_VIEW_LABELS[view], onBack: closeCompare }}
            navigate={navigate}
          />
        ) : notSetUp ? (
          <ObsNotSetUp subject={subject} topic={view} env={envHint} />
        ) : nothingYet ? (
          <ObsNothingYet subject={subject} topic={view} env={envHint} />
        ) : view === "errors" ? (
          <ErrorsView
            scope={scope}
            subject={subject}
            range={range}
            text={search.q ?? ""}
            service={search.service}
            statuses={issueStatusesOf(search.istatus)}
            platform={issuePlatformOf(search.platform)}
            sort={issueSortOf(search.isort)}
            assignee={search.assignee}
            user={search.user ?? ""}
            client={{ browser: search.browser, os: search.os, build: search.build }}
            issueId={search.issue}
            navigate={navigate}
          />
        ) : view === "sessions" ? (
          <SessionsView
            scope={scope}
            subject={subject}
            range={range}
            service={search.service}
            text={search.q ?? ""}
            hasError={!!search.errors}
            user={search.user ?? ""}
            client={{ browser: search.browser, os: search.os, fe: search.fe }}
            cursor={search.cursor ?? []}
            sessionId={search.session}
            atMs={search.t}
            navigate={navigate}
            environments={environments}
          />
        ) : view === "overview" ? (
          <OverviewView scope={scope} subject={subject} range={range} service={search.service} groupBy={groupBy} navigate={navigate} />
        ) : view === "logs" ? (
          <LogsView
            scope={scope}
            subject={subject}
            range={range}
            query={search.q ?? ""}
            service={search.service}
            severities={severitiesOf(search.severity)}
            traceId={search.trace}
            spanId={search.span}
            live={!!search.live}
            navigate={navigate}
          />
        ) : view === "ai" ? (
          <AISessionsView
            scope={scope}
            subject={subject}
            range={range}
            by={search.aiBy}
            failedOnly={!!search.errors}
            filters={filterTokens}
            cursor={search.cursor ?? []}
            navigate={navigate}
          />
        ) : view === "review" ? (
          <ReviewInboxView scope={scope} subject={subject} queueId={search.queue} navigate={navigate} />
        ) : view === "traces" ? (
          <TracesView
            scope={scope}
            subject={subject}
            range={range}
            rootSpanName={search.q ?? ""}
            service={search.service}
            errorsOnly={!!search.errors}
            minDuration={search.minDuration}
            latency={search.lat}
            traceId={search.trace}
            spanId={search.span}
            groupBy={groupBy}
            filters={filterTokens}
            user={search.user ?? ""}
            sessionId={search.rsession}
            client={{ browser: search.browser, os: search.os, fe: search.fe, be: search.be }}
            navigate={navigate}
          />
        ) : (
          <ProfilesView
            scope={scope}
            subject={subject}
            range={range}
            service={search.service}
            profileType={search.profileType}
            traceId={search.trace}
            navigate={navigate}
          />
        )}
        </ObsChartMarkersProvider>
      </div>
    </div>
    </ObsAskContextValue.Provider>
  );
}
