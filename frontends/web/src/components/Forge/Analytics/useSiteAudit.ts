// Copyright (c) 2026 Reliant Labs

/**
 * The reads behind Site insights' SEO and Accessibility views, and behind a
 * site's audit scores anywhere else (the static site's page):
 *
 *   useAuditTarget()       which site and environment the view reads: the
 *                          URL's `?site=` and the console's environment scope,
 *                          over the project's hosted static sites (GetStatus)
 *   useSiteAudit(target)   GetSiteAudit's newest finished audit of it, polled
 *                          while one is queued or running
 *   useRunSiteAudit()      RunSiteAudit, which refreshes the read
 *   useSiteAuditScores()   one site's SEO and accessibility scores and their
 *                          deltas, for a summary card
 *
 * All reads go through the generated SiteAuditService hooks, so the demo's
 * and the sample tour's transport scope answers them like any other.
 */

import { useMemo } from "react";
import { useQueryClient } from "@tanstack/react-query";

import { siteAuditServiceKeys, useGetSiteAudit, useRunSiteAudit as useRunSiteAuditRpc } from "@/hooks/controlplane/site-audit-service-hooks_gen";
import { appOfEnvId, collidingNames, expandEnvIds, isMergedEnvId, isSetFocus, memberEnv, mergedEnvName, ownerOf, useAppSet, type AppSetValue } from "@/hooks/appSet";
import { useCloudEnvStatuses, useLiveView } from "@/hooks/forge-queries";
import { useObservabilityOrg } from "@/hooks/observability-queries";

import { useForgeConsole } from "../Console/consoleContext";
import { liveStateEnvs } from "../LiveState/liveStateModel";
import { useSiteChoice } from "./siteInsightsParts";
import { auditSitesOf, auditTargetOf, categoryScore, scoreDelta, siteAuditOf, type AuditCategory, type AuditSite, type AuditSiteEnv, type AuditTarget, type SiteAudit } from "./siteAuditModel";

/** How often a view re-reads while an audit is queued or running. */
export const SITE_AUDIT_POLL_MS = 30_000;

/** The project's hosted static sites, each with the environments it is deployed in (prod first). */
export function useAuditSites(project: string): { sites: AuditSite[]; loading: boolean } {
  const live = useLiveView(project);
  const set = useAppSet();
  const inSet = isSetFocus(set, project);
  const merged = useMemo(() => liveStateEnvs(live.data?.envs ?? []), [live.data]);
  // Over a set of apps (hooks/appSet.tsx) a site is one member's, in that member's own environment:
  // each merged environment reads as its members' (the same cache entries its merged status is built from).
  const envs = useMemo(() => (inSet ? merged.flatMap((env) => expandEnvIds(set, [env.id]).map((id) => ({ ...env, id }))) : merged), [inSet, set, merged]);
  const statuses = useCloudEnvStatuses(envs.map((env) => env.id));
  const loading = live.isLoading || envs.some((env) => statuses.get(env.id)?.isLoading);
  const workloads = new Map(envs.map((env) => [env.id, statuses.get(env.id)?.data?.workloads ?? []]));
  const sites = inSet ? memberSites(set, envs, workloads) : auditSitesOf(envs, workloads);
  return { sites, loading };
}

/** Each member's sites over its own environments, a name two members both use shown `app/name` (hooks/appSet.tsx). */
function memberSites(set: AppSetValue, envs: readonly AuditSiteEnv[], workloads: ReadonlyMap<string, readonly { name?: string; tier?: string }[]>): AuditSite[] {
  const perApp = set.members.map((member) => ({ app: member.app, sites: auditSitesOf(envs.filter((env) => appOfEnvId(set, env.id) === member.app), workloads) }));
  const rows = perApp.flatMap(({ app, sites }) => sites.map((site) => ({ app, site })));
  const colliding = collidingNames(rows, (row) => row.app, (row) => row.site.frontend);
  return rows
    .map(({ app, site }) => (colliding.has(site.frontend) ? { ...site, frontend: `${app}/${site.frontend}` } : site))
    .sort((a, b) => a.frontend.localeCompare(b.frontend));
}

/** Which site and environment the audit view reads, and the choices it has. */
export function useAuditTarget(): { target: AuditTarget; sites: AuditSite[]; loading: boolean; site: string | undefined; setSite: (site: string | undefined) => void } {
  const { forgeProject, env } = useForgeConsole();
  const { site, setSite } = useSiteChoice();
  const { sites, loading } = useAuditSites(forgeProject);
  const target = useMemo(() => auditTargetOf({ project: forgeProject, site, env, sites }), [forgeProject, site, env, sites]);
  return { target, sites, loading, site, setSite };
}

/** One site's newest finished audit (and the one in progress, and the quota). */
export function useSiteAudit(target: { envId: string; frontend: string } | null, { enabled = true }: { enabled?: boolean } = {}) {
  const org = useObservabilityOrg();
  const orgId = org.orgId ?? undefined;
  const read = useMemberSite(target);
  const req = read ? { selector: { case: "latest" as const, value: { environmentId: read.envId, frontend: read.frontend } }, orgId } : { selector: { case: undefined } };
  return useGetSiteAudit(req, {
    enabled: enabled && !!read && !!orgId,
    select: siteAuditOf,
    refetchInterval: (query) => (query.state.data?.inProgress ? SITE_AUDIT_POLL_MS : false),
  });
}

/**
 * The site a read or a write names: over a set of apps (hooks/appSet.tsx) a
 * site is one member's, in its own environment under the name it knows;
 * `target` as it is outside a set.
 */
export function useMemberSite<T extends { envId: string; frontend: string }>(target: T | null): { envId: string; frontend: string } | null {
  const set = useAppSet();
  if (!target || !set) return target;
  if (isMergedEnvId(target.envId)) return memberSite(set, target);
  // A member's own environment (useAuditSites): the name its app knows (`billing/web` → `web`).
  const owner = ownerOf(set, "workloads", target.frontend);
  return owner.name === target.frontend ? target : { envId: target.envId, frontend: owner.name };
}

/** A site of the set (a merged environment, a name maybe `app/name`) as its member knows it; null when no member has it there. */
function memberSite(set: AppSetValue, target: { envId: string; frontend: string }): { envId: string; frontend: string } | null {
  const owner = ownerOf(set, "workloads", target.frontend);
  const env = owner.app ? memberEnv(set, owner.app, mergedEnvName(target.envId)) : null;
  return env ? { envId: env.id, frontend: owner.name } : null;
}

/** RunSiteAudit; on success every cached audit read refreshes, so the view shows the queued one. */
export function useRunSiteAudit() {
  const queryClient = useQueryClient();
  return useRunSiteAuditRpc({
    onSuccess: () => void queryClient.invalidateQueries({ queryKey: siteAuditServiceKeys.getSiteAudit.all }),
  });
}

export interface SiteAuditScore {
  /** 0–100; null before the first audit, or when the pass that scores it has not run. */
  score: number | null;
  /** Against the previous release's audit; null with none. */
  delta: number | null;
  /** The release the score is of. */
  release: string;
}

/**
 * One site's SEO and accessibility scores, for a page that shows them beside
 * other things (the static site's page, Services/SiteDetail):
 *
 *   const scores = useSiteAuditScores({ envId, frontend });
 *   scores.seo.score // 0–100, or null before the first audit
 */
export function useSiteAuditScores(target: { envId: string; frontend: string } | null): Record<AuditCategory, SiteAuditScore> & { audit: SiteAudit | undefined; isLoading: boolean; error: unknown } {
  const query = useSiteAudit(target);
  const audit = query.data;
  const of = (category: AuditCategory): SiteAuditScore => {
    const score = categoryScore(audit?.audit ?? null, category);
    return { score, delta: scoreDelta(score, categoryScore(audit?.previous ?? null, category)), release: audit?.audit?.release ?? "" };
  };
  return { seo: of("seo"), accessibility: of("accessibility"), audit, isLoading: query.isLoading, error: query.error };
}
