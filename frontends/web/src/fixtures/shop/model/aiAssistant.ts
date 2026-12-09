// Copyright (c) 2026 Reliant Labs

/**
 * The shop's support assistant: the sample app's AI feature, so the demo's
 * AI sessions view (ListAISessions), its GenAI trace lens and its scores
 * (ScoresService.ListScores) have something true to show.
 *
 * Shop's `api` serves `POST /assistant/messages`; each request runs one turn
 * of the `shop-support` agent (OpenTelemetry GenAI spans: invoke_agent → chat
 * → execute_tool → chat), in a conversation (gen_ai.conversation.id) of one
 * customer (user.id, DEMO_CUSTOMERS). The story: Lena asks where her order
 * is and is happy; Tomás asks for a refund, the refund tool is refused and he
 * gives a thumbs down; Aiko asks about sizing; Sam's gift-wrap question runs
 * on a self-hosted model that reports no cost; an anonymous visitor asks
 * about shipping. Scores come in every way the platform takes them: the
 * customers' thumbs (the ai_feedback product event, a user_feedback score on
 * the conversation), an LLM judge's helpfulness, a code evaluator's check and
 * a support lead's review.
 *
 * Metadata only, as the real spans: no prompt, completion or tool argument.
 * Times are relative to the pack's clock, so the story is always recent.
 */

import type { MessageInitShape } from "@bufbuild/protobuf";

import type { AISessionSummarySchema } from "@/gen/controlplane/services/observability/v1/observability_pb";
import { ScoreSource, ScoreType, type ScoreSchema } from "@/gen/controlplane/services/scores/v1/scores_pb";
import { NO_CLIENT } from "@/services/controlPlane/observability/client";
import type { ObservabilityApi } from "@/services/controlPlane/observability/ObservabilityApiContext";
import type { AttributeFilter, Span, TimeWindow, TraceSummary } from "@/services/controlPlane/observability/types";

import { DEMO_CUSTOMERS, MINUTE } from "../shopStory";
import { ts } from "../handlers/wire";

type Now = () => number;

export const AI_SERVICE = "api";
export const AI_AGENT = "shop-support";
const AI_ROUTE = "POST /assistant/messages";
const RESOURCE = { "service.name": AI_SERVICE, "deployment.environment.name": "prod", "reliant.env.id": "env-prod", "service.version": "v1.8.3" };

/** One model call of a turn. */
interface CallInit {
  model: string;
  provider: string;
  input: number;
  output: number;
  cached?: number;
  /** The reported cost; undefined for a model that reports none. */
  cost?: number;
  ms: number;
  ttft: number;
}

/** One tool call of a turn. */
interface ToolInit {
  tool: string;
  ms: number;
  error?: string;
}

/** One turn: a model call, then each tool and the model call that read its result. */
interface TurnInit {
  minutesAgo: number;
  steps: (CallInit | ToolInit)[];
}

interface ConversationInit {
  id: string;
  userId: string;
  turns: TurnInit[];
}

const SONNET = { model: "claude-sonnet-5", provider: "anthropic" } as const;
const MINI = { model: "gpt-5-mini", provider: "openai" } as const;
const LOCAL = { model: "support-assistant:llama-3.3-70b", provider: "vllm" } as const;

const [LENA, TOMAS, AIKO, SAM] = DEMO_CUSTOMERS;

/** The conversations, newest turn last within each. */
export const AI_CONVERSATIONS: readonly ConversationInit[] = [
  {
    id: "conv_where_is_my_order",
    userId: LENA.id,
    turns: [
      { minutesAgo: 38, steps: [{ ...SONNET, input: 1840, output: 212, cached: 1200, cost: 0.0087, ms: 1900, ttft: 420 }, { tool: "lookup_order", ms: 180 }, { ...SONNET, input: 2410, output: 164, cached: 1800, cost: 0.0098, ms: 1600, ttft: 380 }] },
      { minutesAgo: 34, steps: [{ ...SONNET, input: 2720, output: 96, cached: 2300, cost: 0.0071, ms: 1200, ttft: 350 }, { tool: "track_shipment", ms: 640 }, { ...SONNET, input: 3010, output: 188, cached: 2600, cost: 0.0109, ms: 1700, ttft: 400 }] },
    ],
  },
  {
    id: "conv_refund_request",
    userId: TOMAS.id,
    turns: [
      { minutesAgo: 21, steps: [{ ...SONNET, input: 1920, output: 140, cached: 1200, cost: 0.0079, ms: 1500, ttft: 410 }, { tool: "lookup_order", ms: 150 }, { tool: "issue_refund", ms: 90, error: "PermissionDenied" }, { ...SONNET, input: 2600, output: 230, cached: 1900, cost: 0.0121, ms: 2100, ttft: 450 }] },
    ],
  },
  {
    id: "conv_tee_sizing",
    userId: AIKO.id,
    turns: [{ minutesAgo: 12, steps: [{ ...MINI, input: 1310, output: 260, cost: 0.0011, ms: 1300, ttft: 300 }, { tool: "product_details", ms: 70 }, { ...MINI, input: 1720, output: 180, cost: 0.0009, ms: 1100, ttft: 280 }] }],
  },
  {
    id: "conv_gift_wrap",
    userId: SAM.id,
    turns: [
      { minutesAgo: 9, steps: [{ ...LOCAL, input: 980, output: 120, ms: 900, ttft: 160 }] },
      { minutesAgo: 6, steps: [{ ...SONNET, input: 1400, output: 150, cached: 900, cost: 0.0062, ms: 1400, ttft: 390 }, { tool: "gift_options", ms: 60 }, { ...LOCAL, input: 1650, output: 110, ms: 800, ttft: 150 }] },
    ],
  },
  {
    id: "conv_restock_kettle",
    userId: LENA.id,
    turns: [{ minutesAgo: 4, steps: [{ ...SONNET, input: 1500, output: 90, cached: 1100, cost: 0.0055, ms: 1100, ttft: 360 }, { tool: "check_stock", ms: 110 }, { ...SONNET, input: 1780, output: 120, cached: 1300, cost: 0.0066, ms: 1200, ttft: 370 }] }],
  },
  {
    id: "conv_shipping_question",
    userId: "",
    turns: [{ minutesAgo: 2, steps: [{ ...MINI, input: 1150, output: 140, cost: 0.0007, ms: 900, ttft: 260 }] }],
  },
];

const isCall = (step: CallInit | ToolInit): step is CallInit => "model" in step;

/** A deterministic hex id of `length` from a seed string. */
function hexId(seed: string, length: number): string {
  let h = 2166136261;
  let out = "";
  while (out.length < length) {
    for (let i = 0; i < seed.length; i++) h = Math.imul(h ^ seed.charCodeAt(i), 16777619) >>> 0;
    out += h.toString(16).padStart(8, "0");
    seed += out;
  }
  return out.slice(0, length);
}

export interface AiTrace {
  traceId: string;
  conversationId: string;
  userId: string;
  startMs: number;
  durationMs: number;
  spans: Span[];
  /** The agent turn's span: what an evaluator scores. */
  agentSpanId: string;
  /** Each model call's and tool call's span id, in order. */
  stepSpanIds: string[];
  modelCalls: number;
  toolCalls: number;
  failed: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  costUsd?: number;
  costCalls: number;
  models: string[];
}

function span(init: Partial<Span> & Pick<Span, "spanId" | "name" | "startMs" | "durationMs">): Span {
  return {
    parentSpanId: "",
    service: AI_SERVICE,
    kind: "internal",
    status: "ok",
    statusMessage: "",
    attributes: {},
    resource: { ...RESOURCE },
    events: [],
    source: "",
    operatorData: false,
    ...init,
  };
}

function buildTrace(conv: ConversationInit, turn: TurnInit, index: number, now: number): AiTrace {
  const seed = `${conv.id}/${index}`;
  const traceId = hexId(seed, 32);
  const startMs = now - turn.minutesAgo * MINUTE;
  const common: Record<string, string> = { "gen_ai.conversation.id": conv.id, ...(conv.userId ? { "user.id": conv.userId } : {}) };
  const rootId = hexId(`${seed}/root`, 16);
  const agentId = hexId(`${seed}/agent`, 16);
  const spans: Span[] = [];
  const stepSpanIds: string[] = [];
  let at = startMs + 40;
  let failed = 0;
  let input = 0;
  let output = 0;
  let cached = 0;
  let cost: number | undefined;
  let costCalls = 0;
  let modelCalls = 0;
  let toolCalls = 0;
  const models = new Set<string>();
  turn.steps.forEach((step, i) => {
    const id = hexId(`${seed}/step/${i}`, 16);
    stepSpanIds.push(id);
    if (isCall(step)) {
      modelCalls++;
      models.add(step.model);
      input += step.input;
      output += step.output;
      cached += step.cached ?? 0;
      if (step.cost !== undefined) {
        cost = (cost ?? 0) + step.cost;
        costCalls++;
      }
      spans.push(
        span({
          spanId: id,
          parentSpanId: agentId,
          name: `chat ${step.model}`,
          kind: "client",
          startMs: at,
          durationMs: step.ms,
          attributes: {
            ...common,
            "gen_ai.operation.name": "chat",
            "gen_ai.provider.name": step.provider,
            "gen_ai.request.model": step.model,
            "gen_ai.response.model": step.model,
            "gen_ai.usage.input_tokens": String(step.input),
            "gen_ai.usage.output_tokens": String(step.output),
            ...(step.cached ? { "gen_ai.usage.cache_read.input_tokens": String(step.cached) } : {}),
            "gen_ai.response.finish_reasons": i === turn.steps.length - 1 ? "stop" : "tool_calls",
            ...(step.cost !== undefined ? { "forge.ai.cost.usd": String(step.cost) } : {}),
          },
          events: [{ name: "gen_ai.first_token", timeMs: at + step.ttft, attributes: {} }],
        })
      );
      at += step.ms + 20;
    } else {
      toolCalls++;
      if (step.error) failed++;
      spans.push(
        span({
          spanId: id,
          parentSpanId: agentId,
          name: `execute_tool ${step.tool}`,
          startMs: at,
          durationMs: step.ms,
          status: step.error ? "error" : "ok",
          attributes: { ...common, "gen_ai.operation.name": "execute_tool", "gen_ai.tool.name": step.tool, ...(step.error ? { "error.type": step.error } : {}) },
        })
      );
      at += step.ms + 20;
    }
  });
  const durationMs = at - startMs + 30;
  spans.unshift(
    span({
      spanId: rootId,
      name: AI_ROUTE,
      kind: "server",
      startMs,
      durationMs,
      attributes: { "http.route": "/assistant/messages", "http.request.method": "POST", "http.response.status_code": "200", ...(conv.userId ? { "user.id": conv.userId } : {}) },
    }),
    span({
      spanId: agentId,
      parentSpanId: rootId,
      name: `invoke_agent ${AI_AGENT}`,
      startMs: startMs + 20,
      durationMs: durationMs - 40,
      attributes: { ...common, "gen_ai.operation.name": "invoke_agent", "gen_ai.agent.name": AI_AGENT },
    })
  );
  return {
    traceId,
    conversationId: conv.id,
    userId: conv.userId,
    startMs,
    durationMs,
    spans,
    agentSpanId: agentId,
    stepSpanIds,
    modelCalls,
    toolCalls,
    failed,
    inputTokens: input,
    outputTokens: output,
    cacheReadTokens: cached,
    costUsd: cost,
    costCalls,
    models: [...models].sort(),
  };
}

/** Every trace of the story, as of `now`, oldest first. */
export function aiTraces(now: number): AiTrace[] {
  return AI_CONVERSATIONS.flatMap((conv) => conv.turns.map((turn, i) => buildTrace(conv, turn, i, now))).sort((a, b) => a.startMs - b.startMs);
}

type ScoreInit = MessageInitShape<typeof ScoreSchema>;

/** The scores of the story, as of `now`. */
export function aiScores(now: number): ScoreInit[] {
  const traces = aiTraces(now);
  const of = (conversationId: string, turn = 0) => traces.filter((t) => t.conversationId === conversationId)[turn]!;
  const lena = of("conv_where_is_my_order", 1);
  const tomas = of("conv_refund_request");
  const aiko = of("conv_tee_sizing");
  const sam = of("conv_gift_wrap", 1);
  const after = (t: AiTrace, minutes: number) => ts(t.startMs + t.durationMs + minutes * MINUTE);
  const feedback = (t: AiTrace, value: 0 | 1, minutes: number): ScoreInit => ({
    id: `fb_${t.conversationId}`,
    name: "user_feedback",
    type: ScoreType.BOOLEAN,
    value,
    source: ScoreSource.USER_FEEDBACK,
    author: t.userId,
    conversationId: t.conversationId,
    timestamp: after(t, minutes),
    envId: "env-prod",
    service: "shop-web",
    attributes: { message_id: `msg_${t.traceId.slice(0, 8)}` },
  });
  const judge = (t: AiTrace, name: string, type: ScoreType, value: number, comment: string): ScoreInit => ({
    id: `judge_${name}_${t.traceId.slice(0, 8)}`,
    name,
    type,
    value,
    source: ScoreSource.LLM_JUDGE,
    author: "evaluator:support-quality@v3",
    traceId: t.traceId,
    spanId: t.agentSpanId,
    conversationId: t.conversationId,
    comment,
    timestamp: after(t, 1),
    envId: "env-prod",
    service: "evals",
  });
  return [
    feedback(lena, 1, 2),
    judge(lena, "helpfulness", ScoreType.NUMERIC, 0.92, "Found the order, gave the carrier's estimate and the tracking link."),
    feedback(tomas, 0, 3),
    judge(tomas, "resolved", ScoreType.BOOLEAN, 0, "The refund tool was refused; the agent apologised but did not offer to escalate to a person."),
    {
      id: `code_cites_order_${tomas.traceId.slice(0, 8)}`,
      name: "cites_order",
      type: ScoreType.BOOLEAN,
      value: 1,
      source: ScoreSource.CODE,
      author: "check:cites-order-id",
      traceId: tomas.traceId,
      spanId: tomas.stepSpanIds[tomas.stepSpanIds.length - 1],
      conversationId: tomas.conversationId,
      timestamp: after(tomas, 0),
      envId: "env-prod",
      service: AI_SERVICE,
    },
    {
      id: `review_tone_${aiko.traceId.slice(0, 8)}`,
      name: "tone",
      type: ScoreType.CATEGORICAL,
      label: "friendly",
      source: ScoreSource.HUMAN,
      author: "maya@acme.dev",
      traceId: aiko.traceId,
      conversationId: aiko.conversationId,
      comment: "Good answer. Could link the size chart.",
      timestamp: after(aiko, 5),
      envId: "env-prod",
    },
    judge(sam, "helpfulness", ScoreType.NUMERIC, 0.71, "Listed the gift options but missed that wrapping is free over $50."),
    feedback(of("conv_restock_kettle"), 1, 1),
  ];
}

/** Whether `t` matches the scope's span-level filters on the keys the AI reads name (the rest are not narrowed by). */
function matchesFilters(t: AiTrace, filters: readonly AttributeFilter[]): boolean {
  return filters.every((f) => {
    const key = f.key.replace(/^span\.attr\./, "");
    if (key === "gen_ai.operation.name") return true;
    const value = key === "gen_ai.conversation.id" ? t.conversationId : key === "user.id" ? t.userId : undefined;
    if (value === undefined) return true;
    switch (f.op) {
      case "eq":
        return value === f.value;
      case "neq":
        return value !== f.value;
      case "in":
        return (f.values ?? []).includes(value);
      case "contains":
        return value.toLowerCase().includes((f.value ?? "").toLowerCase());
      case "exists":
        return value !== "";
    }
  });
}

const inWindow = (t: AiTrace, w: TimeWindow) => t.startMs >= w.startMs && t.startMs < w.endMs;

/** Whether a trace list read asks for GenAI traces (the drill-down from a session or a user). */
export function asksForAiTraces(filters: readonly AttributeFilter[]): boolean {
  return filters.some((f) => f.key === "span.attr.gen_ai.operation.name" || f.key === "span.attr.gen_ai.conversation.id");
}

function summaryOf(t: AiTrace): TraceSummary {
  return {
    traceId: t.traceId,
    rootService: AI_SERVICE,
    rootOperation: AI_ROUTE,
    startMs: t.startMs,
    durationMs: t.durationMs,
    rootDurationMs: t.durationMs,
    spanCount: t.spans.length,
    errorCount: t.failed,
    services: [AI_SERVICE],
    userId: t.userId,
    sessionId: "",
    country: "",
    region: "",
    city: "",
    client: NO_CLIENT,
    frontendVersion: "",
    backendBuilds: [{ service: AI_SERVICE, version: RESOURCE["service.version"] }],
    source: "",
    operatorData: false,
  };
}

export interface AiSessionsQuery {
  window: TimeWindow;
  byUser: boolean;
  key?: string;
  failedOnly: boolean;
  filters: readonly AttributeFilter[];
}

/** ListAISessions over the story: one row per conversation or user, seen last first. */
export function aiSessionRows(now: number, q: AiSessionsQuery): MessageInitShape<typeof AISessionSummarySchema>[] {
  const traces = aiTraces(now).filter((t) => inWindow(t, q.window) && matchesFilters(t, q.filters));
  const groups = new Map<string, AiTrace[]>();
  for (const t of traces) {
    const key = q.byUser ? t.userId : t.conversationId;
    if (!key) continue;
    groups.set(key, [...(groups.get(key) ?? []), t]);
  }
  const rows = [...groups.entries()]
    .filter(([key, ts]) => (!q.key || key === q.key) && (!q.failedOnly || ts.some((t) => t.failed > 0)))
    .map(([key, group]) => {
      const sum = (pick: (t: AiTrace) => number) => group.reduce((a, t) => a + pick(t), 0);
      const users = new Set(group.map((t) => t.userId).filter(Boolean));
      const costs = group.filter((t) => t.costUsd !== undefined);
      const models = [...new Set(group.flatMap((t) => t.models))].sort();
      const lastSeenMs = Math.max(...group.map((t) => t.startMs + t.durationMs));
      return {
        lastSeenMs,
        row: {
          key,
          userId: q.byUser ? key : (users.values().next().value ?? ""),
          users: BigInt(users.size),
          conversations: BigInt(new Set(group.map((t) => t.conversationId)).size),
          firstSeen: ts(Math.min(...group.map((t) => t.startMs))),
          lastSeen: ts(lastSeenMs),
          traces: BigInt(group.length),
          modelCalls: BigInt(sum((t) => t.modelCalls)),
          toolCalls: BigInt(sum((t) => t.toolCalls)),
          agentTurns: BigInt(group.length),
          failed: BigInt(sum((t) => t.failed)),
          inputTokens: BigInt(sum((t) => t.inputTokens)),
          outputTokens: BigInt(sum((t) => t.outputTokens)),
          cacheReadTokens: BigInt(sum((t) => t.cacheReadTokens)),
          costUsd: costs.length ? Number(costs.reduce((a, t) => a + (t.costUsd ?? 0), 0).toFixed(6)) : undefined,
          costCalls: BigInt(sum((t) => t.costCalls)),
          models: models.slice(0, 5),
          modelCount: BigInt(models.length),
        },
      };
    });
  return rows.sort((a, b) => b.lastSeenMs - a.lastSeenMs || b.row.key.localeCompare(a.row.key)).map((r) => r.row);
}

/**
 * The pack's model-level ObservabilityApi with the assistant's traces in it:
 * GetTrace answers an assistant trace by id, and a trace list that asks for
 * GenAI traces (the drill-down from a session or a user) lists the
 * assistant's, narrowed by its conversation and user filters. Every other
 * read is shop's, unchanged.
 */
export function withAiAssistant(base: ObservabilityApi, now: Now): ObservabilityApi {
  return {
    ...base,
    getTrace: async (req, opts) => {
      const t = aiTraces(now()).find((x) => x.traceId === req.traceId);
      return t ? { traceId: t.traceId, spans: t.spans, truncated: false } : base.getTrace(req, opts);
    },
    listTraces: async (req, opts) => {
      if (!asksForAiTraces(req.filters)) return base.listTraces(req, opts);
      let all = aiTraces(now())
        .filter((t) => inWindow(t, req.window) && matchesFilters(t, req.filters))
        .filter((t) => !req.errorsOnly || t.failed > 0)
        .filter((t) => !req.userId || t.userId === req.userId)
        .sort((a, b) => b.startMs - a.startMs);
      // Every assistant trace has the one root operation.
      if (req.rootSpanName && !AI_ROUTE.toLowerCase().includes(req.rootSpanName.toLowerCase())) all = [];
      const durations = all.map((t) => t.durationMs).sort((a, b) => a - b);
      const q = (p: number) => (durations.length ? durations[Math.min(durations.length - 1, Math.floor(p * durations.length))]! : 0);
      const errors = all.filter((t) => t.failed > 0).length;
      const seconds = Math.max(1, (req.window.endMs - req.window.startMs) / 1000);
      return {
        traces: all.map(summaryOf),
        nextCursor: "",
        red: { traceCount: all.length, errorTraceCount: errors, ratePerSecond: all.length / seconds, errorRate: all.length ? errors / all.length : 0, p50Ms: q(0.5), p95Ms: q(0.95), p99Ms: q(0.99) },
        redGroups: [],
      };
    },
  };
}
