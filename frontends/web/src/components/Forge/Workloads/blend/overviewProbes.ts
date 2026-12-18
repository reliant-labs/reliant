// Copyright (c) 2026 Reliant Labs

/**
 * The blended Overview's per-app reads (dev-docs/design/group-console.md,
 * "The blended Overview"): what no backend read answers for several apps at
 * once, each made by a probe per shown app (Console/blend useFanOut).
 *
 *   useAppAttention    inside the app's console context: the one-app
 *                      Overview's "Needs attention" (its roster's
 *                      environments, ListWorkloads, the org's alerts,
 *                      attentionItems) and its rollback targets and promote
 *                      flow (WorkloadPages useRollback), so a row's Roll back
 *                      is that app's own.
 *   useAppSignals      by app name: its requests, errors and p95 in the
 *                      page's environments (the one-app strip's panel, the
 *                      per-app breakdown under the group's strip), its deploys
 *                      in flight or failed, and its services strip's rows.
 *   useAppTestsAttention  by app name: its Tests rows of "Needs attention"
 *                      (the one-app Overview's TestsAttentionRows read), which
 *                      the page collapses into one row per kind across apps.
 *
 * Each returns memoised values: the fan-out compares results field by field
 * and republishes on any new object.
 */

import { useMemo, type ReactNode } from "react";
import { useSearch } from "@tanstack/react-router";
import { useQuery } from "@tanstack/react-query";

import { deployServiceKeys } from "@/hooks/controlplane/deploy-service-hooks_gen";
import { forgeRetry } from "@/hooks/forge-model";
import { useAlerts, useObservabilityOrg, usePanelQuery, useWorkloads } from "@/hooks/observability-queries";
import { useDeployRuns } from "@/hooks/release-queries";
import { orgQueryEnabled, orgRequest, useOrgScope, withOrgFailure } from "@/lib/orgScope";
import type { ObsScope } from "@/services/controlPlane/observability/types";
import { RANGE_PRESETS, type RangePreset } from "@/services/controlPlane/observability/window";
import { deploysNeedingAttention, type DeployRun } from "@/services/forge/deployAttempts";
import { toReleaseRecord, type ReleaseRecord } from "@/services/forge/releases";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { connectClient } from "@/lib/connect";
import { useClient } from "@/lib/transportScope";

import { useForgeConsole } from "../../Console/consoleContext";
import { ENV_ALL } from "../../Console/envScope";
import type { BlendedApp } from "../../Console/blend";
import { blendEnvOf } from "../../Console/blend";
import type { SeveralApp } from "../../Console/severalProjects";
import { useAppLiveState } from "../../LiveState/useAppLiveState";
import type { LiveStateModel } from "../../LiveState/liveStateModel";
import { redPanel } from "../../Observability/Home/homeModel";
import { useTestsAttention } from "../../Tests/surfaces/OverviewTests";
import type { TestsAttentionItem } from "../../Tests/surfaces/surfacesModel";
import type { OverviewRollback } from "../OverviewHome";
import { keepsStaleResult } from "../tileState";
import { useRollback, useStripEnvs } from "../WorkloadPages";
import { attentionItems, jobRows, serviceRows, OVERVIEW_RANGE, type AttentionItem, type StripEnv } from "../workloadModel";

/** The page's window, `?range=` (OVERVIEW_RANGE when it names none): read where the page's scope is not at hand. */
export function useBlendRange(): RangePreset {
  const search = useSearch({ strict: false }) as { range?: unknown };
  return (RANGE_PRESETS as readonly unknown[]).includes(search.range) ? (search.range as RangePreset) : OVERVIEW_RANGE;
}

// ── Needs attention, in the app's console ───────────────────────────────────

export interface AppAttention {
  items: AttentionItem[];
  /** The app's recorded environments: what a row's suspect release is judged against. */
  envs: StripEnv[];
  loading: boolean;
  /** Its workload read failed: only its firing alerts are listed. */
  failed: boolean;
  rollback: OverviewRollback;
  /** The app's promote dialog, while a rollback is being planned: rendered in its console context. */
  dialog: ReactNode;
}

/**
 * One app's "Needs attention", as its own Overview builds it
 * (OverviewHome): run inside the app's console context.
 */
export function useAppAttention(): AppAttention {
  const { forgeProject, env } = useForgeConsole();
  const range = useBlendRange();
  const { envs, loading: envsLoading } = useStripEnvs();
  const org = useObservabilityOrg();
  const orgId = org.orgId;
  const all = env === ENV_ALL;
  const scopedEnv = all ? null : (envs.find((candidate) => candidate.name === env) ?? null);
  const projectScope = useMemo<ObsScope | null>(() => (orgId ? { orgId, projectId: forgeProject, envIds: [], filters: [] } : null), [orgId, forgeProject]);
  const listed = useWorkloads(projectScope, range);
  const alerts = useAlerts(orgId);

  const workloads = useMemo(() => listed.data?.workloads ?? [], [listed.data]);
  const allJobs = useMemo(() => jobRows(listed.data?.jobs ?? [], ENV_ALL), [listed.data]);
  const services = useMemo(() => serviceRows(workloads, env, envs), [workloads, env, envs]);
  const jobs = useMemo(() => (all ? allJobs : allJobs.filter((row) => row.envName === env)), [allJobs, all, env]);
  const projectEnvIds = useMemo(() => new Set(envs.map((candidate) => candidate.id)), [envs]);
  const firing = useMemo(
    () => (alerts.data ?? []).filter((a) => a.state === "firing" && projectEnvIds.has(a.envId) && (all || a.envId === scopedEnv?.id)),
    [alerts.data, projectEnvIds, all, scopedEnv]
  );
  const items = useMemo(
    () => attentionItems(services, jobs, firing, (id) => envs.find((candidate) => candidate.id === id)?.name, Date.now()),
    [services, jobs, firing, envs]
  );

  const { rollback, dialog } = useRollback(envs);
  // The dialog is a new element on every render while it is open; it is the
  // same dialog until it closes (it is modal), so it is held by open/closed.
  const open = dialog ? "open" : "";
  const heldDialog = useMemo(() => dialog, [open]); // eslint-disable-line react-hooks/exhaustive-deps

  const loading = envsLoading || org.isLoading || listed.isLoading;
  const failed = !!listed.error && !keepsStaleResult(listed.error, listed.data);
  return useMemo(() => ({ items, envs, loading, failed, rollback, dialog: heldDialog }), [items, envs, loading, failed, rollback, heldDialog]);
}

// ── Requests, deploys and services, by app name ─────────────────────────────

export interface AppSignals {
  /** Requests, errors and p95 in the app's environments on the page, over the window; null until read. */
  requests: number | null;
  errors: number | null;
  p95: number | null;
  redLoading: boolean;
  redFailed: boolean;
  /** Its deploys in flight or failed (DeployRunsBanner's rule), newest first. */
  deploys: DeployRun[];
  /** Its services strip (OverviewServicesStrip's read). */
  services: LiveStateModel["rows"];
  servicesAttention: number;
  servicesLoading: boolean;
}

const NO_SERVICES: string[] = [];

/** One app's signals (the module comment). `app` is a BlendedApp: its environments in the page's scope ride on it. */
export function useAppSignals(app: SeveralApp): AppSignals {
  const range = useBlendRange();
  const env = blendEnvOf(useSearch({ strict: false }) as { env?: unknown });
  const org = useObservabilityOrg();
  const envKey = ((app as Partial<BlendedApp>).envs ?? []).map((candidate) => candidate.id).join(",");
  const scope = useMemo<ObsScope | null>(
    () => (org.orgId && envKey ? { orgId: org.orgId, projectId: app.app, envIds: envKey.split(","), filters: [] } : null),
    [org.orgId, app.app, envKey]
  );
  const panel = useMemo(() => redPanel("number"), []);
  const red = usePanelQuery(scope, range, panel, NO_SERVICES);
  const value = (label: string) => red.data?.series.find((series) => series.label === label)?.value ?? null;
  const requests = value("requests");
  const errors = value("errors");
  const p95 = value("p95");
  const redFailed = !!red.error && !red.data;

  const runs = useDeployRuns(app.app);
  const deploys = useMemo(() => deploysNeedingAttention(runs.data ?? []), [runs.data]);

  const live = useAppLiveState(app.app, env, range);
  const servicesLoading = live.envsLoading || (live.listed.isLoading && !live.listed.data);

  return useMemo(
    () => ({
      requests,
      errors,
      p95,
      redLoading: !scope || red.isLoading,
      redFailed,
      deploys,
      services: live.rows,
      servicesAttention: live.attention,
      servicesLoading,
    }),
    [requests, errors, p95, scope, red.isLoading, redFailed, deploys, live.rows, live.attention, servicesLoading]
  );
}

// ── Tests rows, by app name ─────────────────────────────────────────────────

export interface AppTestsAttention {
  /** Its default branch's Tests rows (surfacesModel testsAttentionItems); empty while unread, failed or not served. */
  items: TestsAttentionItem[];
}

/** One app's Tests rows of "Needs attention" (the module comment). */
export function useAppTestsAttention(app: SeveralApp): AppTestsAttention {
  const { items } = useTestsAttention(app.app);
  return useMemo(() => ({ items }), [items]);
}

// ── Recent releases, one read ───────────────────────────────────────────────

/** Page size, not a cap on membership: a shared version can span pages. */
const RECENT_ACROSS_LIMIT = 20;
/** ListReleases names at most this many projects. */
const RELEASES_MAX_PROJECTS = 50;

/**
 * Read complete version membership before the rail takes its five groups.
 * Pages are ordered by cut time, not version: another app can cut the same
 * version much later, so even seeing a sixth version cannot end the scan.
 * Pre-project releases and unrelated apps from older servers are left out.
 */
export function useReleasesAcross(apps: readonly string[]) {
  const org = useOrgScope();
  const client = useClient(DeployService, connectClient(DeployService));
  const named = useMemo(() => [...new Set(apps)].sort(), [apps]);
  const req = orgRequest({ projects: named, limit: RECENT_ACROSS_LIMIT }, org.orgId);
  return useQuery(
    withOrgFailure(
      {
        // Separate from the generated single-page response, but retain its
        // prefix so release invalidations also refresh this complete read.
        queryKey: [...deployServiceKeys.listReleases(req), "complete-membership"],
        queryFn: async ({ signal }: { signal: AbortSignal }): Promise<ReleaseRecord[]> => {
          const keep = new Set(named);
          const releases: ReleaseRecord[] = [];
          const cursors = new Set<string>();
          let cursor = "";
          do {
            signal.throwIfAborted();
            const res = await client.listReleases(cursor ? { ...req, beforeReleaseId: cursor } : req, { signal });
            releases.push(...res.releases.map(toReleaseRecord).filter((release) => release.version !== "" && keep.has(release.project)));
            const next = res.nextBeforeReleaseId ?? "";
            if (next && cursors.has(next)) throw new Error("The release cursor did not advance. Try again later.");
            if (next) cursors.add(next);
            cursor = next;
          } while (cursor);
          return releases.sort((a, b) => (b.createdAt ?? "").localeCompare(a.createdAt ?? ""));
        },
        enabled: named.length > 0 && named.length <= RELEASES_MAX_PROJECTS && orgQueryEnabled(org),
        staleTime: 15_000,
        retry: forgeRetry,
      },
      org
    )
  );
}
