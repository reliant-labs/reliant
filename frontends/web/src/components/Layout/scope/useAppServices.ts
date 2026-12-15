// Copyright (c) 2026 Reliant Labs

/**
 * An app's services (its workloads), for the breadcrumb's Service level and
 * the nav's services section: one row per workload name, in the environment
 * that names it first (prod, then the rest), with its health. One
 * ListWorkloads read per app, the same entry the app's Overview reads.
 */

import { useMemo } from "react";

import { useWorkloads } from "@/hooks/observability-queries";
import { useOrgScope } from "@/lib/orgScope";
import type { ObsScope, Workload, WorkloadHealth, WorkloadKind } from "@/services/controlPlane/observability/types";

export interface AppService {
  name: string;
  env: string;
  health: WorkloadHealth;
  kind: WorkloadKind;
}

const RANGE = "24h" as const;

/** Prod first, then by name: the environment a service's page opens in. */
const envRank = (env: string) => (env === "prod" ? 0 : env === "staging" ? 1 : 2);

export function servicesOf(workloads: readonly Pick<Workload, "workload" | "envName" | "health" | "kind">[]): AppService[] {
  const byName = new Map<string, AppService>();
  for (const w of [...workloads].sort((a, b) => envRank(a.envName) - envRank(b.envName))) {
    if (!byName.has(w.workload)) byName.set(w.workload, { name: w.workload, env: w.envName, health: w.health, kind: w.kind });
  }
  return [...byName.values()];
}

export function useAppServices(app: string | null | undefined, enabled = true): { services: AppService[] | undefined } {
  const { orgId } = useOrgScope();
  const scope = useMemo<ObsScope | null>(() => (orgId && app && enabled ? { orgId, projectId: app, envIds: [], filters: [] } : null), [orgId, app, enabled]);
  const listed = useWorkloads(scope, RANGE);
  const services = useMemo(() => (listed.data ? servicesOf(listed.data.workloads) : undefined), [listed.data]);
  return { services };
}
