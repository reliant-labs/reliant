import { create, toJsonString } from "@bufbuild/protobuf";
import { fetch as expoFetch } from "expo/fetch";
import { AlertingService } from "../gen-controlplane/services/alerting/v1/alerting_pb";
import { CLOUD_ISSUER } from "./auth/cloud";
import { getIdentityEpoch, getSessionToken } from "./auth/session-token";
import { emitAuthExpired } from "./events";

/** A fixed-origin, person-session Connect JSON read, including body consumption. */
type Read =
  | "controlplane.v1.OrganizationService/ListMyOrganizations"
  | "controlplane.v1.DaemonService/ListDaemons"
  | { alertsForOrg: string }
  | { issuesForOrg: string }
  | { promotionsForOrg: string }
  | { appsForOrg: string }
  | { environmentsForApp: { orgId: string; project: string } }
  | { vulnerabilitySummary: EnvironmentScope }
  | { recentTestRuns: EnvironmentScope };

export type EnvironmentScope = { orgId: string; project: string; environmentId: string };

export class ControlPlaneReadError extends Error {
  constructor(
    readonly kind:
      | "denied"
      | "unauthenticated"
      | "session-changed"
      | "not-configured"
      /** The organization has no observability store yet: nothing is broken. */
      | "not-set-up"
      | "unavailable",
  ) {
    super(kind === "session-changed" ? "Session changed" : kind);
  }
}

export async function controlPlaneRead(read: Read, signal: AbortSignal): Promise<unknown> {
  let method: string;
  let requestBody = "{}";
  if (
    read === "controlplane.v1.OrganizationService/ListMyOrganizations" ||
    read === "controlplane.v1.DaemonService/ListDaemons"
  ) {
    method = read;
  } else if (
    typeof read === "object" &&
    read !== null &&
    "alertsForOrg" in read &&
    typeof read.alertsForOrg === "string" &&
    read.alertsForOrg.trim()
  ) {
    const rpc = AlertingService.method.listAlerts;
    method = `${rpc.parent.typeName}/${rpc.name}`;
    requestBody = toJsonString(rpc.input, create(rpc.input, { orgId: read.alertsForOrg }));
  } else if (
    typeof read === "object" &&
    read !== null &&
    "issuesForOrg" in read &&
    typeof read.issuesForOrg === "string" &&
    read.issuesForOrg.trim()
  ) {
    method = "controlplane.v1.IssuesService/ListIssues";
    requestBody = JSON.stringify({
      scope: { orgId: read.issuesForOrg, timeRange: { relative: { last: "86400s" } } },
      sort: "ISSUE_SORT_LAST_SEEN_DESC",
      pageSize: 50,
    });
  } else if (
    typeof read === "object" &&
    read !== null &&
    "promotionsForOrg" in read &&
    typeof read.promotionsForOrg === "string" &&
    read.promotionsForOrg.trim()
  ) {
    method = "controlplane.v1.DeliveryInsightsService/ListReleases";
    requestBody = JSON.stringify({
      scope: { orgId: read.promotionsForOrg, timeRange: { relative: { last: "2592000s" } } },
      limit: 50,
    });
  } else if (
    typeof read === "object" &&
    read !== null &&
    "appsForOrg" in read &&
    typeof read.appsForOrg === "string" &&
    read.appsForOrg.trim()
  ) {
    method = "controlplane.v1.DeployService/ListApps";
    requestBody = JSON.stringify({ orgId: read.appsForOrg, includeScheduledForDeletion: false });
  } else if (
    typeof read === "object" &&
    read !== null &&
    "environmentsForApp" in read &&
    read.environmentsForApp &&
    typeof read.environmentsForApp.orgId === "string" &&
    read.environmentsForApp.orgId.trim() &&
    typeof read.environmentsForApp.project === "string" &&
    read.environmentsForApp.project.trim()
  ) {
    method = "controlplane.v1.DeployService/ListEnvironments";
    const { orgId, project } = read.environmentsForApp;
    requestBody = JSON.stringify({ orgId, project });
  } else if (
    typeof read === "object" &&
    read !== null &&
    ("vulnerabilitySummary" in read || "recentTestRuns" in read)
  ) {
    const scope = "vulnerabilitySummary" in read ? read.vulnerabilitySummary : read.recentTestRuns;
    if (
      !scope ||
      typeof scope.orgId !== "string" ||
      !scope.orgId.trim() ||
      typeof scope.project !== "string" ||
      !scope.project.trim() ||
      typeof scope.environmentId !== "string" ||
      !scope.environmentId.trim()
    )
      throw new Error("Invalid control-plane read");
    method =
      "vulnerabilitySummary" in read
        ? "controlplane.v1.VulnerabilityService/GetVulnerabilitySummary"
        : "controlplane.v1.TestsService/ListTestRuns";
    const { orgId, project, environmentId } = scope;
    requestBody = JSON.stringify(
      "vulnerabilitySummary" in read
        ? { orgId, project, environmentId }
        : { orgId, project, environmentId, pageSize: 50 },
    );
  } else {
    throw new Error("Invalid control-plane read");
  }
  const token = getSessionToken();
  const epoch = getIdentityEpoch();
  if (!token) throw new ControlPlaneReadError("unauthenticated");
  const controller = new AbortController();
  let interrupt!: () => void;
  const stopped = new Promise<never>((_, reject) => {
    interrupt = () => {
      controller.abort();
      reject(new Error("Control-plane lookup interrupted"));
    };
  });
  signal.addEventListener("abort", interrupt);
  const timer = setTimeout(interrupt, 10_000);
  try {
    if (signal.aborted) throw new Error("Control-plane lookup interrupted");
    return await Promise.race([
      stopped,
      (async () => {
        const response = await expoFetch(`${CLOUD_ISSUER}/${method}`, {
          method: "POST",
          headers: {
            "Content-Type": "application/json",
            "Connect-Protocol-Version": "1",
            Authorization: `Bearer ${token}`,
          },
          body: requestBody,
          credentials: "omit",
          redirect: "error",
          signal: controller.signal,
        });
        if (
          response.status === 401 &&
          !controller.signal.aborted &&
          epoch === getIdentityEpoch() &&
          token === getSessionToken()
        )
          emitAuthExpired();
        if (controller.signal.aborted || epoch !== getIdentityEpoch())
          throw new ControlPlaneReadError("session-changed");
        if (!response.ok || response.redirected) {
          if (response.status === 403) throw new ControlPlaneReadError("denied");
          if (response.status === 401) throw new ControlPlaneReadError("unauthenticated");
          let code: unknown;
          try {
            const errorBody: unknown = await response.json();
            if (errorBody && typeof errorBody === "object" && !Array.isArray(errorBody))
              code = (errorBody as Record<string, unknown>).code;
          } catch {
            /* Non-JSON error responses are unavailable. */
          }
          if (controller.signal.aborted || epoch !== getIdentityEpoch())
            throw new ControlPlaneReadError("session-changed");
          if (code === "permission_denied") throw new ControlPlaneReadError("denied");
          // The same rule as the web console: its store comes with the first deploy.
          if (code === "failed_precondition" && typeof read === "object" && "issuesForOrg" in read)
            throw new ControlPlaneReadError("not-set-up");
          if (
            (response.status === 503 || code === "unavailable") &&
            response.headers?.get("x-forge-error-reason") === "observability_not_configured"
          )
            throw new ControlPlaneReadError("not-configured");
          throw new ControlPlaneReadError("unavailable");
        }
        const body: unknown = await response.json();
        if (controller.signal.aborted || epoch !== getIdentityEpoch())
          throw new ControlPlaneReadError("session-changed");
        return body;
      })(),
    ]);
  } catch (error) {
    if (epoch !== getIdentityEpoch()) throw new ControlPlaneReadError("session-changed");
    throw error;
  } finally {
    clearTimeout(timer);
    signal.removeEventListener("abort", interrupt);
  }
}

/** No org_id: the control plane returns the person's machines across all orgs. */
export async function listMachineOrganizations(
  signal: AbortSignal,
): Promise<ReadonlyMap<string, string>> {
  const body = await controlPlaneRead("controlplane.v1.DaemonService/ListDaemons", signal);
  if (!body || typeof body !== "object" || Array.isArray(body)) throw new Error("Invalid machines");
  const rows = (body as Record<string, unknown>).daemons ?? [];
  if (!Array.isArray(rows)) throw new Error("Invalid machines");
  const map = new Map<string, string>();
  for (const row of rows) {
    if (
      !row ||
      typeof row !== "object" ||
      Array.isArray(row) ||
      typeof row.id !== "string" ||
      !row.id ||
      (row.orgId !== undefined && typeof row.orgId !== "string")
    )
      throw new Error("Invalid machine");
    map.set(row.id, row.orgId ?? "");
  }
  return map;
}
