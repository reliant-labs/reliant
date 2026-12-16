// Copyright (c) 2026 Reliant Labs

/**
 * The group world's observability story (fixtures/shop/groupWorld.ts): per-app
 * tweaks (multiApp.ts groupTweak, registered when this module loads) and
 * overlays for reads the multi-app scenario does not route (`overlays`).
 * Both worlds load it: one app (shop, all its services) and the split group.
 *
 *   rpc ids     a method's id is its proto name (`orders.v1.OrdersService/
 *               CreateOrder`), the same in every app that serves it, so it is
 *               no id the pack prefixes per app: the members' catalogs and
 *               graphs name one method alike, as the server's do.
 *   graph       in the split world each app's service graph and RPC catalog
 *               are its own processes' (multiApp.ts SPLIT_KEEP): shop's
 *               frontend and api with the database, payments and the broker
 *               they call; billing's inventory and its database; search's
 *               worker and the broker it consumes. A call between two apps'
 *               processes is in neither (the graph is drawn per environment).
 *   env ids     every log record and span carries its app's environment
 *               id (`reliant.env.id`), as the server stamps it at ingest.
 *   telemetry   split, an app's logs, traces (by the service each started
 *               in), browser sessions (by frontend), AI sessions (the api's)
 *               and service signals are its own services' too.
 *   runbooks    each app's hosted runbook pages (RUNBOOKS): unsplit, every
 *               app has every page; split, each has the pages of its own
 *               services, and shop and billing each a `dependencies/postgres`
 *               (the set shows both qualified).
 */

import { timestampFromMs } from "@bufbuild/protobuf/wkt";
import type { DescMethod, Message } from "@bufbuild/protobuf";

import {
  GraphNodeKind,
  ObservabilityService,
  type GetServiceGraphCatalogResponse,
  type GetServiceGraphResponse,
  type GetServiceSignalsResponse,
  type GetTraceResponse,
  type ListAISessionsResponse,
  type ListTracesResponse,
  type SearchLogsResponse,
} from "@/gen/controlplane/services/observability/v1/observability_pb";
import { RumService, type ListSessionsResponse } from "@/gen/controlplane/services/rum/v1/rum_pb";
import { RunbookAuthorKind, RunbookKind, RunbooksService, RunbookStore, RunbookTrust } from "@/gen/controlplane/services/runbooks/v1/runbooks_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";
import { GROUP_APPS, groupTweak, SPLIT_KEEP, type GroupApp } from "../multiApp";
import { AI_SERVICE } from "../model/aiAssistant";
import { demoNow, MINUTE } from "../shopStory";

const HOUR = 60 * MINUTE;
const DAY = 24 * HOUR;

const unprefixed = (app: GroupApp, id: string) => (id.startsWith(app.prefix) ? id.slice(app.prefix.length) : id);

/** The process (and frontend) nodes an app of the split world draws as its own. */
const PROCESS_KINDS = new Set([GraphNodeKind.PROCESS, GraphNodeKind.FRONTEND]);

function ownGraph(app: GroupApp, answer: Message, _method: DescMethod, world: { split: boolean }): Message {
  const graph = answer as GetServiceGraphResponse;
  for (const node of graph.nodes) node.rpcId = unprefixed(app, node.rpcId);
  for (const edge of graph.edges) edge.rpcId = unprefixed(app, edge.rpcId);
  const keep = world.split ? SPLIT_KEEP[app.app] : undefined;
  if (!keep) return answer;
  const byId = new Map(graph.nodes.map((node) => [node.id, node]));
  const processOf = (id: string): (typeof graph.nodes)[number] | undefined => {
    const node = byId.get(id);
    return node && !PROCESS_KINDS.has(node.kind) && node.parentNodeId ? processOf(node.parentNodeId) : node;
  };
  // A process is the app's when it keeps the name; a peer (database, broker, external) is whoever calls it.
  const allowed = (id: string) => {
    const node = processOf(id);
    return !!node && (!PROCESS_KINDS.has(node.kind) || keep(node.label));
  };
  graph.edges = graph.edges.filter((edge) => allowed(edge.sourceNodeId) && allowed(edge.destinationNodeId));
  const touched = new Set(graph.edges.flatMap((edge) => [edge.sourceNodeId, edge.destinationNodeId]));
  graph.nodes = graph.nodes.filter((node) => {
    const process = processOf(node.id);
    return process && PROCESS_KINDS.has(process.kind) ? keep(process.label) : touched.has(node.id);
  });
  return answer;
}

function ownCatalog(app: GroupApp, answer: Message, _method: DescMethod, world: { split: boolean }): Message {
  const catalog = answer as GetServiceGraphCatalogResponse;
  for (const method of catalog.methods) method.rpcId = unprefixed(app, method.rpcId);
  const keep = world.split ? SPLIT_KEEP[app.app] : undefined;
  if (keep) catalog.methods = catalog.methods.filter((method) => [...method.processNodeIds, ...method.servesProcessIds].some((id) => keep(unprefixed(app, id))));
  return answer;
}

groupTweak(ObservabilityService, "GetServiceGraph", ownGraph);
groupTweak(ObservabilityService, "GetServiceGraphCatalog", ownCatalog);

/** In the split world, an app's logs, traces and signals are its own services' (a trace by the service it started in). */
function ownTelemetry<T extends Message>(cut: (answer: T, keep: (name: string) => boolean) => void) {
  return (app: GroupApp, answer: Message, _method: DescMethod, world: { split: boolean }): Message => {
    const keep = world.split ? SPLIT_KEEP[app.app] : undefined;
    if (keep) cut(answer as T, keep);
    return answer;
  };
}
/**
 * Each record and span with the app's environment id, as the server stamps
 * them at ingest (`reliant.env.id`; a log's env_id): the shop model names an
 * environment only by its `deployment.environment.name`.
 */
const envIdOf = (app: GroupApp, resource: Record<string, string>) => {
  const name = resource["deployment.environment.name"];
  return name ? `${app.prefix}env-${name}` : "";
};
groupTweak(ObservabilityService, "SearchLogs", (app, answer) => {
  for (const log of (answer as SearchLogsResponse).logs) {
    log.envId ||= envIdOf(app, log.resourceAttributes);
    if (log.envId) log.resourceAttributes["reliant.env.id"] ??= log.envId;
  }
  return answer;
});
groupTweak(ObservabilityService, "GetTrace", (app, answer, _method, world) => {
  const trace = answer as GetTraceResponse;
  for (const span of trace.spans) {
    const id = envIdOf(app, span.resourceAttributes);
    if (id) span.resourceAttributes["reliant.env.id"] ??= id;
  }
  // Split, a request crossing apps is one trace: each app holds its own services' spans of it.
  const keep = world.split ? SPLIT_KEEP[app.app] : undefined;
  if (keep) trace.spans = trace.spans.filter((span) => keep(span.service));
  return answer;
});
groupTweak(ObservabilityService, "SearchLogs", ownTelemetry<SearchLogsResponse>((res, keep) => (res.logs = res.logs.filter((log) => keep(log.service)))));
groupTweak(ObservabilityService, "ListTraces", ownTelemetry<ListTracesResponse>((res, keep) => (res.traces = res.traces.filter((trace) => !trace.rootService || keep(trace.rootService)))));
// The AI feature is shop's api's (model/aiAssistant.ts AI_SERVICE): split, the apps without it have no AI sessions.
groupTweak(ObservabilityService, "ListAISessions", ownTelemetry<ListAISessionsResponse>((res, keep) => {
  if (!keep(AI_SERVICE)) res.sessions = [];
}));
groupTweak(RumService, "ListSessions", ownTelemetry<ListSessionsResponse>((res, keep) => (res.sessions = res.sessions.filter((session) => keep(session.service)))));
groupTweak(ObservabilityService, "GetServiceSignals", ownTelemetry<GetServiceSignalsResponse>((res, keep) => (res.services = res.services.filter((service) => keep(service.service)))));

// ── Runbooks ────────────────────────────────────────────────────────────────

interface RunbookSeed {
  name: string;
  kind: RunbookKind;
  description: string;
  binds: { alerts?: string[]; services?: string[] };
  /** The split world's apps that have it (unsplit, every app has every page). */
  apps: readonly string[];
  reviewed?: boolean;
  /** Hours since its last revision. */
  ago: number;
}

/** The runbook pages, and which app of the split world has each. */
export const RUNBOOKS: readonly RunbookSeed[] = [
  { name: "alerts/orders-error-rate-high", kind: RunbookKind.ALERT, description: "CreateOrder failing above 5%", binds: { alerts: ["OrdersErrorRateHigh"], services: ["api"] }, apps: ["shop"], reviewed: true, ago: 2 },
  { name: "services/api", kind: RunbookKind.SERVICE, description: "The storefront API: what it calls and how it fails", binds: { services: ["api"] }, apps: ["shop"], reviewed: true, ago: 30 },
  { name: "services/inventory", kind: RunbookKind.SERVICE, description: "Stock reads and reservations", binds: { services: ["inventory"] }, apps: ["billing"], ago: 50 },
  { name: "services/worker", kind: RunbookKind.SERVICE, description: "Order fulfilment and the reindex job", binds: { services: ["worker"] }, apps: ["search"], ago: 4 },
  { name: "dependencies/payments", kind: RunbookKind.DEPENDENCY, description: "The payment provider: timeouts and retries", binds: {}, apps: ["shop"], ago: 80 },
  { name: "dependencies/postgres", kind: RunbookKind.DEPENDENCY, description: "The database: connections, slow queries, failover", binds: {}, apps: ["shop", "billing"], ago: 120 },
];

const KIND_WORD: Readonly<Record<number, string>> = { [RunbookKind.ALERT]: "alert", [RunbookKind.SERVICE]: "service", [RunbookKind.DEPENDENCY]: "dependency", [RunbookKind.PAGE]: "page" };

function pagesOf(app: string, split: boolean): RunbookSeed[] {
  return RUNBOOKS.filter((seed) => !split || seed.apps.includes(app));
}

function wirePage(app: string, seed: RunbookSeed, withContent: boolean) {
  const at = timestampFromMs(demoNow() - seed.ago * HOUR);
  const binds = { alerts: seed.binds.alerts ?? [], services: seed.binds.services ?? [], issues: [], envs: [] };
  const content = `---\nname: ${seed.name}\ndescription: ${seed.description}\nkind: ${KIND_WORD[seed.kind]}\nbinds: {alerts: [${binds.alerts.join(", ")}], services: [${binds.services.join(", ")}], issues: [], envs: []}\nlinks: []\n---\n# ${seed.name}\n\n${seed.description}.\n\n## Check first\n\n1. The service's error rate and p95 on the Observability overview.\n2. The newest release, and whether it went out just before.\n`;
  const id = `${app}-rb-${seed.name.replace(/\//g, "-")}`;
  const trust = seed.reviewed ? RunbookTrust.REVIEWED : RunbookTrust.UNREVIEWED;
  return {
    id,
    projectId: app,
    name: seed.name,
    description: seed.description,
    kind: seed.kind,
    binds,
    links: [],
    store: RunbookStore.HOSTED,
    revision: {
      id: `${id}-r1`,
      pageId: id,
      content: withContent ? content : "",
      contentHash: `sha256:${id}`,
      author: seed.reviewed
        ? { kind: RunbookAuthorKind.MEMBER, userId: "u-alex", email: "alex@acme.dev" }
        : { kind: RunbookAuthorKind.AGENT, userId: "u-alex", email: "alex@acme.dev", agentRunId: `run-${id}` },
      message: "First version",
      trust,
      review: seed.reviewed ? { reviewerUserId: "u-sam", reviewerEmail: "sam@acme.dev", reviewedAt: at, contentHash: `sha256:${id}` } : undefined,
      createdAt: at,
    },
    createdAt: timestampFromMs(demoNow() - 40 * DAY),
    updatedAt: at,
  };
}

function runbooksOverlay(split: boolean): FixturePack {
  const known = (app: string) => GROUP_APPS.some((candidate) => candidate.app === app);
  const find = (app: string, name: string) => (known(app) ? pagesOf(app, split).find((seed) => seed.name === name) : undefined);
  return defineFixturePack({
    name: "group-world-runbooks",
    scenario: serve(RunbooksService, {
      listPages: (req) => {
        const text = req.text?.toLowerCase();
        const pages = (known(req.projectId) ? pagesOf(req.projectId, split) : [])
          .filter((seed) => (req.kind === undefined || seed.kind === req.kind) && (req.trust === undefined || (seed.reviewed ? RunbookTrust.REVIEWED : RunbookTrust.UNREVIEWED) === req.trust))
          .filter((seed) => !text || seed.name.includes(text) || seed.description.toLowerCase().includes(text))
          .sort((a, b) => a.name.localeCompare(b.name));
        return { pages: pages.map((seed) => wirePage(req.projectId, seed, false)), nextPageToken: "" };
      },
      getPage: (req) => {
        const seed = find(req.projectId, req.name);
        return { page: seed ? wirePage(req.projectId, seed, true) : undefined };
      },
      listRevisions: (req) => {
        const seed = find(req.projectId, req.name);
        return { revisions: seed ? [wirePage(req.projectId, seed, true).revision] : [], nextPageToken: "" };
      },
      resolvePages: (req) => {
        const hits = (known(req.projectId) ? pagesOf(req.projectId, split) : []).flatMap((seed) => {
          const matched = [req.alert && seed.binds.alerts?.includes(req.alert) ? "alert" : "", req.service && seed.binds.services?.includes(req.service) ? "service" : ""].filter(Boolean);
          return matched.length ? [{ page: wirePage(req.projectId, seed, true), matched }] : [];
        });
        return { pages: hits };
      },
    }),
  });
}

export function overlays({ split }: { split: boolean }): FixturePack[] {
  return [runbooksOverlay(split)];
}
