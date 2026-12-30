// Copyright (c) 2026 Reliant Labs

/**
 * THE BLENDED OVERVIEW (dev-docs/design/group-console.md, "The blended
 * Overview"): the Overview of several apps at once, in the one-app
 * Overview's own landing layout (OverviewHome's `summary` layout, whose
 * pieces it reuses), every shown app in it, each item tagged with its app.
 *
 *   header          "Overview", the apps and environment, how many things
 *                   need attention, the shared window; the app filter and
 *                   who is left out (BlendHeader).
 *   deploys         every app's deploys in flight or failed, tagged; Watch
 *                   opens it in its app.
 *   env health      one cell per app for the chosen environment (verdict,
 *                   release, age); under `all` each app's long-lived ones.
 *                   From the scope's org-wide read: no request of its own.
 *   requests        the one-app strip over the group (ONE read:
 *                   QueryScope.project_ids + every shown environment), and
 *                   beside its chart "By app", a compact per-app breakdown
 *                   (one panel read per app: the backend has no by-project
 *                   group key yet).
 *   needs attention ONE list across the apps, worst first (crash, failing
 *                   gate, alert: overviewCompose), each row with its own
 *                   app's actions: Ask Reliant about that app, Roll back
 *                   through that app's targets and promote flow (a probe in
 *                   the app's console context, overviewProbes.ts); then the
 *                   apps' Tests rows, one amber row per kind across the apps.
 *   services        every app's services, borderless chips under its tag.
 *   rail            recent releases across the apps (ONE ListReleases read),
 *                   a version shipped to several apps as one row; and the
 *                   tests per app (ONE GetTestPortfolio read).
 *
 * Needs attention, Services and the rail share the one-app Overview's grid
 * (OverviewGrid): 8 and 4 columns from 1280px, three columns from 1760px of
 * content, every column ending on one line.
 *
 * Never "select one project": an app is narrowed with the filter, and each
 * tag opens that app's own page.
 *
 * ONE APP SHOWN (the filter, or the only app deployed in the environment):
 * the page is that app's Overview, so it names no app on each item. No tags,
 * no one-row "Requests by app", the environment's own name on its cell; the
 * header already says which app it is.
 */

import { useMemo, type ReactNode } from "react";
import { useParams } from "@tanstack/react-router";
import { ArrowRight, CircleCheck } from "lucide-react";

import Link from "@/components/forge-ui/link";
import Status from "@/components/forge-ui/status";
import { useAlerts, useObservabilityOrg } from "@/hooks/observability-queries";
import { useTestPortfolio } from "@/hooks/test-queries";
import { cn } from "@/lib/utils";
import { testsErrorKind } from "@/services/controlPlane/tests/errors";
import type { ObsScope } from "@/services/controlPlane/observability/types";
import { RANGE_LABELS, RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";
import type { AppEnv } from "@/services/forge/apps";
import { deployHeadline, type DeployRun } from "@/services/forge/deployAttempts";
import { verdictLabel } from "@/services/forge/topology";

import { verdictBusy, verdictTone } from "../../../Apps/appParts";
import { ProjectMark } from "../../../Layout/ProjectMark";
import {
  AppTag,
  BlendHeader,
  GroupLink,
  GroupLinks,
  mergeTagged,
  OneAppLink,
  useBlendScope,
  useFanOut,
  useOpenOneApp,
  type BlendedApp,
  type BlendedPageProps,
  type BlendScope,
  type Tagged,
} from "../../Console/blend";
import { orderEnvsBy } from "../../Console/envOrder";
import { ENV_ALL } from "../../Console/envScope";
import { consolePath, testsPath, withSearch, type ConsoleTarget } from "../../Console/paths";
import type { SeveralApp } from "../../Console/severalProjects";
import { DEPLOY_RUN_LABEL, DEPLOY_RUN_TONE, deployRunBusy } from "../../Deploy/DeployRuns";
import { AskReliantMenu } from "../../Observability/AskReliant/AskReliant";
import type { AskSubject } from "../../Observability/AskReliant/askReliantPrompt";
import { VariableSelect } from "../../Observability/Dashboards/parts";
import { formatCount, formatDuration, formatPercent } from "../../Observability/format";
import { HealthStrip } from "../../Observability/Home/HealthStrip";
import { RangeCapNote } from "../../Observability/RangeCapNote";
import { Ago, INK_LINK } from "../../Releases/releaseParts";
import { shortVersion } from "../../Releases/releaseModel";
import { formatPassRate, formatPercent as formatCoverage, headlineCoverage } from "../../Tests/testsModel";
import { ServiceChips } from "../landing/OverviewServicesStrip";
import { ATTENTION_FACTS, ATTENTION_ROW, ATTENTION_TITLE, AttentionRow, AttentionTable, LandingCard, OverviewGrid, RailLink, ReleaseRow, Section } from "../OverviewHome";
import { collapseTestsAttention, compareAttention, groupReleases, type TestsSummaryRow } from "../overviewCompose";
import { OVERVIEW_RANGE, type StripCell } from "../workloadModel";
import { SkeletonRows } from "../workloadParts";
import { useAppAttention, useAppSignals, useAppTestsAttention, useReleasesAcross, type AppAttention, type AppSignals } from "./overviewProbes";
import { GroupShareWarning } from "../../../Layout/scope/GroupShareWarning";

export interface BlendedOverviewProps extends BlendedPageProps {
  /** Outside the console (the Projects page's Home): its actions, beside the window. */
  headerActions?: ReactNode;
  /** Outside the console: its links under the header. */
  headerNavigation?: ReactNode;
}

/** QueryScope takes at most this many environments, and project_ids at most this many projects. */
const SCOPE_MAX = 50;
/** The rail's recent releases across the apps. */
const RECENT_RELEASES = 5;

const renderDialog = (value: AppAttention) => value.dialog;

/** Worst first across apps (overviewCompose): kept here by name for the pages and tests that import it. */
export { compareAttention };

/** Running first, then the newest. */
function compareDeploys(a: DeployRun, b: DeployRun): number {
  return Number(b.state === "running") - Number(a.state === "running") || (b.startedAt ?? "").localeCompare(a.startedAt ?? "");
}

/**
 * The scope of the group's requests: ONE read over every shown app's
 * environments in scope. A chosen several names its apps
 * (QueryScope.project_ids, control-plane#3957); every project reads the org,
 * narrowed by those environments alone. Null until the org is known, with no
 * environment, or past what one read may name.
 */
export function groupRedScope(orgId: string | null | undefined, shown: readonly BlendedApp[], mode: "many" | "all"): ObsScope | null {
  if (!orgId) return null;
  const envIds = [...new Set(shown.flatMap((candidate) => candidate.envs.map((env) => env.id)))].sort();
  if (envIds.length === 0 || envIds.length > SCOPE_MAX || shown.length > SCOPE_MAX) return null;
  return {
    orgId,
    ...(mode === "many" ? { projectIds: [...new Set(shown.map((candidate) => candidate.app))].sort() } : {}),
    envIds,
    filters: [],
  };
}

export function BlendedOverviewPage({ page, apps, mode, headerActions, headerNavigation }: BlendedOverviewProps) {
  const scope = useBlendScope({ apps, mode });
  const openOneApp = useOpenOneApp();
  const params = useParams({ strict: false }) as { project?: string };
  const org = useObservabilityOrg();
  const orgId = org.orgId ?? null;
  const all = scope.env === ENV_ALL;
  const where = all ? "all environments" : scope.env;
  // One app shown: its items need no tag (the module comment). The same rule as
  // the other blended pages' blendTagged (Console/blend/blendScope.tsx): tags
  // only when more than one app is shown.
  const solo = scope.shown.length <= 1;
  // The console's app: where a link to the blended page of another kind goes (the shell keeps the group).
  const focus = params.project ?? scope.shown[0]?.app ?? apps[0]?.app ?? "";

  const attention = useFanOut(scope.shown, useAppAttention, { page, console: true, render: renderDialog });
  const signals = useFanOut(scope.shown, useAppSignals, { page });
  const tests = useFanOut(scope.shown, useAppTestsAttention, { page });
  const alerts = useAlerts(orgId);

  const names = useMemo(() => scope.shown.map((candidate) => candidate.app), [scope.shown]);
  const redScope = useMemo(() => groupRedScope(orgId, scope.shown, mode), [orgId, scope.shown, mode]);
  const environments = useMemo(
    () => scope.shown.flatMap((candidate) => candidate.envs.map((env) => ({ id: env.id, name: env.name, project: candidate.app, declared: null }))),
    [scope.shown]
  );

  const items = mergeTagged(scope.shown, attention.results, (result) => result.items, compareAttention);
  const testsRows = collapseTestsAttention(scope.shown.map((app) => ({ app: app.app, name: app.name, items: tests.results.get(app.app)?.items ?? [] })));
  const byName = new Map(scope.shown.map((app) => [app.app, app]));
  const deploys = mergeTagged(scope.shown, signals.results, (result) => result.deploys, compareDeploys);
  const servicesKnown = scope.shown.length > 0 && signals.pending === 0 && [...signals.results.values()].every((result) => !result.servicesLoading);
  const services = [...signals.results.values()].reduce((sum, result) => sum + result.services.length, 0);

  const appHref = (app: SeveralApp, target: ConsoleTarget, extra: Record<string, unknown> = {}) =>
    withSearch(consolePath(app.app, target), { env: scope.env, range: scope.range === OVERVIEW_RANGE ? undefined : scope.range, ...extra });
  const groupHref = (target: ConsoleTarget) => withSearch(consolePath(focus, target), { env: scope.env, range: scope.range === OVERVIEW_RANGE ? undefined : scope.range });

  const rangeControl = (
    <span className="inline-flex flex-wrap items-center gap-2">
      <VariableSelect
        id="overview-range"
        label="time"
        value={scope.range}
        options={RANGE_PRESETS.map((preset) => ({ value: preset, label: RANGE_LABELS[preset] }))}
        onChange={(value) => scope.setRange(value as RangePreset)}
      />
      <RangeCapNote range={scope.range} read="overview" subject="Requests and errors are" testId="overview-range-cap" />
    </span>
  );
  const attentionLoading = attention.pending === scope.shown.length || [...attention.results.values()].every((result) => result.loading);
  const meta = (
    <>
      {servicesKnown && (
        <span className="text-ui text-ink-muted" data-testid="overview-counts">
          {services} {services === 1 ? "service" : "services"}
        </span>
      )}
    </>
  );

  return (
    <div className="space-y-6" data-testid="blended-overview" data-layout="landing">
      {attention.probes}
      {signals.probes}
      {tests.probes}
      <BlendHeader
        title="Overview"
        scope={scope}
        meta={scope.shown.length > 0 ? meta : undefined}
        attention={scope.shown.length > 0 ? items.length : undefined}
        controls={
          <>
            {scope.shown.length > 0 && rangeControl}
            {headerActions && <GroupLinks>{headerActions}</GroupLinks>}
          </>
        }
        testId="overview-header"
      />
      {/* A shared group hiding projects from everyone else says so before anything it shows. */}
      <GroupShareWarning />
      {headerNavigation && (
        <div className="flex flex-wrap items-center gap-4 text-ui">
          <GroupLinks>{headerNavigation}</GroupLinks>
        </div>
      )}

      {scope.shown.length === 0 ? (
        scope.loading ? (
          <div className="h-40 animate-pulse rounded-xl bg-ink/5 motion-reduce:animate-none" aria-label="Loading" />
        ) : (
          <p className="text-ui text-ink-muted" data-testid="overview-none-shown">
            No app here is deployed{all ? "" : ` to ${scope.env}`}, so there is nothing to show. Each app above says why it is left out.
          </p>
        )
      ) : (
        <>
          <BlendedDeploys deploys={deploys} solo={solo} hrefOf={(app, run) => appHref(app, { kind: "releases" }, { env: run.env, deploy: run.id })} />
          <BlendedEnvStrip scope={scope} solo={solo} hrefOf={(app, env) => appHref(app, { kind: "overview" }, { env })} />
          {/* The requests over the group: its links (the alerts) stay in the group. By app sits beside the
              chart, over the rail (each tag opens its app alone: its own dropSearch wins); one app shown, the chart takes the row. */}
          <GroupLinks>
            <HealthStrip
              scope={redScope}
              range={scope.range}
              environments={environments}
              envId={null}
              alertsHref={groupHref({ kind: "obs-view", view: "alerts" })}
              beside={solo ? undefined : <RequestsByApp shown={scope.shown} signals={signals.results} alerts={alerts.data ?? []} hrefOf={(app) => appHref(app, { kind: "overview" })} />}
            />
          </GroupLinks>
          <OverviewGrid
            railLabel="Releases and tests"
            attention={
              <LandingCard testId="overview-card-attention">
                <Section title="Needs attention" testId="overview-attention">
                  {attentionLoading && items.length === 0 ? (
                    <table className="w-full">
                      <tbody>
                        <SkeletonRows columns={3} rows={2} />
                      </tbody>
                    </table>
                  ) : (
                    <>
                      <UnreadNote shown={scope.shown} results={attention.results} />
                      {items.length === 0 && testsRows.length === 0 ? (
                        <p className="flex items-center gap-2 text-ui text-ink-muted" data-testid="overview-attention-none">
                          <CircleCheck className="h-4 w-4 shrink-0 text-success-ink" aria-hidden="true" />
                          Nothing needs attention in {where}.
                        </p>
                      ) : (
                        <AttentionTable>
                          {items.map(({ app, item }) => {
                            const result = attention.results.get(app.app)!;
                            const releaseHref = (version: string, open?: { tab?: string; env?: string }) => appHref(app, { kind: "release", version }, open ?? {});
                            const href = item.workload ? appHref(app, { kind: "workload", env: item.envName, name: item.workload }) : appHref(app, { kind: "obs-view", view: "alerts" });
                            return (
                              <AttentionRow
                                key={`${app.app}:${item.key}`}
                                item={item}
                                href={href}
                                navigateTo={openOneApp}
                                showEnv={all}
                                envs={result.envs}
                                releaseHref={releaseHref}
                                rollback={result.rollback}
                                rollbackColumn
                                tag={solo ? undefined : <AppTag app={app} href={appHref(app, { kind: "overview" })} />}
                                forgeProject={app.app}
                                envChoices={result.envs.map((env) => env.name)}
                                testKey={`${app.app}-${item.key}`}
                              />
                            );
                          })}
                          {testsRows.map((row) => (
                            <TestsRow
                              key={row.key}
                              row={row}
                              apps={row.apps.flatMap((name) => byName.get(name) ?? [])}
                              solo={solo}
                              href={testsRowHref(focus, row)}
                            />
                          ))}
                        </AttentionTable>
                      )}
                    </>
                  )}
                </Section>
              </LandingCard>
            }
            services={
              <LandingCard testId="overview-card-services">
                <BlendedServices shown={scope.shown} solo={solo} signals={signals.results} allHref={groupHref({ kind: "services" })} hrefOf={appHref} />
              </LandingCard>
            }
            rail={
              <>
                <LandingCard testId="overview-card-releases">
                  <RecentReleasesAcross shown={scope.shown} solo={solo} names={names} allHref={groupHref({ kind: "releases" })} hrefOf={appHref} />
                </LandingCard>
                <TestsByApp shown={scope.shown} solo={solo} names={names} allHref={groupHref({ kind: "tests" })} />
              </>
            }
          />
        </>
      )}
    </div>
  );
}

/** The apps whose workload read failed: their rows are only their firing alerts. */
function UnreadNote({ shown, results }: { shown: readonly BlendedApp[]; results: ReadonlyMap<string, AppAttention> }) {
  const failed = shown.filter((candidate) => results.get(candidate.app)?.failed);
  if (failed.length === 0) return null;
  return (
    <p className="pb-2 text-ui text-ink-muted" data-testid="overview-attention-unread">
      Workload health of {failed.map((candidate) => candidate.name).join(", ")} could not be read, so only {failed.length === 1 ? "its" : "their"} firing alerts are listed.
    </p>
  );
}

// ── Tests rows ──────────────────────────────────────────────────────────────

/** Where a collapsed Tests row opens: the group's Tests page for its kind (the shell keeps the group). */
function testsRowHref(focus: string, row: TestsSummaryRow): string {
  if (row.kind === "coverage") return testsPath(focus, "coverage");
  const state = row.kind === "quarantine" ? "quarantined" : row.kind;
  return withSearch(testsPath(focus, "flaky"), { state });
}

/**
 * One kind of Tests row across the apps (overviewCompose collapseTestsAttention):
 * "Flaky tests in 3 apps", the newest test and how many more, the apps'
 * marks. Amber, like every Tests row: a flaky test is not a crash.
 */
function TestsRow({ row, apps, solo, href }: { row: TestsSummaryRow; apps: readonly SeveralApp[]; solo: boolean; href: string }) {
  return (
    <li className={ATTENTION_ROW} data-testid={`attention-${row.key}`} data-tone={row.tone}>
      <Status tone={row.tone} />
      {!solo && <AppMarks apps={apps} hrefOf={(app) => testsPath(app.app, row.kind === "coverage" ? "coverage" : "flaky")} />}
      <GroupLink href={href} className={ATTENTION_TITLE} title={solo ? row.subject : `${row.subject} ${row.where}`}>
        {/* One app shown: the header names it, so the row does not. */}
        <span className="font-medium">{row.subject}</span>
        {!solo && ` ${row.where}`}
      </GroupLink>
      <span className={ATTENTION_FACTS} title={row.detail}>
        {row.detail}
      </span>
    </li>
  );
}

/**
 * The apps an item covers as their marks, side by side: each opens that app
 * (its page `hrefOf` names), and the group's tooltip names them all.
 */
function AppMarks({ apps, hrefOf, testId }: { apps: readonly SeveralApp[]; hrefOf: (app: SeveralApp) => string; testId?: string }) {
  if (apps.length === 0) return null;
  return (
    <span className="flex shrink-0 items-center gap-0.5" title={apps.map((app) => app.name).join(", ")} data-testid={testId}>
      {apps.map((app) => (
        <OneAppLink
          key={app.key}
          href={hrefOf(app)}
          aria-label={app.name}
          className="no-color flex rounded-md focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          data-testid={`app-mark-${app.app}`}
        >
          <ProjectMark name={app.name} id={app.key} />
        </OneAppLink>
      ))}
    </span>
  );
}

// ── Running deploys ─────────────────────────────────────────────────────────

/** A failed deploy as Ask Reliant's subject: references only, never its output (askReliantPrompt). */
function failedDeploySubject(run: DeployRun): AskSubject {
  return { kind: "deploy-failed", env: run.env || null, runId: run.id, version: run.release || undefined };
}

/** Every app's deploys in flight or failed (DeployRunsBanner's rows), each tagged; nothing at all when there is none. */
function BlendedDeploys({ deploys, solo, hrefOf }: { deploys: Tagged<DeployRun>[]; solo: boolean; hrefOf: (app: SeveralApp, run: DeployRun) => string }) {
  if (deploys.length === 0) return null;
  return (
    <ul className="space-y-2" aria-label="Deploys in progress or failed" data-testid="overview-deploys">
      {deploys.map(({ app, item: run }) => (
        <li
          key={`${app.app}:${run.id}`}
          data-testid={`overview-deploy-${app.app}-${run.id}`}
          data-state={run.state}
          className={cn(
            "flex flex-wrap items-center gap-x-3 gap-y-1 rounded-lg border px-4 py-2.5 text-ui",
            run.state === "running" ? "border-border bg-surface" : "border-danger-border bg-danger-surface"
          )}
        >
          <Status tone={DEPLOY_RUN_TONE[run.state]} label={DEPLOY_RUN_LABEL[run.state]} size="sm" busy={deployRunBusy(run.state)} />
          {!solo && <AppTag app={app} href={consolePath(app.app, { kind: "overview" })} />}
          <span className="min-w-0 flex-1 truncate text-ink">
            {deployHeadline(run, shortVersion)}
            {run.error && run.state !== "running" && <span className="text-ink-muted"> — {run.error}</span>}
          </span>
          <span className="text-meta text-ink-muted">
            <Ago at={run.startedAt} />
          </span>
          <Link href={hrefOf(app, run)} className={cn(INK_LINK, "text-meta")}>
            {run.state === "running" ? "Watch" : "See the output"}
          </Link>
          {run.state === "failed" && (
            <AskReliantMenu subject={failedDeploySubject(run)} forgeProject={app.app} appearance="button" label="Ask Reliant" testId={`overview-deploy-ask-${app.app}-${run.id}`} />
          )}
        </li>
      ))}
    </ul>
  );
}

// ── Environment health ──────────────────────────────────────────────────────

/** An app's environment as the one-app strip's cell (EnvCell), from the org-wide read. */
function appEnvCell(env: AppEnv): StripCell {
  return {
    env: { id: env.id, name: env.name, release: env.release, promotedAt: env.deployedAt, promotedBy: "promoted", preview: env.preview, placed: true, declared: [] },
    tone: verdictTone(env.verdict),
    label: verdictLabel(env.verdict),
    services: 0,
    failedJobs: 0,
    silent: false,
  };
}

/** An app's environments in the console's order (Console/envOrder): pipeline first, previews last. */
const ordered = (envs: readonly AppEnv[]) => orderEnvsBy(envs, (env) => ({ name: env.name, ephemeral: env.preview }));

/**
 * One environment's health on one line (console revamp U6): its heading
 * (the app's tag, or the environment's name), the verdict, then the release
 * live there and its age, packed from the left like a StatStrip cell (never
 * the verdict pushed to the far edge). Opens that app's Overview there.
 */
function EnvHealthCell({ app, env, heading, href, testId }: { app: SeveralApp; env: AppEnv; heading: ReactNode; href: string; testId: string }) {
  const cell = appEnvCell(env);
  return (
    <Link
      href={href}
      title={`Open ${app.name}'s Overview in ${env.name}`}
      data-testid={testId}
      data-tone={env.loading || env.unread ? undefined : cell.tone}
      className="no-color flex h-9 min-w-0 items-center gap-2 rounded-md px-2 text-meta hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring"
    >
      {heading}
      <span className="flex shrink-0 items-center">
        {env.loading ? (
          <span className="h-3 w-14 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" aria-hidden="true" />
        ) : env.unread ? (
          <span className="text-ink-muted">Health unavailable</span>
        ) : (
          <Status tone={cell.tone} label={cell.label} size="sm" busy={verdictBusy(env.verdict)} />
        )}
      </span>
      <span className="shrink-0 tabular-nums text-ink" title={env.release || undefined}>
        {env.release ? shortVersion(env.release) : <span className="text-ink-muted">No release</span>}
      </span>
      {env.release && env.deployedAt && (
        <span className="min-w-0 truncate text-ink-muted">
          <Ago at={env.deployedAt} />
        </span>
      )}
    </Link>
  );
}

const ENV_NAME = "min-w-0 shrink-0 truncate text-ui font-medium text-ink";

/**
 * Each app's health in the chosen environment, a cell of one line per app
 * (its tag, release, age and verdict), the cells a grid that fills the width
 * (`auto-fit`, like the KPI strip under it: the cells share the band's
 * width, never three packed left of an empty half; more per row as apps grow). Under `all`, each app's column
 * lists its environments in the console's order under its tag. One app
 * shown: a cell per environment, under its name.
 */
function BlendedEnvStrip({ scope, solo, hrefOf }: { scope: BlendScope; solo: boolean; hrefOf: (app: SeveralApp, env: string) => string }) {
  const all = scope.env === ENV_ALL;
  const grid = "grid grid-cols-[repeat(auto-fit,minmax(16rem,1fr))] gap-x-6 border-b border-border pb-2";
  if (solo) {
    const app = scope.shown[0];
    return (
      <div className={grid} data-testid="overview-env-strip">
        {ordered(app.envs).map((env) => (
          <EnvHealthCell
            key={env.id}
            app={app}
            env={env}
            heading={<span className={ENV_NAME}>{env.name}</span>}
            href={hrefOf(app, env.name)}
            testId={all ? `overview-env-${app.app}-${env.name}` : `overview-env-${app.app}`}
          />
        ))}
      </div>
    );
  }
  return (
    <div className={grid} data-testid="overview-env-strip">
      {scope.shown.map((app) =>
        all ? (
          <div key={app.key} className="min-w-0 pt-1" data-testid={`overview-env-${app.app}`}>
            <div className="px-2 pb-1">
              <AppTag app={app} href={hrefOf(app, ENV_ALL)} />
            </div>
            {ordered(app.envs).map((env) => (
              <EnvHealthCell
                key={env.id}
                app={app}
                env={env}
                heading={<span className={ENV_NAME}>{env.name}</span>}
                href={hrefOf(app, env.name)}
                testId={`overview-env-${app.app}-${env.name}`}
              />
            ))}
          </div>
        ) : (
          ordered(app.envs).map((env) => (
            <EnvHealthCell key={env.id} app={app} env={env} heading={<AppTag app={app} />} href={hrefOf(app, env.name)} testId={`overview-env-${app.app}`} />
          ))
        )
      )}
    </div>
  );
}

// ── Requests by app ─────────────────────────────────────────────────────────

/**
 * Under the group's strip: each app's requests, error rate, p95 and alerts
 * firing in the page's environments, the busiest first, each opening that
 * app's Overview. One panel read per app (overviewProbes useAppSignals).
 */
function RequestsByApp({
  shown,
  signals,
  alerts,
  hrefOf,
}: {
  shown: readonly BlendedApp[];
  signals: ReadonlyMap<string, AppSignals>;
  alerts: readonly { state: string; envId: string }[];
  hrefOf: (app: SeveralApp) => string;
}) {
  const rows = shown
    .map((app) => {
      const result = signals.get(app.app);
      const envIds = new Set(app.envs.map((env) => env.id));
      const firing = alerts.filter((alert) => alert.state === "firing" && envIds.has(alert.envId)).length;
      return { app, result, firing };
    })
    .sort((a, b) => (b.result?.requests ?? -1) - (a.result?.requests ?? -1));
  const cell = (result: AppSignals | undefined, figure: (result: AppSignals) => string) =>
    !result || result.redLoading ? (
      <span className="inline-block h-3 w-10 animate-pulse rounded bg-ink/5 motion-reduce:animate-none" aria-label="Loading" />
    ) : result.redFailed ? (
      "—"
    ) : (
      figure(result)
    );
  // Compact, in the rail's width beside the chart: the figures side by side,
  // right-aligned, each app's on one line.
  const num = "pl-3 text-right tabular-nums";
  return (
    <section className="min-w-0 space-y-2" aria-labelledby="overview-by-app-heading" data-testid="overview-by-app">
      <h2 id="overview-by-app-heading" className="text-section text-ink">
        By app
      </h2>
      <table className="w-full text-ui" aria-label="Requests by app" data-testid="overview-requests-by-app">
        <thead>
          <tr className="h-[var(--table-head-h)] border-b border-border text-left text-meta text-ink-muted">
            <th className="w-full font-normal">App</th>
            <th className={cn(num, "font-normal")}>Requests</th>
            <th className={cn(num, "font-normal")}>Errors</th>
            <th className={cn(num, "font-normal")}>p95</th>
            <th className={cn(num, "font-normal")} title="Alerts firing">
              Alerts
            </th>
          </tr>
        </thead>
        <tbody>
          {rows.map(({ app, result, firing }) => (
            <tr key={app.key} className="h-[var(--table-row-h)] border-b border-border-subtle" data-testid={`overview-requests-${app.app}`}>
              <td className="max-w-0">
                <AppTag app={app} href={hrefOf(app)} className="max-w-full" />
              </td>
              <td className={cn(num, "text-ink")}>{cell(result, (r) => formatCount(r.requests ?? 0))}</td>
              <td className={cn(num, "text-ink")}>{cell(result, (r) => (r.requests ? formatPercent((r.errors ?? 0) / r.requests) : "—"))}</td>
              <td className={cn(num, "whitespace-nowrap text-ink")}>{cell(result, (r) => (r.p95 === null ? "—" : formatDuration(r.p95)))}</td>
              <td className={cn(num, firing > 0 ? "font-medium text-warning-ink" : "text-ink")}>{firing}</td>
            </tr>
          ))}
        </tbody>
      </table>
    </section>
  );
}

// ── The rail ────────────────────────────────────────────────────────────────

/** The newest complete version groups across the apps, each tagged with where it is live. */
function RecentReleasesAcross({
  shown,
  solo,
  names,
  allHref,
  hrefOf,
}: {
  shown: readonly BlendedApp[];
  solo: boolean;
  names: readonly string[];
  allHref: string;
  hrefOf: (app: SeveralApp, target: ConsoleTarget) => string;
}) {
  const releases = useReleasesAcross(names);
  const byApp = new Map(shown.map((app) => [app.app, app]));
  // A version shipped to several apps is ONE row naming them all (owner, 2026-12-17).
  const groups = groupReleases(
    releases.data ?? [],
    (release) => byApp.get(release.project),
    (app, release) => (app.summary?.envs ?? []).filter((env) => env.release === release.version).map((env) => env.name),
    RECENT_RELEASES
  );
  return (
    <Section title="Recent releases" actions={
        <GroupLinks>
          <RailLink href={allHref}>All releases</RailLink>
        </GroupLinks>
      } testId="overview-recent-releases">
      {releases.isLoading ? (
        <div className="h-20 animate-pulse rounded-lg bg-ink/5 motion-reduce:animate-none" aria-label="Loading releases" />
      ) : releases.error && !releases.data ? (
        <p className="text-ui text-ink-muted">Releases could not be read right now.</p>
      ) : groups.length === 0 ? (
        <p className="text-ui text-ink-muted">No release yet. Each app&apos;s first deploy cuts one.</p>
      ) : (
        <ol className="space-y-3">
          {groups.map((group) => {
            const first = group.apps[0]!;
            const several = group.apps.length > 1;
            return (
              <ReleaseRow
                key={group.version}
                release={group.newest}
                live={group.live}
                href={hrefOf(first.app, { kind: "release", version: group.version })}
                marks={
                  solo ? undefined : (
                    <AppMarks
                      apps={group.apps.map(({ app }) => app)}
                      hrefOf={(app) => hrefOf(app, { kind: "release", version: group.version })}
                      testId={`overview-release-marks-${group.version}`}
                    />
                  )
                }
                liveTitle={several ? group.apps.map(({ app, live }) => `${app.name}: ${live.length ? `live in ${live.join(", ")}` : "not live"}`).join(" · ") : undefined}
                testId={several ? `overview-release-${group.version}` : `overview-release-${first.app.app}-${group.version}`}
              />
            );
          })}
        </ol>
      )}
    </Section>
  );
}

/** Whether a failed portfolio read hides the card (no Tests service, no grant) rather than showing a failure. */
const testsHidden = (error: unknown) => {
  const kind = testsErrorKind(error);
  return kind === "not-configured" || kind === "denied";
};

/** One compact row per app: its default branch's coverage and pass rate, from ONE GetTestPortfolio read. One app shown: the row without its tag. */
function TestsByApp({ shown, solo, names, allHref }: { shown: readonly BlendedApp[]; solo: boolean; names: readonly string[]; allHref: string }) {
  const portfolio = useTestPortfolio(names.length > 0 ? names : null);
  if (portfolio.error && testsHidden(portfolio.error)) return null;
  const rows = new Map((portfolio.data?.projects ?? []).map((row) => [row.project, row]));
  return (
    <LandingCard testId="overview-card-tests">
      <Section title="Tests" actions={
          <GroupLinks>
            <RailLink href={allHref}>Tests</RailLink>
          </GroupLinks>
        } testId="overview-tests">
        {portfolio.isLoading ? (
          <div className="h-20 animate-pulse rounded-lg bg-ink/5 motion-reduce:animate-none" aria-label="Loading tests" />
        ) : portfolio.error && !portfolio.data ? (
          <p className="text-ui text-ink-muted">Test results could not be read right now.</p>
        ) : (
          <ul className="divide-y divide-border-subtle" aria-label="Tests by app">
            {shown.map((app) => {
              const row = rows.get(app.app);
              const coverage = headlineCoverage(row?.latest ?? null);
              return (
                <li key={app.key} className={cn("flex min-w-0 items-center gap-3 py-2 text-meta", solo && "gap-6")} data-testid={`overview-tests-${app.app}`}>
                  {!solo && <AppTag app={app} href={testsPath(app.app)} />}
                  {!row?.hasRuns ? (
                    <span className={cn("text-ink-muted", !solo && "ml-auto")}>No test runs yet</span>
                  ) : (
                    <>
                      <span className={cn("text-ink-muted", !solo && "ml-auto")}>
                        coverage{" "}
                        <span className="text-ui font-medium tabular-nums text-ink" title={row.branch ? `on ${row.branch}` : undefined}>
                          {coverage ? formatCoverage(coverage.percent) : "—"}
                        </span>
                      </span>
                      <span className="text-ink-muted" title={row.passRateRuns > 0 ? `over the last ${row.passRateRuns} runs` : undefined}>
                        pass{" "}
                        <span className="text-ui font-medium tabular-nums text-ink">{row.passRate === null ? "—" : formatPassRate(row.passRate)}</span>
                      </span>
                    </>
                  )}
                </li>
              );
            })}
          </ul>
        )}
      </Section>
    </LandingCard>
  );
}

// ── Services ────────────────────────────────────────────────────────────────

/** Every app's services strip (OverviewServicesStrip's chips): a row per app under its tag, then All services (the blended Services page). */
function BlendedServices({
  shown,
  solo,
  signals,
  allHref,
  hrefOf,
}: {
  shown: readonly BlendedApp[];
  solo: boolean;
  signals: ReadonlyMap<string, AppSignals>;
  allHref: string;
  hrefOf: (app: SeveralApp, target: ConsoleTarget, extra?: Record<string, unknown>) => string;
}) {
  const results = shown.map((app) => signals.get(app.app));
  const known = results.every((result) => result && !result.servicesLoading);
  const total = results.reduce((sum, result) => sum + (result?.services.length ?? 0), 0);
  const attention = results.reduce((sum, result) => sum + (result?.servicesAttention ?? 0), 0);
  return (
    <section className="min-w-0 space-y-3" data-testid="overview-services-strip">
      <div className="flex min-h-7 items-center justify-between gap-3">
        <h2 className="min-w-0 text-section text-ink">
          Services
          {known && (
            <span className="ml-2 text-meta font-normal text-ink-muted">
              {total}
              {attention > 0 ? ` · ${attention} need${attention === 1 ? "s" : ""} attention` : ""}
            </span>
          )}
        </h2>
        <GroupLink href={allHref} className="no-color -mr-2 inline-flex h-7 items-center gap-1 rounded-md px-2 text-meta text-ink-muted hover:bg-ink/5 hover:text-ink">
          All services
          <ArrowRight className="h-3 w-3" aria-hidden="true" />
        </GroupLink>
      </div>
      {/* An app's chips under its tag (none when it is the only app), a grid across the card's whole width. */}
      <ul className="space-y-3">
        {shown.map((app) => {
          const result = signals.get(app.app);
          return (
            <li key={app.key} className="min-w-0 space-y-2" data-testid={`overview-services-${app.app}`}>
              {!solo && <AppTag app={app} href={hrefOf(app, { kind: "services" })} />}
              {!result || result.servicesLoading ? (
                <div className="h-9 animate-pulse rounded-lg bg-ink/5 motion-reduce:animate-none" aria-label={`Loading ${app.name}'s services`} />
              ) : result.services.length === 0 ? (
                <p className="text-ui text-ink-muted">Nothing has reported yet.</p>
              ) : (
                <ServiceChips
                  rows={result.services}
                  showEnv={result.services.some((other) => other.envName !== result.services[0]!.envName)}
                  hrefOf={(row) =>
                    row.type === "database" ? hrefOf(app, { kind: "data" }, { env: row.envName }) : hrefOf(app, { kind: "service", name: row.name }, row.envName ? { env: row.envName } : {})
                  }
                />
              )}
            </li>
          );
        })}
      </ul>
    </section>
  );
}
