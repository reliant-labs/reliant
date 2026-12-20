// Copyright (c) 2025 Reliant Labs

/**
 * shop's story (shopStory.ts) as the console's ObservabilityApi model: every
 * read the console's observability views make, one module per area. It is
 * the pack's authoring format: the handlers (../handlers/*.ts) encode its
 * answers on the wire, where the console's real client reads them
 * (__tests__/realClient.test.ts holds the two to one answer). Only
 * /forge/demo outside the demo host reads it directly (DemoConsole.tsx).
 *
 * Writes never reach it: the transport's read-only guard refuses them
 * first. A module's write
 * methods therefore only refuse (`demoWriteRefused`).
 */

import { Code, ConnectError } from "@connectrpc/connect";

import type { ObservabilityApi } from "@/services/controlPlane/observability/ObservabilityApiContext";

import { DEMO_PROJECT } from "../handlers/scope";
import { DEMO_ORG, demoNow } from "../shopStory";
import { shopAlerting } from "./alerting";
import { shopDashboards } from "./dashboards";
import { shopDelivery } from "./delivery";
import { shopGraph } from "./graph";
import { shopIssues } from "./issues";
import { shopMetrics } from "./metrics";
import { shopPanels } from "./panels";
import { shopSessions } from "./sessions";
import { shopTelemetry } from "./telemetry";
import { shopWorkloads } from "./workloads";

/** The keys each module answers: together, every ObservabilityApi read, each exactly once. */
export type TelemetryKeys = "searchLogs" | "listTraces" | "getTrace" | "getServiceOverview" | "getFlamegraph" | "getServiceSignals";
export type GraphKeys = "getServiceGraph" | "getServiceGraphCatalog";
export type WorkloadKeys = "listWorkloads" | "getWorkload";
export type PanelKeys = "queryPanel" | "listAttributeValues" | "getObservabilityUsage";
export type DeliveryKeys = "listReleases" | "getDoraMetrics" | "getReleaseSkew";
export type IssueKeys =
  | "listIssues"
  | "getIssue"
  | "listIssueEvents"
  | "updateIssueStatus"
  | "listIssueTimeline"
  | "addIssueComment"
  | "updateIssueComment"
  | "deleteIssueComment"
  | "assignIssue"
  | "linkIssueChat"
  | "listOrgMembers"
  | "getCurrentIssueUser"
  | "getReleaseHealth"
  | "listActivity";
export type AlertingKeys =
  | "listAlerts"
  | "listAlertHistory"
  | "listSilences"
  | "createSilence"
  | "expireSilence"
  | "listReceivers"
  | "createReceiver"
  | "updateReceiver"
  | "deleteReceiver"
  | "testReceiver"
  | "listNotifications"
  | "markNotificationsRead";
export type SessionKeys = "listSessions" | "getSession" | "getSessionTimeline" | "getSessionReplay" | "listFrontendReplay";
export type DashboardKeys =
  | "listDashboards"
  | "listDashboardTemplates"
  | "getDashboard"
  | "saveDashboard"
  | "saveDashboardAsCopy"
  | "listDashboardVersions"
  | "restoreDashboardVersion"
  | "archiveDashboard"
  | "starDashboard"
  | "recordDashboardView"
  | "promoteDashboardToCode"
  | "queryDatabasePanel"
  | "listDashboardDatabases";
export type MetricKeys = "listMetricCatalog" | "getMetric" | "listMetricExemplars";

/** What a write method answers: the demo changes nothing. */
export const demoWriteRefused = async (): Promise<never> => {
  throw new ConnectError("This is a demo. Changes are turned off.", Code.PermissionDenied);
};

/** The model per app, at the pack clock's one `now` (rebuilt only when a test re-pins the clock). */
const shared = new Map<string, { now: number; api: ObservabilityApi }>();

/**
 * shop's observability, as of `now` (the page load), told for `app` (the
 * demo's `shop`; the forge tour's sample tells it for its own name). One per
 * `now` and app: the console, the wire scenario and the browser providers all
 * read the same answers, so they share one model and every cache behind it.
 */
export function createShopApi(now: number = demoNow(), app: string = DEMO_PROJECT): ObservabilityApi {
  let model = shared.get(app);
  if (model?.now !== now) shared.set(app, (model = { now, api: buildShopApi(now, app) }));
  return model.api;
}

function buildShopApi(now: number, app: string): ObservabilityApi {
  return {
    currentOrgId: async () => DEMO_ORG,
    ...shopTelemetry(now),
    ...shopGraph(now),
    ...shopWorkloads(now),
    ...shopPanels(now),
    ...shopDelivery(now),
    ...shopIssues(now, app),
    ...shopAlerting(now),
    ...shopSessions(now),
    ...shopDashboards(now, app),
    ...shopMetrics(now),
    // shop captures no GenAI content: the demo shows the honest "not captured" state.
    getGenAIContent: async () => ({ state: "capture-off" as const, items: [], truncated: false }),
  };
}
