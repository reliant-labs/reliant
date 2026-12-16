// Copyright (c) 2026 Reliant Labs

/**
 * React Query hooks for the ML tab (components/Forge/Ml), over MlApiContext
 * (so tests hand them an in-memory api, and the demo shell its fixture pack).
 *
 * Every key starts with `["ml", orgId]`, so two orgs never share an answer;
 * the "ml" root is org-scoped (store/activeOrgStore ORG_SCOPED_QUERY_ROOTS),
 * so an org switch drops them all. The entitlement is cached for a minute:
 * it changes when Reliant grants or revokes it, and a revocation shows up
 * sooner anyway, as an ML read answering FEATURE_NOT_ENTITLED.
 */

import { create, type DescField, type DescMessage, type DescMethod } from "@bufbuild/protobuf";
import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";

import { useRouteOrgIdOverride } from "@/lib/orgScope";
import { currentOrgId } from "@/services/controlPlane/orgs";
import { mlRetry, mlRetryDelay } from "@/services/controlPlane/ml/errors";
import type { MlMethod, MlRequest, MlResponse } from "@/services/controlPlane/ml/mlApi";
import { useMlApi, useLegacyMlApi, type MlApi } from "@/services/controlPlane/ml/MlApiContext";
import { ML_FEATURE, type MlOutcome, type OrgEntitlement } from "@/services/controlPlane/ml/types";

export const mlKeys = {
  /** The page's org when the route names none. */
  org: () => ["ml", "org"] as const,
  all: (orgId: string) => ["ml", orgId] as const,
  entitlements: (orgId: string) => [...mlKeys.all(orgId), "entitlements"] as const,
  machines: (orgId: string) => [...mlKeys.all(orgId), "machines"] as const,
  stack: (orgId: string) => [...mlKeys.all(orgId), "stack"] as const,
  findings: (orgId: string) => [...mlKeys.all(orgId), "findings"] as const,
  runs: (orgId: string, project: string) => [...mlKeys.all(orgId), "runs", project] as const,
  models: (orgId: string, project: string) => [...mlKeys.all(orgId), "models", project] as const,
  inference: (orgId: string, project: string) => [...mlKeys.all(orgId), "inference", project] as const,
  /** One rpc's answer to one request (the request is part of the key, so every distinct read caches apart). */
  read: (orgId: string, method: string, req: unknown) => [...mlKeys.all(orgId), "read", method, requestKey(req)] as const,
};

/** A request as a cache key: JSON, with int64s (a Timestamp's seconds) as strings, which JSON cannot hold. */
function requestKey(req: unknown): string {
  return JSON.stringify(req, (_key, value: unknown) => (typeof value === "bigint" ? value.toString() : value));
}

const READ = { retry: mlRetry, retryDelay: mlRetryDelay, staleTime: 30_000 } as const;

/**
 * The org every ML request names (they take a REQUIRED org_id). On an org
 * page it is the route's org (lib/orgScope.ts); outside the org tree (the
 * flag off, the demo shell) the tab's org, read once.
 */
export function useMlOrg() {
  const routeOrg = useRouteOrgIdOverride();
  const org = useQuery({ queryKey: mlKeys.org(), queryFn: () => currentOrgId(), staleTime: 5 * 60_000, enabled: routeOrg === undefined });
  if (routeOrg !== undefined) return { orgId: routeOrg, isLoading: routeOrg === null, error: null as unknown, refetch: org.refetch };
  return { orgId: org.data ?? null, isLoading: org.isLoading, error: org.error as unknown, refetch: org.refetch };
}

/** The org's entitlement to `ml`: what the gate predicts from (the server still decides). */
export function useMlEntitlement(orgId: string | null) {
  const api = useMlApi();
  return useQuery({
    queryKey: mlKeys.entitlements(orgId ?? ""),
    queryFn: ({ signal }) => api.getMyOrgEntitlements(orgId!, { signal }),
    enabled: !!orgId,
    retry: mlRetry,
    retryDelay: mlRetryDelay,
    staleTime: 60_000,
    select: mlEntitlementOf,
  });
}

/** The `ml` row of an entitlement list; a list without it is "not enabled, never requested". */
export function mlEntitlementOf(features: OrgEntitlement[]): OrgEntitlement {
  return features.find((f) => f.feature === ML_FEATURE) ?? { feature: ML_FEATURE, enabled: false, requestedAtMs: null, grantedAtMs: null };
}

/**
 * Request access to ML. The server records it once per org; its answer
 * replaces the cached entitlement, so the page shows "Requested on …" from
 * what the server stored. The gate (MlRoute's onRequestRecorded) then
 * refetches the entitlement and re-evaluates access against it.
 */
export function useRequestMlAccess(orgId: string | null) {
  const api = useMlApi();
  const qc = useQueryClient();
  return useMutation({
    // Changing org resets the observer, including pending/error/result state.
    mutationKey: [...mlKeys.all(orgId ?? ""), "request-access"],
    mutationFn: (note?: string) => api.requestOrgEntitlement(orgId!, ML_FEATURE, note),
    onSuccess: (result) => {
      if (!orgId) return;
      const key = mlKeys.entitlements(orgId);
      qc.setQueryData<OrgEntitlement[]>(key, (prev = []) => [...prev.filter((f) => f.feature !== ML_FEATURE), result.entitlement]);
    },
  });
}

/**
 * Any MlEarlyAccessService read for `orgId`, by its client method name
 * (`useMlRead(orgId, "getMlRun", { run })`), as an MlOutcome over the
 * generated response. Pass `enabled: false` to hold a read whose request is
 * not known yet. `apps`: the apps the page shows (Forge/Ml/kit/scope.ts), which
 * a read that takes a `project` covers (readOverApps); null or absent, the org's.
 */
export function useMlRead<M extends MlMethod>(orgId: string, method: M, req: MlRequest<M>, opts: { enabled?: boolean; apps?: readonly string[] | null } = {}) {
  const api = useMlApi();
  const apps = appsOfRead(method, req, opts.apps);
  return useQuery({
    queryKey: apps ? [...mlKeys.read(orgId, method, req), "apps", apps.join(",")] : mlKeys.read(orgId, method, req),
    queryFn: ({ signal }) => (apps ? readOverApps(api, orgId, method, req, apps, signal) : readQualified(api, orgId, method, req, signal)),
    enabled: !!orgId && (opts.enabled ?? true),
    ...READ,
  });
}

/** The reads that take a `project` (runs, experiments, eval suites, models, inference services), by client method name. */
const PROJECT_READS: ReadonlyMap<string, DescMethod> = new Map(
  MlEarlyAccessService.methods.filter((m) => m.methodKind === "unary" && m.input.fields.some((f) => f.name === "project")).map((m) => [m.localName, m]),
);

/** The apps `method` reads over: `apps` for a read that takes a project and names none itself, else null (the read as it is). */
function appsOfRead(method: string, req: unknown, apps: readonly string[] | null | undefined): readonly string[] | null {
  if (!apps || !PROJECT_READS.has(method)) return null;
  return (req as { project?: string }).project ? null : apps;
}

/** A read as it is; a project read's answer with its colliding names qualified (qualifyNames). */
async function readQualified<M extends MlMethod>(api: MlApi, orgId: string, method: M, req: MlRequest<M>, signal: AbortSignal) {
  const outcome = await api.read(orgId, method, req, { signal });
  const desc = PROJECT_READS.get(method);
  return desc && outcome.kind === "ok" ? { ...outcome, data: qualifyNames(desc.output, outcome.data) } : outcome;
}

/**
 * `method` over `apps`, as ONE answer in its one-app shape (the group
 * console: a set of apps is one app whose objects are the union of its
 * members'). One app is that app's read (`project` set); several are each
 * app's read, their lists concatenated (mergeMlOutcomes).
 */
export async function readOverApps<M extends MlMethod>(api: MlApi, orgId: string, method: M, req: MlRequest<M>, apps: readonly string[], signal?: AbortSignal): Promise<MlOutcome<MlResponse<M>>> {
  const outcomes = await Promise.all(apps.map((project) => api.read(orgId, method, { ...req, project } as MlRequest<M>, { signal })));
  return mergeMlOutcomes(PROJECT_READS.get(method)!, outcomes);
}

/**
 * Several apps' answers to one read as one: their lists concatenated (a
 * scalar the first sets), a name two apps both use shown as `app/name`. No
 * app answering with data is the first refusal (not entitled before no data);
 * no app at all is an empty answer.
 */
export function mergeMlOutcomes<T>(method: DescMethod, outcomes: readonly MlOutcome<T>[]): MlOutcome<T> {
  if (outcomes.length === 1) return outcomes[0]!;
  const ok = outcomes.flatMap((o) => (o.kind === "ok" ? [o.data as Record<string, unknown>] : []));
  if (ok.length === 0 && outcomes.length > 0) return outcomes.find((o) => o.kind === "not-entitled") ?? outcomes[0]!;
  const merged = create(method.output) as unknown as Record<string, unknown>;
  for (const field of method.output.fields) {
    if (field.oneof) continue;
    if (field.fieldKind === "list") merged[field.localName] = newestFirst(field, ok.flatMap((answer) => (answer[field.localName] as unknown[] | undefined) ?? []));
    else merged[field.localName] = ok.map((answer) => answer[field.localName]).find((value) => value !== undefined && value !== "" && value !== 0) ?? merged[field.localName];
  }
  return { kind: "ok", data: qualifyNames(method.output, merged) as T };
}

/** Several apps' items of a list whose items carry `created_at`, newest first, as one app's list comes; any other list as it is. */
function newestFirst(field: DescField, items: unknown[]): unknown[] {
  if (field.fieldKind !== "list" || field.listKind !== "message" || !field.message.fields.some((f) => f.name === "created_at")) return items;
  const at = (item: unknown) => {
    const ts = (item as { createdAt?: { seconds: bigint; nanos: number } }).createdAt;
    return ts ? Number(ts.seconds) * 1000 + ts.nanos / 1e6 : 0;
  };
  return [...items].sort((a, b) => at(b) - at(a));
}

/**
 * `answer` with each listed object whose name two projects both use shown as
 * `project/name` (one app's own objects never collide: they share its
 * project). Its id is unchanged, so every link stays the object's.
 */
export function qualifyNames<T>(desc: DescMessage, answer: T): T {
  const out = { ...(answer as Record<string, unknown>) };
  for (const field of desc.fields) {
    const items = out[field.localName];
    if (field.fieldKind !== "list" || field.listKind !== "message" || !Array.isArray(items)) continue;
    const named = field.message.fields.some((f) => f.name === "name") && field.message.fields.some((f) => f.name === "project");
    if (!named) continue;
    const rows = items as { name: string; project: string }[];
    const owners = new Map<string, Set<string>>();
    for (const row of rows) if (row.project) (owners.get(row.name) ?? owners.set(row.name, new Set()).get(row.name)!).add(row.project);
    if (![...owners.values()].some((projects) => projects.size > 1)) continue;
    out[field.localName] = rows.map((row) => ((owners.get(row.name)?.size ?? 0) > 1 && row.project ? { ...row, name: `${row.project}/${row.name}` } : row));
  }
  return out as T;
}

export function useMlMachines(orgId: string) {
  const api = useLegacyMlApi();
  return useQuery({ queryKey: mlKeys.machines(orgId), queryFn: ({ signal }) => api.getMachines({ orgId }, { signal }), enabled: !!orgId, ...READ });
}

export function useMlStack(orgId: string) {
  const api = useLegacyMlApi();
  return useQuery({ queryKey: mlKeys.stack(orgId), queryFn: ({ signal }) => api.getStack({ orgId }, { signal }), enabled: !!orgId, ...READ });
}

export function useMlFindings(orgId: string) {
  const api = useLegacyMlApi();
  return useQuery({ queryKey: mlKeys.findings(orgId), queryFn: ({ signal }) => api.listFindings({ orgId }, { signal }), enabled: !!orgId, ...READ });
}

const projectReq = (orgId: string, project: string) => (project ? { orgId, project } : { orgId });

export function useMlRuns(orgId: string, project = "") {
  const api = useLegacyMlApi();
  return useQuery({ queryKey: mlKeys.runs(orgId, project), queryFn: ({ signal }) => api.listRuns(projectReq(orgId, project), { signal }), enabled: !!orgId, ...READ });
}

export function useMlModels(orgId: string, project = "") {
  const api = useLegacyMlApi();
  return useQuery({ queryKey: mlKeys.models(orgId, project), queryFn: ({ signal }) => api.listModels(projectReq(orgId, project), { signal }), enabled: !!orgId, ...READ });
}

export function useMlInference(orgId: string, project = "") {
  const api = useLegacyMlApi();
  return useQuery({
    queryKey: mlKeys.inference(orgId, project),
    queryFn: ({ signal }) => api.listInferenceServices(projectReq(orgId, project), { signal }),
    enabled: !!orgId,
    ...READ,
  });
}
