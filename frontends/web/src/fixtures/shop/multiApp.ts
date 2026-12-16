// Copyright (c) 2026 Reliant Labs

/**
 * The shop pack told for SEVERAL apps at once (the group console's preview
 * world): `shop`, `billing` and `search`, each with dev / staging / prod, the
 * org-wide reads listing every app and a read that names one app answered by
 * that app alone.
 *
 * It is not a copy of the data: each app runs shopScenario for its own name
 * (handlers/scope.ts answers EMPTY for a read naming another project) with
 * its own id prefix (`billing_env-prod`, handlers/idPrefix.ts), and this
 * module only routes a read to the apps it concerns and merges their answers:
 *
 *   narrowing   a plural project selector (`project_ids`, `projects`) keeps
 *               the app alone, and a list of environment ids keeps the
 *               app's own (none left: the app has nothing to say);
 *   merging     repeated fields are concatenated (an identical item once),
 *               maps joined, a scalar the first app sets wins; a panel's
 *               series and rows of the same label and group are summed
 *               (quantiles take the max); a test portfolio's totals are
 *               recomputed over its rows;
 *   story       the incident is `shop`'s alone; `billing` has a deploy in
 *               flight, `search` a crash-looping worker (GROUP_TWEAKS).
 *
 * Known limits: the delivery metrics (DORA), which are not repeated fields,
 * are the first app's; streaming reads are the first app's that answers.
 */

import { clone, create, equals, isFieldSet, isMessage, type DescMessage, type DescMethod, type DescService, type Message } from "@bufbuild/protobuf";
import { timestampFromMs, timestampMs } from "@bufbuild/protobuf/wkt";
import type { MockScenario } from "@reliantlabs/forge-web-runtime/mock-transport";

import { DeployAttemptSchema, DeployAttemptState } from "@/gen/controlplane/controlplane/v1/deploy_pb";
import { AlertingService } from "@/gen/controlplane/services/alerting/v1/alerting_pb";
import { DeployService } from "@/gen/controlplane/services/deploy/v1/deploy_pb";
import { IssuesService } from "@/gen/controlplane/services/issues/v1/issues_pb";
import { MlEarlyAccessService } from "@/gen/controlplane/services/ml_early_access/v1/ml_early_access_pb";
import { ObservabilityService, WorkloadHealth } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { TestPortfolioProjectSchema, TestPortfolioTotalsSchema, TestsService, type GetTestPortfolioResponse } from "@/gen/controlplane/services/tests/v1/tests_pb";
import { portfolioRowWire, portfolioWire } from "@/components/Forge/Tests/portfolioFixtures";

import { SHOP_PACK_SERVICES, shopScenario } from "./index";
import { DEMO_ORG, demoNow, MINUTE } from "./shopStory";

/** An app the multi-app world tells, and how its ids are minted. */
export interface GroupApp {
  /** The forge app (project) name every read names it by. */
  readonly app: string;
  /** What each of its ids starts with: `billing_env-prod`. */
  readonly prefix: string;
  /** How much traffic it takes next to shop's (panel counts are scaled). */
  readonly traffic: number;
  /** Whether the shop story's incident is its own (alerts, issues, release health). */
  readonly incident: boolean;
}

/**
 * User ids every app's sign-in service answers as they are, unprefixed: each
 * instance mints its own ids, so two apps can each hold a different person
 * under one id (group/auth.ts; Console/__tests__/groupReview.identity.test.tsx).
 */
export const GROUP_SHARED_USER_IDS: readonly string[] = ["sub_d4701c16"];

/**
 * The SPLIT world (the group console's proof, owner 2026-12-16): shop's three
 * services told by three apps, one each. shop keeps `api` (and its site and
 * migration), billing `inventory`, search `worker`; so the group shows the
 * same services the shop app alone does, from three apps.
 */
export const SPLIT_KEEP: Readonly<Record<string, (name: string) => boolean>> = {
  shop: (name) => name !== "inventory" && name !== "worker",
  billing: (name) => name === "inventory",
  search: (name) => name === "worker",
};

/** The lists of named workloads a split app's answers are cut to (keepNamed). */
const NAMED_LISTS = new Set(["workloads", "deployments", "services", "jobs"]);

/** `msg` with every item of a NAMED_LISTS list that `allows` does not keep removed, in place, at any depth. */
function keepNamed(desc: DescMessage, msg: Message, allows: (name: string) => boolean, depth = 0): void {
  if (depth > 8) return;
  const m = msg as unknown as Record<string, unknown>;
  for (const field of desc.fields) {
    const value = m[field.localName];
    if (field.fieldKind === "list" && field.listKind === "message" && field.message && Array.isArray(value)) {
      if (NAMED_LISTS.has(field.name)) {
        m[field.localName] = value.filter((item) => {
          const named = item as Record<string, unknown>;
          const name = [named.workload, named.service, named.name].find((v): v is string => typeof v === "string" && v !== "");
          return !name || allows(name);
        });
      }
      for (const item of m[field.localName] as unknown[]) if (isMessage(item)) keepNamed(field.message, item, allows, depth + 1);
    } else if (field.fieldKind === "message" && field.message && isMessage(value)) {
      keepNamed(field.message, value, allows, depth + 1);
    }
  }
}

export const GROUP_APPS: readonly GroupApp[] = [
  { app: "shop", prefix: "shop_", traffic: 1, incident: true },
  { app: "billing", prefix: "billing_", traffic: 0.35, incident: false },
  { app: "search", prefix: "search_", traffic: 1.6, incident: false },
];

type Answer = Message | Message[] | AsyncIterable<unknown> | null | undefined;
type Handler = (req: unknown) => Answer | Promise<Answer>;
export type Tweak = (app: GroupApp, answer: Message, method: DescMethod, world: { split: boolean }) => Message;

// ── Story per app ────────────────────────────────────────────────────────────

const key = (service: DescService, method: string) => `${service.typeName}/${method}`;

const quantile = (label: string) => /^p\d+$|quantile|latency/i.test(label);

/** billing's deploy in flight: staging, rolling out v1.8.4 a couple of minutes ago. */
function inFlightDeploy(app: GroupApp, answer: Message): Message {
  const now = demoNow();
  const attempts = (answer as unknown as { attempts: Message[] }).attempts;
  const base = attempts[0] as unknown as Record<string, unknown>;
  const running = create(DeployAttemptSchema, {
    ...(base as object),
    id: `${app.prefix}dep-run-staging-inflight`,
    environmentName: "staging",
    mode: "apply",
    source: "ci",
    releaseVersion: "v1.8.4",
    promotionId: "",
    phase: "rollout",
    phases: [],
    state: DeployAttemptState.RUNNING,
    failedPhase: "",
    errorMessage: "",
    startedAt: timestampFromMs(now - 2 * MINUTE),
    lastHeartbeatAt: timestampFromMs(now - 5_000),
    finishedAt: undefined,
    hasLog: false,
    hasReport: false,
  } as never);
  (answer as unknown as { attempts: Message[] }).attempts = [running, ...attempts];
  return answer;
}

/** search's worker, crash-looping in prod. */
function crashingWorker(_app: GroupApp, answer: Message): Message {
  const workloads = (answer as unknown as { workloads: { workload: string; envName: string; health: number; healthReason: string; readyReplicas?: number }[] }).workloads;
  for (const w of workloads) {
    if (w.workload === "worker" && w.envName === "prod") {
      w.health = WorkloadHealth.CRASH_LOOPING;
      w.healthReason = "CrashLoopBackOff: exit 1 (reindex: mapping conflict on field `sku`)";
      w.readyReplicas = 0;
    }
  }
  return answer;
}

/** A panel scaled to the app's traffic; a quiet app has a sliver of the incident's errors. */
function scaledPanel(app: GroupApp, answer: Message): Message {
  const res = answer as unknown as { series: { label: string; value: number; points: { value: number }[] }[]; rows: { values: number[] }[]; columns: string[] };
  for (const s of res.series) {
    if (quantile(s.label)) continue;
    const k = app.traffic * (!app.incident && s.label === "errors" ? 0.04 : 1);
    s.value *= k;
    for (const p of s.points) p.value *= k;
  }
  for (const row of res.rows) row.values = row.values.map((v, i) => (quantile(res.columns[i] ?? "") ? v : v * app.traffic));
  return answer;
}

const empty = (_app: GroupApp, _answer: Message, method: DescMethod): Message => create(method.output);

/**
 * A group's `reliant.env.id` value with the app's id prefix: the pack prefixes
 * every id FIELD (handlers/idPrefix.ts) but not a map value, and a read over
 * several apps tells them apart by it (hooks/appSetTransforms.ts), as the
 * server's real ids do.
 */
function prefixedEnvGroups(app: GroupApp, answer: Message): Message {
  const fix = (group: Record<string, string> | undefined) => {
    const id = group?.["reliant.env.id"];
    if (group && id && !id.startsWith(app.prefix)) group["reliant.env.id"] = `${app.prefix}${id}`;
  };
  const res = answer as unknown as { services?: { group?: Record<string, string> }[]; series?: { group?: Record<string, string> }[]; rows?: { group?: Record<string, string> }[] };
  for (const list of [res.services, res.series, res.rows]) for (const item of list ?? []) fix(item.group);
  return answer;
}

/** Per method, per app: what the app's answer is changed into (the story the shop's data does not tell). */
export const GROUP_TWEAKS: Record<string, { quiet?: boolean; apply: Tweak }[]> = {};
/**
 * Registers a per-app change to one method's answer (`service`/`method`), for
 * the story a group console page needs (fixtures/shop/group/*.ts register theirs).
 */
export function groupTweak(service: DescService, method: string, apply: Tweak, only?: (app: GroupApp) => boolean) {
  tweak(key(service, method), apply, only);
}
function tweak(k: string, apply: Tweak, only?: (app: GroupApp) => boolean) {
  (GROUP_TWEAKS[k] ??= []).push({ apply: (app, answer, method, world) => (!only || only(app) ? apply(app, answer, method, world) : answer) });
}
for (const method of [key(AlertingService, "ListAlerts"), key(IssuesService, "ListIssues"), key(ObservabilityService, "GetReleaseHealth")]) tweak(method, empty, (app) => !app.incident);
tweak(key(ObservabilityService, "QueryPanel"), scaledPanel);
tweak(key(ObservabilityService, "QueryPanel"), prefixedEnvGroups);
tweak(key(ObservabilityService, "GetServiceOverview"), prefixedEnvGroups);
tweak(key(DeployService, "ListDeployAttempts"), inFlightDeploy, (app) => app.app === "billing");
tweak(key(ObservabilityService, "ListWorkloads"), crashingWorker, (app) => app.app === "search");

// ── Routing a read to the apps it concerns ───────────────────────────────────

const ENV_ID_SCALAR = /(^|_)(environment|env)_id$/;
const PROJECT_SCALAR = /(^|_)project(_id|_name|_slug)?$/;
const ENV_ID_LIST = /(^|_)(environment|env)_ids$/;
const PROJECT_LIST = /(^|_)project(_id|_name|_slug)?s$/;

/** `msg` narrowed to what `app` can answer, in place; false when nothing in it is the app's. */
function narrow(desc: DescMessage, msg: Message, app: GroupApp, depth = 0): boolean {
  if (depth > 12) return true;
  const m = msg as unknown as Record<string, unknown>;
  for (const field of desc.fields) {
    if (field.oneof) continue;
    const value = m[field.localName];
    if (field.fieldKind === "scalar" && typeof value === "string" && value !== "") {
      if (ENV_ID_SCALAR.test(field.name) && !value.startsWith(app.prefix)) return false;
      if (PROJECT_SCALAR.test(field.name) && value !== app.app) return false;
    } else if (field.fieldKind === "list" && field.listKind === "scalar" && Array.isArray(value) && value.length > 0) {
      if (ENV_ID_LIST.test(field.name)) {
        const own = value.filter((v) => typeof v === "string" && v.startsWith(app.prefix));
        if (own.length === 0) return false;
        m[field.localName] = own;
      } else if (PROJECT_LIST.test(field.name)) {
        if (!value.includes(app.app)) return false;
        m[field.localName] = [app.app];
      }
    } else if (field.fieldKind === "message" && field.message && isMessage(value)) {
      if (!narrow(field.message, value, app, depth + 1)) return false;
    } else if (field.fieldKind === "list" && field.listKind === "message" && field.message && Array.isArray(value)) {
      for (const item of value) if (isMessage(item) && !narrow(field.message, item, app, depth + 1)) return false;
    }
  }
  return true;
}

// ── Merging their answers ────────────────────────────────────────────────────

function mergeInto(desc: DescMessage, a: Record<string, unknown>, b: Record<string, unknown>, depth = 0): void {
  if (depth > 12) return;
  for (const oneof of desc.oneofs) {
    const mine = a[oneof.localName] as { case?: string } | undefined;
    const theirs = b[oneof.localName] as { case?: string } | undefined;
    if (mine?.case === undefined && theirs?.case !== undefined) a[oneof.localName] = theirs;
  }
  for (const field of desc.fields) {
    if (field.oneof) continue;
    const name = field.localName;
    switch (field.fieldKind) {
      case "list": {
        const mine = a[name] as unknown[];
        for (const item of b[name] as unknown[]) {
          const seen = field.listKind === "message" ? mine.some((x) => equals(field.message!, x as Message, item as Message)) : mine.includes(item);
          if (!seen) mine.push(item);
        }
        break;
      }
      case "map": {
        const mine = a[name] as Record<string, unknown>;
        for (const [k, v] of Object.entries(b[name] as Record<string, unknown>)) {
          if (!(k in mine)) mine[k] = v;
          else if (field.mapKind === "message" && isMessage(mine[k]) && isMessage(v)) mergeInto(field.message!, mine[k] as never, v as never, depth + 1);
        }
        break;
      }
      case "message":
        if (!isFieldSet(a as never, field)) {
          if (isFieldSet(b as never, field)) a[name] = b[name];
        } else if (isFieldSet(b as never, field)) mergeInto(field.message!, a[name] as never, b[name] as never, depth + 1);
        break;
      default:
        if (!isFieldSet(a as never, field) && isFieldSet(b as never, field)) a[name] = b[name];
    }
  }
}

interface Pt { time?: { seconds: bigint }; value: number }
interface Ser { label: string; group: Record<string, string>; points: Pt[]; value: number }

const seriesKey = (s: Ser) => `${s.label}\u0000${JSON.stringify(Object.entries(s.group).sort())}`;

/** A panel's answers as one: series of the same label and group summed (quantiles: max), rows likewise. */
function mergePanels(answers: Message[], desc: DescMessage): Message {
  const [first, ...rest] = answers;
  const out = first as unknown as { series: Ser[]; rows: { group: Record<string, string>; values: number[]; missingValueIndexes: number[] }[]; columns: string[] };
  for (const other of rest as unknown as (typeof out)[]) {
    for (const s of other.series) {
      const mine = out.series.find((x) => seriesKey(x) === seriesKey(s));
      if (!mine) {
        out.series.push(s);
        continue;
      }
      const pick = quantile(s.label) ? Math.max : (x: number, y: number) => x + y;
      mine.value = pick(mine.value, s.value);
      s.points.forEach((p, i) => {
        if (mine.points[i]) mine.points[i].value = pick(mine.points[i].value, p.value);
      });
    }
    for (const row of other.rows) {
      const k = JSON.stringify(Object.entries(row.group).sort());
      const mine = out.rows.find((x) => JSON.stringify(Object.entries(x.group).sort()) === k);
      if (!mine) out.rows.push(row);
      else mine.values = mine.values.map((v, i) => (quantile(out.columns[i] ?? "") ? Math.max(v, row.values[i] ?? 0) : v + (row.values[i] ?? 0)));
    }
    const { series, rows } = other;
    other.series = [];
    other.rows = [];
    mergeInto(desc, out as never, other as never);
    other.series = series;
    other.rows = rows;
  }
  return first;
}

const PANEL = key(ObservabilityService, "QueryPanel");
const OVERVIEW = key(ObservabilityService, "GetServiceOverview");

/**
 * A service overview grouped by `reliant.env.id`, as the server groups it:
 * the shop scenario's answer is not split by environment, so each row gets
 * the app's environment it was read for (the one the request names, else the
 * one its environment-name group names). A read over several apps tells their
 * rows apart by it (hooks/appSetTransforms.ts).
 */
function stampEnvGroups(app: GroupApp, request: Message, answer: Message): void {
  const req = request as unknown as { groupBy: string[]; scope?: { envIds: string[] } };
  if (!req.groupBy.includes("reliant.env.id")) return;
  const only = req.scope?.envIds.length === 1 ? req.scope.envIds[0] : undefined;
  for (const row of (answer as unknown as { services: { group: Record<string, string> }[] }).services) {
    if (row.group["reliant.env.id"]) continue;
    const name = row.group["deployment.environment.name"];
    const id = only ?? (name ? `${app.prefix}env-${name}` : undefined);
    if (id) row.group["reliant.env.id"] = id;
  }
}
const PORTFOLIO = key(TestsService, "GetTestPortfolio");

/** The timestamp fields a merged list is ordered by, newest first, in the order tried. */
const TIME_FIELDS = ["createdAt", "startedAt", "finishedAt", "recordedAt", "at"];

/** Top-level lists of messages that every carry one of TIME_FIELDS are ordered newest first, as the server orders the union; any other list keeps its concatenation. */
function orderNewestFirst(desc: DescMessage, res: Record<string, unknown>): void {
  for (const field of desc.fields) {
    if (field.fieldKind !== "list" || field.listKind !== "message") continue;
    const list = res[field.localName] as Record<string, unknown>[];
    const name = TIME_FIELDS.find((t) => field.message!.fields.some((f) => f.localName === t && f.fieldKind === "message"));
    if (!name || list.length < 2 || !list.every((item) => item[name])) continue;
    const at = (item: Record<string, unknown>) => timestampMs(item[name] as never);
    list.sort((x, y) => at(y) - at(x));
  }
}

function merge(method: DescMethod, answers: Message[], k: string, request: Message): Message {
  if (k === PANEL) return mergePanels(answers, method.output);
  const [first, ...rest] = answers;
  for (const other of rest) mergeInto(method.output, first as never, other as never);
  if (k === PORTFOLIO) {
    const res = first as unknown as GetTestPortfolioResponse;
    // A project the story has no app for (a project never deployed or tested) is a row with no runs.
    const named = (request as unknown as { projects: string[] }).projects;
    for (const project of named) if (!res.projects.some((row) => row.project === project)) res.projects.push(create(TestPortfolioProjectSchema, portfolioRowWire(project, undefined) as never));
    if (named.length > 0) res.projects.sort((a, b) => named.indexOf(a.project) - named.indexOf(b.project));
    const wire = portfolioWire(res.projects as never);
    res.totals = create(TestPortfolioTotalsSchema, wire.totals as never);
  }
  orderNewestFirst(method.output, first as never);
  return first;
}

/** The method's answer as a message, whatever a handler returned (a plain object is a message's init). */
function asMessage(method: DescMethod, answer: unknown): Message | null {
  if (answer == null) return null;
  return isMessage(answer) ? answer : create(method.output, answer as never);
}

/**
 * The multi-app scenario over `apps`: one shopScenario per app, each read
 * routed to the apps it concerns and answered with their merged answers.
 */
export function multiAppScenario(apps: readonly GroupApp[] = GROUP_APPS, services: readonly DescService[] = SHOP_PACK_SERVICES, { split = false }: { split?: boolean } = {}): MockScenario {
  const scenarios = apps.map((app) => ({ app, handlers: shopScenario(undefined, { scope: { app: app.app, org: DEMO_ORG }, idPrefix: app.prefix, keep: [DEMO_ORG, ...GROUP_SHARED_USER_IDS] }).handlers as unknown as Record<string, Handler> }));
  const methods = new Map(services.flatMap((s) => s.methods.map((m): [string, DescMethod] => [key(s, m.name), m])));
  const handlers: Record<string, Handler> = {};
  for (const k of Object.keys(scenarios[0].handlers)) {
    const method = methods.get(k);
    if (!method) {
      handlers[k] = scenarios[0].handlers[k];
      continue;
    }
    const streaming = method.methodKind === "server_streaming" || method.methodKind === "bidi_streaming";
    handlers[k] = async (req) => {
      if (Array.isArray(req)) return scenarios[0].handlers[k](req);
      const request = isMessage(req) ? req : create(method.input, (req ?? {}) as never);
      const settled = await Promise.allSettled(
        scenarios.map(async ({ app, handlers: appHandlers }) => {
          const mine = clone(method.input, request as never) as Message;
          if (!narrow(method.input, mine, app)) return null;
          const answer = await appHandlers[k]?.(mine);
          if (streaming) return answer ?? null;
          const message = asMessage(method, answer);
          // ML's `services` and `workloads` are inference services and Kueue jobs, not the app's workloads: group/ml.ts places them.
          if (message && split && SPLIT_KEEP[app.app] && !k.startsWith(`${MlEarlyAccessService.typeName}/`)) keepNamed(method.output, message, SPLIT_KEEP[app.app]!);
          if (message && k === OVERVIEW) stampEnvGroups(app, mine, message);
          return message ? (GROUP_TWEAKS[k] ?? []).reduce((acc, t) => t.apply(app, acc, method, { split }), message) : null;
        }),
      );
      const answers = settled.flatMap((r) => (r.status === "fulfilled" && r.value != null ? [r.value] : []));
      if (answers.length === 0 && k === PORTFOLIO) return merge(method, [create(method.output)], k, request);
      if (answers.length === 0) {
        const failed = settled.find((r) => r.status === "rejected") as PromiseRejectedResult | undefined;
        if (failed) throw failed.reason;
        return streaming ? [] : create(method.output);
      }
      if (streaming) return answers.find((a) => !Array.isArray(a) || a.length > 0) as Answer;
      return merge(method, answers as Message[], k, request);
    };
  }
  return { name: "shop-group", handlers: handlers as unknown as MockScenario["handlers"] };
}
