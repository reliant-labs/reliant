// Copyright (c) 2025 Reliant Labs

/**
 * The CONTROL PLANE's view of a forge project's environments.
 *
 * Sibling of topology.ts, and the reason it exists is the one property the
 * forge surface did not have: a HOSTED environment must be readable with no
 * daemon at all. topology.ts is forge's own report, and forge runs on the
 * user's daemon against their checkout — so before this module, a laptop that
 * was asleep blanked a production environment that the control plane was
 * observing the whole time. Here the browser asks control-plane's
 * DeployService directly, over the same transport the managed secret store
 * already uses (services/controlPlane/client.ts).
 *
 * THE DAEMON IS STILL THE SOURCE FOR EVERYTHING LOCAL — what `forge env up`
 * launched, a cluster forge deploys by kube context, forge's own declarations.
 * The two sources are joined in ./environments.ts by the forge project NAME
 * (forge.yaml `name`), which is also what forge sends as the environment's
 * `project` when it ensures one on the control plane.
 *
 * Plain, serialisable shapes rather than the generated messages, for the same
 * reason secretStore.ts converts: the view layer stays testable with object
 * literals, and every field is read EXPLICITLY — a field a newer control plane
 * adds is dropped here rather than spread into the view.
 *
 * ── WHAT THE WEB MUST NEVER CALL ────────────────────────────────────────────
 *
 * The control plane's local-secret pull RPC RETURNS SECRET VALUES. It is for
 * `forge env up`, which injects them into the processes it launches, in
 * memory. The browser has no use for a value and must hold none, so nothing in
 * this app imports that service — pinned by a test that scans the source tree
 * (services/forge/__tests__/noLocalSecretReads.test.ts).
 */

import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { timestampDate, type Timestamp } from "@bufbuild/protobuf/wkt";

import {
  DeployHoldKind,
  DeployObservedState,
  DeploySuspendReason,
  DeployRunState,
  DeployPromotionKind,
  DeployServingPath,
  DeployTier,
  DeployVerdict,
  type DeployCustomDomainStatus,
  type DeployEnvironment,
  type DeployPromotion,
} from "@/gen/controlplane/controlplane/v1/deploy_pb";
import {
  DeployService,
  RetainedResourceKind,
  type DeploymentStatus,
  type GetDeploymentStatusResponse,
} from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { orgRequest } from "@/lib/orgScope";
import { getControlPlaneClient } from "@/services/controlPlane/client";
import { CONTROL_PLANE_API_URL } from "@/services/controlPlane/config";

import { domainStateOf } from "./domains";
import { environmentKindOf } from "./environmentKind";
import { hostedVerdictOf, type ForgeHostedWorkload, type HostedDomain, type HostedVerdict } from "./topology";

// ── Domain types ────────────────────────────────────────────────────────────

/**
 * What the control plane says an environment IS.
 *
 *   persistent  the platform runs its workloads (Reliant cloud).
 *   preview     the same, with an expiry (one per pull request).
 *   self_managed  the workloads run on the customer's own cluster, which forge
 *               applies to; the control plane records its promotions (its
 *               release ledger) but runs nothing. control-plane's own prod.
 *   local       the workloads run on a developer machine via `forge env up`;
 *               the control plane is its SECRET STORE only, and never deploys,
 *               promotes or rolls it back. Immutable once created.
 *   unknown     a kind this build does not recognise. Never folded into
 *               `persistent` — that would offer cloud language (deployments,
 *               promotions) for an environment that may have neither.
 */
export type CloudEnvKind = "persistent" | "preview" | "self_managed" | "local" | "unknown";

export interface CloudEnv {
  id: string;
  name: string;
  /** The forge project (forge.yaml `name`). Empty for an env ensured before projects existed. */
  project: string;
  kind: CloudEnvKind;
  createdAt?: string;
  /** Its current deploy was accepted and waits for billing (DeployEnvironment.holds). */
  waitingOnBilling?: {
    /** The control plane's answer: the caller may turn billing on. */
    callerCanResolve: boolean;
  };
  /**
   * A claimed app whose organization has no billing: when its servers and
   * databases pause, or that they are paused (DeployEnvironment.claimed_pause).
   */
  claimedPause?: {
    /** The date the owner was told. It can be past while nothing is paused yet. */
    pauseAt: string;
    /** Set while it is paused. */
    pausedAt?: string;
  };
}

/** One artifact a promotion froze. Digest for an image; empty for a source pin. */
export interface CloudArtifact {
  name: string;
  digest: string;
}

export interface CloudPromotion {
  id: string;
  releaseVersion: string;
  kind: "promote" | "rollback" | "unknown";
  /** The env this release came FROM, or empty on a first deploy. */
  fromEnvironmentId: string;
  promotedByUserId: string;
  /** Automation ("ci", "preview-bot") when no human pressed the button. */
  promotedByActor: string;
  note: string;
  createdAt?: string;
  artifacts: CloudArtifact[];
}

export interface CloudEnvStatus {
  /** Worst of the deployments' verdicts. An environment with none is `unknown`. */
  verdict: HostedVerdict;
  /** One row per live deployment, in forge's hosted-workload shape so one renderer serves both. */
  workloads: ForgeHostedWorkload[];
  /** The release bound now: the newest promotion in the append-only ledger. Null before the first deploy. */
  currentPromotion: CloudPromotion | null;
  /** When the reconcile worker last refreshed the newest observation, if ever. */
  observedAt?: string;
}

// ── Availability ────────────────────────────────────────────────────────────

/**
 * Whether the control plane can answer for this project's environments.
 *
 * Five answers, because they call for different sentences — and because four
 * of them are NOT errors. A user who runs Reliant without a control plane, or
 * whose role in the organization may not read deploy state, simply sees no
 * cloud environments; painting that red would put an error banner in front of
 * every local-only forge project.
 *
 * There is no "deploy is not enabled for your organization" answer: the
 * control plane no longer gates the deploy product per organization, so every
 * org may deploy and a FailedPrecondition from a READ is not an entitlement
 * signal. It lands in `unreachable` with the server's own message as detail.
 *
 *   available         the control plane answered.
 *   no-control-plane  this build has none (no CONTROL_PLANE_API_URL).
 *   no-access         PermissionDenied: the caller's role in the organization
 *                     may not read deploy state (deploy reads need org admin).
 *   not-configured    Unimplemented: this control plane does not serve the
 *                     deploy domain (a deployment without its database).
 *   unreachable       anything else. The only genuinely bad state.
 */
export type CloudAvailability =
  | "available"
  | "no-control-plane"
  | "no-access"
  | "not-configured"
  | "unreachable";

export function cloudAvailabilityFromError(err: unknown): CloudAvailability {
  if (!CONTROL_PLANE_API_URL) return "no-control-plane";
  if (err instanceof ConnectError) {
    if (err.code === Code.PermissionDenied) return "no-access";
    if (err.code === Code.Unimplemented) return "not-configured";
  }
  return "unreachable";
}

/**
 * The control plane's own explanation, for display beside an unavailable
 * state. DeployService carries no secret material in any direction, so its
 * messages are safe to show — unlike SecretStoreService's, which the secrets
 * hooks never surface.
 */
export function cloudErrorDetail(err: unknown): string {
  if (err instanceof ConnectError) return err.rawMessage || err.message;
  if (err instanceof Error) return err.message;
  return "";
}

export function hasCloudControlPlane(): boolean {
  return !!CONTROL_PLANE_API_URL;
}

// ── Conversion ──────────────────────────────────────────────────────────────

function toISO(ts: Timestamp | undefined): string | undefined {
  if (!ts) return undefined;
  try {
    const date = timestampDate(ts);
    // A zero timestamp converts to the epoch, and "1 Jan 1970" rendered as
    // a promotion time looks like real data. Nothing is better than that.
    if (!Number.isFinite(date.getTime()) || date.getTime() <= 0) return undefined;
    return date.toISOString();
  } catch {
    return undefined;
  }
}

export function toCloudEnv(msg: DeployEnvironment): CloudEnv {
  const pauseAt = toISO(msg.claimedPause?.pauseAt);
  const pausedAt = toISO(msg.claimedPause?.pausedAt);
  const billing = (msg.holds ?? []).filter((hold) => hold.kind === DeployHoldKind.BILLING);
  return {
    id: msg.id,
    name: msg.name,
    project: msg.project ?? "",
    kind: environmentKindOf(msg),
    createdAt: toISO(msg.createdAt),
    ...(billing.length > 0 ? { waitingOnBilling: { callerCanResolve: billing.some((hold) => hold.callerCanResolve) } } : {}),
    ...(pauseAt ? { claimedPause: { pauseAt, ...(pausedAt ? { pausedAt } : {}) } } : {}),
  };
}

/** DEPLOY_VERDICT_CONVERGED → "converged", through topology's one vocabulary. */
function verdictOf(verdict: DeployVerdict): HostedVerdict {
  return hostedVerdictOf(DeployVerdict[verdict]);
}

function observedStateOf(state: DeployObservedState | undefined): string {
  if (state === undefined || state === DeployObservedState.UNSPECIFIED) return "unknown";
  return (DeployObservedState[state] ?? "unknown").toLowerCase();
}

export function suspendReasonOf(reason: DeploySuspendReason | undefined): string {
  if (reason === DeploySuspendReason.OWNER) return "owner";
  if (reason === DeploySuspendReason.NO_COMPUTE_PLAN) return "no_compute_plan";
  if (reason === DeploySuspendReason.BILLING_LAPSED) return "billing_lapsed";
  if (reason === DeploySuspendReason.CLAIMABLE_EXPIRED) return "claimable_expired";
  if (reason === DeploySuspendReason.ORG_SUSPENDED) return "org_suspended";
  // Scale-to-zero: the platform holds it at zero because nothing used it. Still
  // observed SUSPENDED, so a client that predates the reason reads a stop.
  if (reason === DeploySuspendReason.SLEEPING) return "sleeping";
  return "unspecified";
}

function tierOf(tier: DeployTier): string {
  if (tier === DeployTier.UNSPECIFIED) return "";
  return (DeployTier[tier] ?? "").toLowerCase();
}

export function toCloudPromotion(msg: DeployPromotion): CloudPromotion {
  const resolved = msg.resolvedArtifacts ?? {};
  return {
    id: msg.id,
    releaseVersion: msg.releaseVersion,
    // There is no rollback kind any more (roll forward only): the control
    // plane reads historical rollback rows as promotes of that release.
    kind: msg.kind === DeployPromotionKind.PROMOTE ? "promote" : "unknown",
    fromEnvironmentId: msg.fromEnvironmentId,
    promotedByUserId: msg.promotedByUserId,
    promotedByActor: msg.promotedByActor,
    note: msg.note,
    createdAt: toISO(msg.createdAt),
    artifacts: Object.keys(resolved)
      .sort()
      .map((name) => ({ name, digest: resolved[name] ?? "" })),
  };
}

/**
 * One deployment, in forge's hosted-workload shape — the same shape forge's
 * own reports use, so a workload's verdict, drift and URL read identically
 * whichever source produced them. The workload page reads its run state, URL,
 * last error and drift from here.
 */
function toWorkload(msg: DeploymentStatus): ForgeHostedWorkload {
  const deployment = msg.deployment;
  const observed = deployment?.observed;
  return {
    name: deployment?.name ?? "",
    tier: tierOf(deployment?.tier ?? DeployTier.UNSPECIFIED),
    url: observed?.url ?? "",
    verdict: verdictOf(msg.verdict),
    verdict_reason: msg.verdictReason,
    observed_state: observedStateOf(observed?.state),
    observed_digest: observed?.imageDigest ?? "",
    desired_digest: msg.desiredDigest,
    drifted: msg.drifted === true,
    last_error: observed?.lastError ?? "",
    suspend_reason: suspendReasonOf(observed?.suspendReason),
    deployment_id: deployment?.id ?? "",
    declared_run_state: runStateOf(deployment?.runState),
    domains: (observed?.domains ?? []).map(toHostedDomain),
  };
}

function toHostedDomain(msg: DeployCustomDomainStatus): HostedDomain {
  return { hostname: msg.domain, state: domainStateOf(msg.state), serving_path: servingPathOf(msg.servingPath) };
}

function servingPathOf(path: DeployServingPath): string {
  if (path === DeployServingPath.EDGE) return "edge";
  if (path === DeployServingPath.INGRESS) return "ingress";
  if (path === DeployServingPath.ELSEWHERE) return "elsewhere";
  return "unknown";
}

function runStateOf(state: DeployRunState | undefined): "running" | "suspended" | "unspecified" {
  if (state === DeployRunState.RUNNING) return "running";
  if (state === DeployRunState.SUSPENDED) return "suspended";
  return "unspecified";
}

export function toCloudEnvStatus(msg: GetDeploymentStatusResponse): CloudEnvStatus {
  const observedTimes = (msg.deployments ?? [])
    .map((d) => toISO(d.observedAt))
    .filter((t): t is string => !!t)
    .sort();
  return {
    verdict: verdictOf(msg.environmentVerdict),
    workloads: (msg.deployments ?? []).map(toWorkload),
    currentPromotion: msg.currentPromotion ? toCloudPromotion(msg.currentPromotion) : null,
    observedAt: observedTimes[observedTimes.length - 1],
  };
}

// ── RPCs ────────────────────────────────────────────────────────────────────
//
// The reads take the org they are read in (`orgId`, null for none) and name it
// in the request, so a cached answer is always the org its key says
// (lib/orgScope). The writes act in the active org (api/orgInterceptor).

function client(transport: Transport) {
  return getControlPlaneClient(DeployService, transport);
}

/**
 * Every environment the control plane holds for ONE forge project.
 *
 * The server filters by `project`, and the result is filtered AGAIN here, on
 * purpose. A control plane older than the project dimension ignores the
 * unknown request field and answers with the whole organization's
 * environments — which rendered under this project would put another
 * project's prod on this screen with this project's Promote button beside it.
 * Filtering on the response field makes that impossible: an old server's rows
 * carry no project, so they match nothing.
 */
export async function listProjectEnvironments(transport: Transport, project: string, orgId: string | null): Promise<CloudEnv[]> {
  const res = await client(transport).listEnvironments(orgRequest({ project }, orgId));
  return (res.environments ?? [])
    .map(toCloudEnv)
    .filter((env) => env.id !== "" && env.name !== "" && env.project === project)
    .sort((a, b) => a.name.localeCompare(b.name));
}

/**
 * Every environment the org holds, across all its forge projects — the Apps
 * list's one read. An environment with no project predates the project
 * dimension and names no app, so it is dropped here.
 */
export async function listOrgEnvironments(transport: Transport, orgId: string | null): Promise<CloudEnv[]> {
  const res = await client(transport).listEnvironments(orgRequest({}, orgId));
  return (res.environments ?? [])
    .map(toCloudEnv)
    .filter((env) => env.id !== "" && env.name !== "" && env.project !== "");
}

/** The control plane's observation of one environment — a database read, no cluster hop. */
export async function getEnvironmentStatus(transport: Transport, environmentId: string, orgId: string | null): Promise<CloudEnvStatus> {
  return toCloudEnvStatus(await client(transport).getStatus(orgRequest({ environmentId }, orgId)));
}

/** The environment's promotion ledger, newest first. */
export async function listEnvironmentPromotions(
  transport: Transport,
  environmentId: string,
  orgId: string | null,
  limit = 25
): Promise<CloudPromotion[]> {
  const res = await client(transport).listPromotions(orgRequest({ environmentId, limit }, orgId));
  return (res.promotions ?? []).map(toCloudPromotion);
}

// ── Run state and teardown ──────────────────────────────────────────────────

export type RunStateRequest = "running" | "suspended";

function runStateEnum(state: RunStateRequest): DeployRunState {
  return state === "running" ? DeployRunState.RUNNING : DeployRunState.SUSPENDED;
}

/**
 * Stop or start EVERY deployment of an environment. Resume is refused by the
 * server (FailedPrecondition, billing reason in the message) when any
 * deployment is not entitled — nothing is written then. The caller shows
 * `cloudErrorDetail(err)` verbatim.
 */
export async function setEnvironmentRunState(transport: Transport, environmentId: string, state: RunStateRequest): Promise<void> {
  await client(transport).setEnvironmentRunState({ environmentId, runState: runStateEnum(state) });
}

/** What DeployService.WakeEnvironment recorded. */
export interface WakeOutcome {
  /** False when nothing in the environment was asleep or waking: the call changed nothing. */
  sleeping: boolean;
  /** Workloads this call moved from asleep to waking. */
  woken: number;
  /** Workloads already waking (a visitor's request, a deploy or another wake got there first). */
  alreadyWaking: number;
  /** The environment's databases and key-value stores were asleep too: about a minute, not seconds. */
  data: boolean;
}

/**
 * Wake every workload of an environment the platform put to sleep for
 * inactivity. It only undoes sleep: an owner's stop, a billing hold or an
 * expired unclaimed deploy is refused (FailedPrecondition, the hold named in
 * the message) and nothing is written. It returns once the wake is recorded;
 * GetStatus shows the workloads coming up.
 */
export async function wakeEnvironment(transport: Transport, environmentId: string): Promise<WakeOutcome> {
  const res = await client(transport).wakeEnvironment({ environmentId });
  return { sleeping: res.sleeping, woken: res.woken, alreadyWaking: res.alreadyWaking, data: res.data };
}

/**
 * Stop or start ONE hosted workload's deployment: its RUN STATE (running or
 * suspended), which DeployService.Scale carries. Not a replica count — forge's
 * tiers carry none, and replicas are declared in KCL.
 */
export async function setWorkloadRunState(transport: Transport, deploymentId: string, state: RunStateRequest): Promise<void> {
  await client(transport).scale({ deploymentId, runState: runStateEnum(state) });
}

/** What the control plane echoes for a restart: the environment it happened IN, so no caller can misread where. */
export interface RestartedWorkload {
  environmentId: string;
  environmentName: string;
  workload: string;
  /** When the rolling restart was requested; the pods follow within the tier controller's reconcile. */
  requestedAt: string | null;
}

/**
 * A rolling restart of one workload in one HOSTED environment.
 * The release and declared spec do not change; the control plane audits it.
 * A self-managed or local environment answers FailedPrecondition.
 */
export async function restartWorkload(transport: Transport, environmentId: string, workload: string): Promise<RestartedWorkload> {
  const res = await client(transport).restartWorkload({ environmentId, workload });
  return {
    environmentId: res.environmentId,
    environmentName: res.environmentName,
    workload: res.workload,
    requestedAt: res.requestedAt ? timestampDate(res.requestedAt).toISOString() : null,
  };
}

export interface DeleteEnvironmentOptions {
  /**
   * Retain the managed databases instead of deleting them. They keep running
   * and billing as storage, and are listed by listRetainedDatabases until
   * purged. A later deploy creates a NEW environment and does not reattach
   * them.
   */
  keepData?: boolean;
}

/**
 * Tear the environment down. `force` removes its deployments with it, and
 * (keepData unset, the control plane's default) its managed databases' data
 * too, irreversibly: the caller's confirm must say so.
 *
 * Refused (FailedPrecondition) while a custom domain is bound to it, force or
 * not: see isDomainBoundRefusal.
 */
export async function deleteEnvironment(transport: Transport, environmentId: string, options: DeleteEnvironmentOptions = {}): Promise<void> {
  // keep_data is sent only to ASK for it. Unset and false are the same
  // request (delete the data), which is also what a server that does not know
  // the field does with it. A server that drops a keep=true is caught after
  // the fact: the caller confirms the databases were kept through
  // listRetainedDatabases (Overview/keptDataChecks.ts), never trusts it.
  await client(transport).deleteEnvironment({ environmentId, force: true, ...(options.keepData ? { keepData: true } : {}) });
}

/** True when the control plane does not serve the rpc at all (an older release, or a deployment without it). */
export function isUnimplemented(err: unknown): boolean {
  return err instanceof ConnectError && err.code === Code.Unimplemented;
}

/**
 * Why the kept-databases list could not be read, as a class the UI words:
 *
 *   unsupported  the control plane does not serve the rpc (Unimplemented)
 *   no-access    the caller may not read it (PermissionDenied, Unauthenticated)
 *   unavailable  anything else: transient, or unknown; worth asking again
 *
 * ANY of them means the UI cannot list (so cannot confirm or purge) a kept
 * database, so none of them may offer Keep data or let a check stay pending.
 */
export type RetainedReadFailure = "unsupported" | "no-access" | "unavailable";

export function retainedReadFailureOf(err: unknown): RetainedReadFailure {
  if (err instanceof ConnectError) {
    if (err.code === Code.Unimplemented) return "unsupported";
    if (err.code === Code.PermissionDenied || err.code === Code.Unauthenticated) return "no-access";
  }
  return "unavailable";
}

/**
 * True when DeleteEnvironment refused because a custom domain still points at
 * the environment. The control plane says so in its message (deploy
 * handlers' errors.go, ErrEnvironmentDomainBound) and carries no reason code
 * for it, so the message is what is matched; the remedy is to unbind first.
 */
export function isDomainBoundRefusal(err: unknown): boolean {
  if (!(err instanceof ConnectError) || err.code !== Code.FailedPrecondition) return false;
  return /still the target of (a )?custom domain/i.test(err.rawMessage || err.message);
}

// ── Retained databases ──────────────────────────────────────────────────────

/**
 * A managed database whose environment was deleted with keep data. Its data
 * still exists and still bills as storage until it is purged.
 */
export interface RetainedDatabase {
  id: string;
  environmentId: string;
  environmentName: string;
  /** The forge project (app) it belonged to. */
  project: string;
  databaseName: string;
  /** Provisioned storage across all instances, in GiB. */
  storageGib: number;
  retainedAt?: string;
  /**
   * What was kept: a managed database, or a durable managed key-value store
   * (its volume and credential; `databaseName` is then the store's name). A
   * server that predates key-value stores does not say, and keeps databases
   * only. Absent reads as a database.
   */
  kind?: "database" | "key_value_store";
}

/** Every retained database of the org (`orgId`, null for none), across its apps. */
export async function listRetainedDatabases(transport: Transport, orgId: string | null): Promise<RetainedDatabase[]> {
  const res = await client(transport).listRetainedDatabases(orgRequest({}, orgId));
  return (res.retainedDatabases ?? [])
    .filter((row) => row.id !== "")
    .map((row) => ({
      id: row.id,
      environmentId: row.environmentId,
      environmentName: row.environmentName,
      project: row.project,
      databaseName: row.databaseName,
      storageGib: Number(row.storageGib),
      retainedAt: toISO(row.retainedAt),
      kind: row.resourceKind === RetainedResourceKind.KEY_VALUE_STORE ? ("key_value_store" as const) : ("database" as const),
    }));
}

/**
 * Destroy one retained database's cluster and volumes. IRREVERSIBLE. The
 * control plane records the request and its converger performs it; the row
 * stays listed until the volumes are actually gone.
 */
export async function purgeRetainedDatabase(transport: Transport, id: string): Promise<void> {
  await client(transport).deleteRetainedDatabase({ id });
}

/** True when the control plane refused for a reason the user can act on (billing, permission). */
export function isRefusal(err: unknown): boolean {
  return err instanceof ConnectError && (err.code === Code.FailedPrecondition || err.code === Code.PermissionDenied);
}
