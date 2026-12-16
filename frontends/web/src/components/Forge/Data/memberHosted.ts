// Copyright (c) 2026 Reliant Labs

/**
 * The Data page's managed stores over a SET of apps (hooks/appSet.tsx). The
 * live state a set reads has each environment's deployments merged (one
 * `prod` holding every member's), which is right for listing them but loses
 * which member each one is: and a database is read, woken, restored and
 * charted in ITS app's environment, by ITS name. So the cards read the
 * deployments per member environment (useCloudEnvStatuses on the member ids:
 * the same cache entries the merged status was built from), and each entry
 * knows its app; a name two members use is shown `app/name`.
 *
 * Outside a set (or for a page naming one member) this is null and the page
 * reads its live state as it always did.
 */

import type { AppSetValue } from "@/hooks/appSet";
import { appOfEnvId, collidingNames, isSetFocus, memberEnv, ownerOf, qualifyBy, useAppSet } from "@/hooks/appSet";
import { useCloudEnvStatuses } from "@/hooks/forge-queries";
import type { Workload } from "@/services/controlPlane/observability/types";
import type { ForgeHostedWorkload } from "@/services/forge/topology";

import type { AppLiveState, HostedByEnvName } from "../LiveState/useAppLiveState";

const NO_OWNERS: ReadonlyMap<string, ReadonlySet<string>> = new Map();

/** One member's deployments by environment name, and its environments' own ids. */
export interface MemberHosted {
  app: string;
  envs: { id: string; name: string }[];
  hosted: HostedByEnvName;
}

/** Each member's hosted deployments, when `live` is the set's (module comment); null otherwise. */
export function useMemberHosted(live: AppLiveState): MemberHosted[] | null {
  const set = useAppSet();
  const inSet = isSetFocus(set, live.app);
  const memberEnvs = inSet
    ? live.envs.flatMap((env) => (set.membersOfEnv.get(env.id) ?? []).map((member) => ({ id: member.id, name: env.name, app: appOfEnvId(set, member.id) ?? member.project })))
    : [];
  const statuses = useCloudEnvStatuses(memberEnvs.map((env) => env.id));
  if (!inSet) return null;
  const byApp = new Map<string, MemberHosted>();
  for (const member of set.members) byApp.set(member.app, { app: member.app, envs: [], hosted: new Map() });
  for (const env of memberEnvs) {
    const entry = byApp.get(env.app);
    if (!entry) continue;
    entry.envs.push({ id: env.id, name: env.name });
    const workloads = statuses.get(env.id)?.data?.workloads ?? [];
    (entry.hosted as Map<string, ReadonlyMap<string, ForgeHostedWorkload>>).set(env.name, new Map(workloads.filter((w) => w.name).map((w) => [w.name!, w])));
  }
  return [...byApp.values()];
}

/**
 * The set's ListWorkloads rows of `app`, as that app's own read has them: the
 * name it knows (not `app/name`) and its own environment id.
 */
export function memberWorkloads(set: AppSetValue, app: string, workloads: readonly Workload[]): Workload[] {
  return workloads.flatMap((w) => {
    const owner = ownerOf(set, "workloads", w.workload);
    if (owner.app !== app) return [];
    return [{ ...w, workload: owner.name, envId: memberEnv(set, app, w.envName)?.id ?? w.envId }];
  });
}

/**
 * Each entry's name as the set shows it: `app/name` where two members' entries
 * use it, as the browser names the databases it lists (hooks/memberEnvLists.ts),
 * so the switcher, the cards and the tables agree on every name.
 */
export function setLabels<E extends { app?: string; name: string }>(entries: readonly E[]): (E & { label: string })[] {
  const local = collidingNames(entries, (entry) => entry.app, (entry) => entry.name);
  return entries.map((entry) => ({ ...entry, label: qualifyBy(NO_OWNERS, entry.app, entry.name, local) }));
}
