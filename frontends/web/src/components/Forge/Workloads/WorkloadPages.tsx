// Copyright (c) 2025 Reliant Labs

/**
 * The Overview and a workload as console routes: /forge/p/:project and
 * /forge/p/:project/workloads/:env/:name.
 *
 * This file only adapts the console to the pages: the project, the scope and
 * the environments from the console context, the URL's search state, the
 * restart, and the rollback (through the shared plan flow). OverviewHome and WorkloadDetail hold the pages themselves and know
 * nothing about routing — which is what lets the preview and the tests mount
 * them on fixtures.
 */

import { useCallback, useMemo } from "react";
import { useNavigate, useParams, useSearch } from "@tanstack/react-router";
import { useMutation, useQueryClient } from "@tanstack/react-query";

import { transport as appTransport } from "@/lib/connect";
import { useTransport } from "@/lib/transportScope";
import { appDatabaseServiceKeys } from "@/hooks/controlplane/app-database-service-hooks_gen";
import { useForgeDomains } from "@/hooks/forge-domain-queries";
import { useCloudEnvStatus, useCloudEnvStatuses, useEnvironmentShape, useEnvironmentShapes, useSetWorkloadRunState } from "@/hooks/forge-queries";
import { invalidateAllObservability } from "@/hooks/observability-queries";
import { useEnvPromotions } from "@/hooks/release-queries";
import { isMergedEnvId, ownerOf, qualify, useAppSet } from "@/hooks/appSet";
import { useScopeName } from "../../Layout/scope/scopeActions";
import { isPlacedKind, type LiveEnvKind } from "@/services/forge/live";
import { restartWorkload, type RestartedWorkload } from "@/services/forge/cloudEnvs";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

import { useShellFrame } from "@/components/Layout/shell/shellFrame";

import { rosterReadFailed, useForgeConsole } from "../Console/consoleContext";
import { deployStatusUnread } from "../Console/DeployStatusUnread";
import { ENV_ALL } from "../Console/envScope";
import { consolePath, withSearch } from "../Console/paths";
import { CloudNotice } from "../SourceNotices";
import { DeployRunsBanner } from "../Deploy/DeployRuns";
import { rollbackTargets, type RollbackTarget } from "../Promote/rollback";
import { usePromoteFlow } from "../Promote/usePromoteFlow";
import { usePromoterNames } from "../Releases/useReleaseData";
import { promoterOf } from "../Releases/releaseModel";
import { AppCodeCard } from "../Console/AppCodeCard";
import { OverviewHome, type HostedByEnv, type OverviewHrefs, type OverviewRollback, type OverviewSearch } from "./OverviewHome";
import { WorkloadDetail, type HostedObservation, type WorkloadActions, type WorkloadDetailSearch, type WorkloadRollback } from "./WorkloadDetail";
import type { StripEnv } from "./workloadModel";
import { useObsReadOnly } from "../Observability/obsReadOnly";
import { AppDeletionBanner } from "../Overview/AppDeletion";
import { rowForRef } from "../../Layout/sidebar/shellProject";
import { ProjectChats } from "../../Projects/ProjectChats";
import { NoAppLanding } from "../../Projects/NoAppLanding";
import { useSelectorCatalog } from "../../Projects/ProjectSelector";
import { TourOfferCard } from "../../Onboarding/TourOffer";

/** The roster's recorded, deployed environments as the Overview's strip needs them: prod first, previews last. */
export function useStripEnvs(): { envs: StripEnv[]; loading: boolean } {
  const { roster, forgeProject } = useForgeConsole();
  const set = useAppSet();
  const names = usePromoterNames(forgeProject);
  // The declared workloads matter only where nothing is placed to observe
  // (an unplaced env with declared services and no telemetry is "Unobserved"),
  // so only those environments' shapes are fetched.
  const shapes = useEnvironmentShapes(
    roster.envs.map(({ live }) => (live && live.kind !== "local" && live.declared && !isPlacedKind(live.kind) ? live.id : ""))
  );
  const envs = useMemo(
    () =>
      roster.envs
        .flatMap((candidate): StripEnv[] => {
          const live = candidate.live;
          // A local environment runs on a developer's machine: nothing is deployed to watch.
          if (!live || live.kind === "local") return [];
          return [
            {
              id: live.id,
              name: candidate.name,
              release: live.release,
              ...(set && isMergedEnvId(live.id)
                ? {
                    // Newest first: the cell shows the first, then how many more.
                    releases: [...(set.membersOfEnv.get(live.id) ?? [])]
                      .filter((member) => member.release)
                      .sort((a, b) => (Date.parse(b.promotedAt ?? "") || 0) - (Date.parse(a.promotedAt ?? "") || 0))
                      .map((member) => qualify(set, "versions", member.project, member.release)),
                  }
                : {}),
              promotedAt: live.promotedAt,
              promotedBy: promoterOf(live, names),
              preview: live.kind === "preview",
              placed: isPlacedKind(live.kind),
              declared: (shapes.get(live.id)?.shape?.workloads ?? []).map((workload) => workload.name).filter(Boolean),
            },
          ];
        })
        .sort((a, b) => Number(a.preview) - Number(b.preview) || (a.name === "prod" ? -1 : b.name === "prod" ? 1 : a.name.localeCompare(b.name))),
    [roster.envs, names, shapes, set]
  );
  return { envs, loading: roster.isLoading || roster.resolvingName };
}

/** Merge `next` into the current search, dropping cleared keys, without a history entry. */
function useSearchUpdater<T extends object>() {
  const navigate = useNavigate();
  return useCallback(
    (next: Partial<T>, options: { replace?: boolean } = { replace: true }) =>
      void navigate({
        to: ".",
        search: (prev: Record<string, unknown>) => ({ ...prev, ...next }),
        replace: options.replace,
      }),
    [navigate]
  );
}

/**
 * Why Restart and Stop/Start cannot run in an environment of this kind, or
 * null when they can (hosted: persistent or preview). Said per kind, because
 * the true sentence differs: a local environment runs on a developer's
 * machine, a self-managed one on the team's own cluster, an unknown one is a
 * kind this build does not recognise.
 */
export function actionsUnavailableReason(kind: LiveEnvKind, envName: string): string | null {
  switch (kind) {
    case "persistent":
    case "preview":
      return null;
    case "self_managed":
      return `Restart and Stop are offered for environments Reliant hosts. ${envName} runs on your own cluster, so restart it there (kubectl rollout restart).`;
    case "local":
      return `${envName} is a local environment: it runs on a developer's machine with forge env up, so there is nothing deployed to restart. Restart it from that machine.`;
    default:
      return `Reliant does not recognise how ${envName} is run, so it offers no actions on its workloads.`;
  }
}

/**
 * What each environment would roll back to, and the plan flow that does it —
 * the same targets the Overview's "Needs attention" and a workload's page
 * offer. Previews are left out: a preview is replaced, not rolled back.
 */
export function useRollback(envs: readonly { id: string; name: string; release: string; preview?: boolean }[]): {
  rollback: OverviewRollback;
  dialog: React.ReactNode;
} {
  // Over a set of apps (hooks/appSet.tsx) an environment is each member's of that name, each with
  // its own ledger and its own way back: the targets are the members' envs, read by their own ids.
  const set = useAppSet();
  const long = useMemo(
    () =>
      envs
        .filter((candidate) => !candidate.preview && candidate.release)
        .flatMap((candidate) =>
          set && isMergedEnvId(candidate.id)
            ? (set.membersOfEnv.get(candidate.id) ?? []).filter((member) => member.release).map((member) => ({ id: member.id, name: member.name, release: member.release, app: member.project }))
            : [{ id: candidate.id, name: candidate.name, release: candidate.release, app: undefined as string | undefined }]
        ),
    [envs, set]
  );
  const ledgers = useEnvPromotions(long.map((candidate) => candidate.id));
  const key = long.map((candidate) => `${candidate.id}:${ledgers.get(candidate.id)?.data?.[0]?.id ?? ""}`).join(",");
  const { targets, byApp } = useMemo(() => {
    const byApp = new Map<string, RollbackTarget>();
    const targets = new Map<string, RollbackTarget>();
    for (const candidate of long) {
      const found = rollbackTargets([candidate], new Map([[candidate.id, ledgers.get(candidate.id)?.data]])).get(candidate.name);
      if (!found) continue;
      if (!candidate.app) {
        targets.set(candidate.name, found);
        continue;
      }
      const target = { ...found, app: candidate.app, current: qualify(set, "versions", candidate.app, found.current), previous: qualify(set, "versions", candidate.app, found.previous) };
      byApp.set(`${candidate.app}\u0000${candidate.name}`, target);
    }
    return { targets, byApp };
    // `ledgers` is a fresh Map per render; `key` changes when a ledger's head moves.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [long, key, set]);
  const { control, dialog } = usePromoteFlow();
  const rollback = useMemo<OverviewRollback>(
    () => ({
      targets,
      // An item's own member: the one that raised its alert or runs its workload, else the one member with that environment.
      targetOf: set
        ? (item) => {
            const owner = item.app ?? (item.workload ? ownerOf(set, "workloads", item.workload).app : undefined);
            if (owner) return byApp.get(`${owner}\u0000${item.envName}`);
            const candidates = [...byApp.values()].filter((target) => target.env === item.envName);
            return candidates.length === 1 ? candidates[0] : undefined;
          }
        : undefined,
      onRollback: (target: RollbackTarget) => control.onPromote({ version: target.previous, env: target.env, intent: "rollback", app: target.app }),
      blockedReason: control.blockedReason,
    }),
    [targets, byApp, set, control]
  );
  return { rollback, dialog };
}

/**
 * Each deployed environment's GetStatus observation, by environment name then
 * workload name. Every kind is asked, self-managed included: its services run
 * on the customer's cluster, but the sites the platform serves for it are
 * deployments GetStatus reports, and the Frontends panel links them.
 */
export function useHostedByEnv(envs: StripEnv[]): { hosted: HostedByEnv; loading: boolean } {
  const statuses = useCloudEnvStatuses(envs.map((candidate) => candidate.id));
  const key = envs.map((candidate) => `${candidate.id}:${statuses.get(candidate.id)?.data ? "1" : "0"}`).join(",");
  const loading = envs.some((candidate) => statuses.get(candidate.id)?.isLoading);
  const hosted = useMemo(() => {
    const out = new Map<string, Map<string, ForgeHostedWorkload>>();
    for (const candidate of envs) {
      const workloads = statuses.get(candidate.id)?.data?.workloads ?? [];
      out.set(candidate.name, new Map(workloads.filter((w) => w.name).map((w) => [w.name!, w])));
    }
    return out;
    // `statuses` is a fresh Map per render; `key` changes when any status lands.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [envs, key]);
  return { hosted, loading };
}

/**
 * The project's landing page (U6c: Home and Overview merged into ONE
 * "Overview"). Several projects in the shell: the console shows the
 * blended Overview instead (Workloads/blend/BlendedOverview.tsx: every app
 * at once, through this page's own hooks). Nothing deployed: the project's chats and the way to
 * deploy it (NoAppLanding). Otherwise the summary — health, what needs
 * attention, the live state, recent releases — with the project's chats.
 */
export function OverviewPage() {
  const { roster, projectId, forgeProject } = useForgeConsole();
  const { catalog } = useSelectorCatalog(undefined);
  if (!roster.isLoading && !roster.resolvingName && roster.envs.length === 0 && !rosterReadFailed(roster)) {
    const row = projectId ? rowForRef(catalog, { kind: "project", id: projectId }) : undefined;
    return <NoAppLanding projectId={projectId} name={row?.name ?? forgeProject} app={forgeProject} />;
  }
  return <ProjectOverviewPage />;
}

function ProjectOverviewPage() {
  const { forgeProject, env, roster, href, projectId, apps } = useForgeConsole();
  // Over a set of apps (hooks/appSet.tsx): every member project's chats, named as the breadcrumb names the scope.
  const set = useAppSet();
  const scopeName = useScopeName();
  const memberProjects = useMemo(() => (apps ?? []).flatMap((member) => (member.projectId ? [member.projectId] : [])), [apps]);
  const chats = set ? (
    memberProjects.length > 0 ? <ProjectChats projectId={memberProjects} name={scopeName ?? forgeProject} /> : undefined
  ) : projectId ? (
    <ProjectChats projectId={projectId} name={forgeProject} />
  ) : undefined;
  // In the project shell the Overview is the summary; the full tables are Services' (U6b round 3).
  const { inShell } = useShellFrame();
  const navigate = useNavigate();
  const search = useSearch({ strict: false }) as OverviewSearch;
  const onSearch = useSearchUpdater<OverviewSearch>();
  const { envs, loading } = useStripEnvs();
  const { hosted, loading: hostedLoading } = useHostedByEnv(envs);
  // The org's domains show which custom domains serve each frontend. Only the
  // frontends panel reads them, and a failed read just leaves that column out.
  const domains = useForgeDomains();
  const { rollback, dialog } = useRollback(envs);
  const hrefs = useMemo<OverviewHrefs>(
    () => ({
      // The workload page carries the window, so its charts open on the one the reader was looking at.
      workload: (name, envName) => href({ kind: "workload", env: envName, name }, { range: search.range }),
      release: (version, open) => href({ kind: "release", version }, open ?? {}),
      releases: href({ kind: "releases" }),
      alerts: href({ kind: "obs-view", view: "alerts" }),
      scoped: (envName) => href({ kind: "overview" }, { env: envName, q: search.q, status: search.status, kind: search.kind, range: search.range }),
      // The Users page, scoped to the environment in scope (prod, the first, when every environment is).
      users: href({ kind: "users" }, { env: env !== ENV_ALL ? env : (envs[0]?.name ?? "prod") }),
      dashboard: (key) => href({ kind: "dashboard", dashKind: "release", key }),
    }),
    [href, search.range, search.q, search.status, search.kind, env, envs]
  );
  return (
    <div className="space-y-4" data-testid="console-overview">
      <CloudNotice availability={roster.live.data?.availability} detail={roster.live.data?.detail} />
      {/* A scheduled deletion stops every environment: the app's front page says so first. */}
      <AppDeletionBanner project={forgeProject} secretsHref={(envName, app) => href({ kind: "secrets" }, { env: envName }, app)} />
      {/* The app's home is where a person with no machine lands from Projects: the tour, offered once. */}
      <TourOfferCard />
      <OverviewHome
        project={forgeProject}
        env={env}
        envs={envs}
        envsLoading={loading}
        envsUnread={deployStatusUnread(roster.live)}
        search={search}
        onSearch={onSearch}
        hrefs={hrefs}
        navigateTo={(target) => void navigate({ href: target })}
        rollback={rollback}
        deploys={<DeployRunsBanner project={forgeProject} deployHref={(run) => href({ kind: "releases" }, { env: run.env, deploy: run.id })} />}
        hosted={hosted}
        hostedLoading={hostedLoading}
        domains={domains.data}
        domainsHref={href({ kind: "domains" })}
        chats={chats}
        summary={
          inShell
            ? {
                services: href({ kind: "services" }),
                service: (name, envName) => href({ kind: "service", name }, env === ENV_ALL && envName ? { env: envName } : {}),
                // The database's home is Data (U6e: "data and storage got mixed up").
                data: (envName) => href({ kind: "data" }, envName ? { env: envName } : {}),
                analytics: href({ kind: "analytics" }),
                events: href({ kind: "analytics", tab: "events" }),
              }
            : undefined
        }
        // The app's code (U13); the chats about it are the project's Chats card above.
        about={<AppCodeCard app={forgeProject} />}
      />
      {dialog}
    </div>
  );
}

export function WorkloadPage() {
  const { forgeProject, roster, href } = useForgeConsole();
  const { env: envName = "", name = "" } = useParams({ strict: false }) as { env?: string; name?: string };
  const search = useSearch({ strict: false }) as WorkloadDetailSearch & { env?: string };
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const transport = useTransport(appTransport);
  const scoped = roster.envs.find((candidate) => candidate.name === envName) ?? null;
  const live = scoped?.live ?? null;

  const onSearch = useCallback(
    (next: WorkloadDetailSearch, options: { replace?: boolean } = {}) =>
      void navigate({
        to: ".",
        // A tab switch REPLACES the explorer keys (WorkloadDetail passes the full set); the scope param rides along.
        search: (prev: Record<string, unknown>) => ({ env: prev.env as string | undefined, ...next }),
        replace: options.replace,
      }),
    [navigate]
  );

  const restart = useMutation<RestartedWorkload, Error, string>({
    // The environment the PATH names, by its control-plane id: a restart is always "in <env>".
    mutationFn: (environmentId) => restartWorkload(transport, environmentId, name),
    // The pods roll over the next minute: re-read the workload (its generated
    // ListWorkloads/GetWorkload reads included) so the Pods table follows.
    // The panel editor's databases refresh with them on their generated keys.
    onSuccess: () => {
      void invalidateAllObservability(queryClient);
      void queryClient.invalidateQueries({ queryKey: appDatabaseServiceKeys.listDashboardDatabases.all });
    },
  });
  const runState = useSetWorkloadRunState();
  const lock = useObsReadOnly();
  const placed = !!live && isPlacedKind(live.kind);
  const status = useCloudEnvStatus(placed ? live!.id : null);
  const actions = useMemo<WorkloadActions>(
    () => ({
      onRestart: () => restart.mutateAsync(live!.id),
      onSetRunState: (deploymentId, state) => runState.mutateAsync({ deploymentId, state }),
      unavailableReason: lock.readOnly ? (lock.reason ?? "Read-only") : live ? actionsUnavailableReason(live.kind, envName) : null,
    }),
    [restart, runState, live, envName, lock.readOnly, lock.reason]
  );
  // Whether the render declares this workload, for an unplaced env only: the
  // declared shape is fetched for this one environment.
  const shape = useEnvironmentShape(live && !placed && live.declared ? live.id : null);
  const hosted = useMemo<HostedObservation | null>(
    () => (placed ? { workload: status.data?.workloads.find((w) => w.name === name) ?? null, loading: status.isLoading } : null),
    [placed, status.data, status.isLoading, name]
  );

  const rollbackEnvs = useMemo(
    () => (live && live.kind !== "preview" ? [{ id: live.id, name: envName, release: live.release }] : []),
    [live, envName]
  );
  const { rollback: envRollback, dialog } = useRollback(rollbackEnvs);
  const rollback = useMemo<WorkloadRollback>(
    () => ({ target: envRollback.targets.get(envName) ?? null, onRollback: envRollback.onRollback, blockedReason: envRollback.blockedReason }),
    [envRollback, envName]
  );

  const hrefs = useMemo(
    () => ({
      overview: withSearch(consolePath(forgeProject, { kind: "overview" }), { env: envName }),
      release: (version: string) => href({ kind: "release", version }),
      activity: withSearch(consolePath(forgeProject, { kind: "activity" }), { env: envName, target: `workload:${name}` }),
      dashboards: href({ kind: "obs-view", view: "dashboards" }),
    }),
    [forgeProject, envName, name, href]
  );

  if (roster.isLoading || roster.resolvingName) {
    return <div data-testid="console-workload" data-state="loading" className="h-40 animate-pulse rounded-lg border border-border bg-surface motion-reduce:animate-none" />;
  }
  if (!live) {
    return (
      <div className="space-y-4" data-testid="console-workload">
        <CloudNotice availability={roster.live.data?.availability} detail={roster.live.data?.detail} />
        <p className="rounded-lg border border-dashed border-border bg-surface px-4 py-5 text-sm text-ink-muted" data-testid="workload-unrecorded-env">
          {scoped
            ? `Reliant has no record of ${envName} as a deployed environment, so ${name} has no telemetry or actions here.`
            : `There is no environment named ${envName} in this project.`}
        </p>
      </div>
    );
  }
  const { env: _scope, ...detailSearch } = search;
  return (
    <div className="space-y-4" data-testid="console-workload">
      <CloudNotice availability={roster.live.data?.availability} detail={roster.live.data?.detail} />
      <WorkloadDetail
        // Another workload is another page: an open dialog or popover never carries over.
        key={`${envName}/${name}`}
        project={forgeProject}
        env={{ id: live.id, name: envName }}
        name={name}
        search={detailSearch}
        onSearch={onSearch}
        hrefs={hrefs}
        actions={actions}
        hosted={hosted}
        rollback={rollback}
        declaredInRender={!placed && (shape.data?.workloads ?? []).some((workload) => workload.name === name)}
      />
      {dialog}
    </div>
  );
}
