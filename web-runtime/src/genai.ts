// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// GenAI span helpers for Node and edge runtimes: the twin of forge's Go
// pkg/observe/genai and of the Python package's reliant_forge.genai. They give
// an app's model calls, agent turns, tool calls and workflow runs the span
// shape of the OpenTelemetry GenAI semantic conventions, so forge's built-in AI
// dashboards draw them with nothing else to configure. The same helpers, name
// for name, and the same attributes; all three replay one set of golden vectors
// (pkg/observe/genai/testdata/sdk_vectors.json, src/genai.test.ts).
//
// ── A thin layer over @opentelemetry/api ─────────────────────────────────
//
// Every span starts on the global tracer provider, so whatever exports the
// app's other spans exports these: the NodeSDK (@opentelemetry/sdk-node), which
// reads the OTEL_* variables `forge obs init` prints, or the `./node` entry.
// The module imports @opentelemetry/api alone (no node: builtin, no SDK), so it
// runs on an edge runtime too. Its own subpath keeps it out of the browser
// barrel.
//
//   import * as genai from "@reliantlabs/forge-web-runtime/genai";
//
//   // The client also writes a chat span of its own; beside this one every call
//   // would count twice.
//   const client = new Anthropic({ openTelemetry: false });
//   const reply = await genai.inSpan(
//     genai.startChat({ provider: "anthropic", model }),
//     async (span) => {
//       const msg = await client.messages.create({ model, max_tokens: 1024, messages });
//       const u = msg.usage;
//       genai.setResponse(span, {
//         model: msg.model, id: msg.id, finishReasons: [msg.stop_reason ?? ""],
//         // Anthropic's input_tokens leaves out cache reads and writes; the
//         // conventions count them in.
//         usage: {
//           inputTokens: u.input_tokens + (u.cache_read_input_tokens ?? 0) + (u.cache_creation_input_tokens ?? 0),
//           outputTokens: u.output_tokens,
//           cacheReadInputTokens: u.cache_read_input_tokens ?? 0,
//           cacheCreationInputTokens: u.cache_creation_input_tokens ?? 0,
//         },
//       });
//       return msg;
//     },
//   );
//
// Each start* returns `{ ctx, span }`: the span, and the context its children
// start from (what it names — the workflow, run, node, agent — is in that
// context, so a chat span three levels down still answers "which workflow,
// which run, which node"). inSpan runs a function in that context and ends the
// span with its outcome; end() closes one by hand.
//
// ── Sampling ─────────────────────────────────────────────────────────────
//
// AI spans are never sampled away: every token total is a sum over them. Wrap
// the provider's sampler in keepSampler:
//
//   new NodeSDK({ sampler: genai.keepSampler(new ParentBasedSampler({ root: new AlwaysOnSampler() })) });
//
// ── Numbers ──────────────────────────────────────────────────────────────
//
// JavaScript has one number type, and an OTLP exporter sends an integral
// number as an int: a temperature of 1 arrives as an int, where Go and Python
// send 1.0. Readers accept either.
//
// ── Content ──────────────────────────────────────────────────────────────
//
// No helper records a prompt or a completion: a span carries metadata only
// (models, tokens, timings, tool names, errors).
import {
  type Attributes,
  type AttributeValue,
  type Context,
  context as contextApi,
  createContextKey,
  type Link,
  type Span,
  SpanKind,
  SpanStatusCode,
  trace,
  type TraceState,
} from "@opentelemetry/api";

// ── The attribute contract (attrs.go) ────────────────────────────────────
// Held to pkg/observe/genai/testdata/attrs.json, generated from attrs.go, by
// src/genai.test.ts. Every name is a public API: never renamed in place.

// Operation names (gen_ai.operation.name).
export const OP_CHAT = "chat";
export const OP_TEXT_COMPLETION = "text_completion";
export const OP_GENERATE_CONTENT = "generate_content";
export const OP_EMBEDDINGS = "embeddings";
export const OP_INVOKE_AGENT = "invoke_agent";
export const OP_CREATE_AGENT = "create_agent";
export const OP_EXECUTE_TOOL = "execute_tool";
/** One segment of a workflow run: forge's, the conventions have none yet. */
export const OP_INVOKE_WORKFLOW = "invoke_workflow";

// gen_ai.* attributes (OTel GenAI semantic conventions).
export const ATTR_OPERATION_NAME = "gen_ai.operation.name";
export const ATTR_PROVIDER_NAME = "gen_ai.provider.name";
/** The conventions' older name for ATTR_PROVIDER_NAME. Read, never emitted. */
export const ATTR_SYSTEM = "gen_ai.system";
export const ATTR_REQUEST_MODEL = "gen_ai.request.model";
export const ATTR_REQUEST_MAX_TOKENS = "gen_ai.request.max_tokens";
export const ATTR_REQUEST_TEMPERATURE = "gen_ai.request.temperature";
export const ATTR_REQUEST_STREAM = "gen_ai.request.stream";
export const ATTR_RESPONSE_MODEL = "gen_ai.response.model";
export const ATTR_RESPONSE_ID = "gen_ai.response.id";
export const ATTR_RESPONSE_FINISH_REASONS = "gen_ai.response.finish_reasons";
export const ATTR_USAGE_INPUT_TOKENS = "gen_ai.usage.input_tokens";
export const ATTR_USAGE_OUTPUT_TOKENS = "gen_ai.usage.output_tokens";
export const ATTR_USAGE_CACHE_READ_INPUT_TOKENS =
  "gen_ai.usage.cache_read.input_tokens";
/** An earlier draft's spelling. Read, never emitted. */
export const ATTR_USAGE_CACHE_READ_INPUT_TOKENS_LEGACY =
  "gen_ai.usage.cache_read_input_tokens";
export const ATTR_USAGE_CACHE_CREATION_INPUT_TOKENS =
  "gen_ai.usage.cache_creation.input_tokens";
/** An earlier draft's spelling. Read, never emitted. */
export const ATTR_USAGE_CACHE_CREATION_INPUT_TOKENS_LEGACY =
  "gen_ai.usage.cache_creation_input_tokens";
export const ATTR_USAGE_REASONING_OUTPUT_TOKENS =
  "gen_ai.usage.reasoning.output_tokens";
export const ATTR_AGENT_ID = "gen_ai.agent.id";
export const ATTR_AGENT_NAME = "gen_ai.agent.name";
export const ATTR_CONVERSATION_ID = "gen_ai.conversation.id";
export const ATTR_TOOL_NAME = "gen_ai.tool.name";
export const ATTR_TOOL_CALL_ID = "gen_ai.tool.call.id";
export const ATTR_TOOL_TYPE = "gen_ai.tool.type";
/** Tool arguments: content (tool I/O), never emitted by a helper. */
export const ATTR_TOOL_CALL_ARGUMENTS = "gen_ai.tool.call.arguments";
/** Tool result: content (tool I/O), never emitted by a helper. */
export const ATTR_TOOL_CALL_RESULT = "gen_ai.tool.call.result";
export const ATTR_RETRIES = "gen_ai.retries";
/** The class of a failure. ERROR_TYPE_CANCELED is a cancellation, never an error. */
export const ATTR_ERROR_TYPE = "error.type";

// Span events and their attributes.
export const EVENT_RETRY_WAIT = "gen_ai.retry_wait";
export const EVENT_FIRST_TOKEN = "gen_ai.first_token";
export const ATTR_RETRY_ATTEMPT = "attempt";
export const ATTR_HTTP_STATUS_CODE = "http.response.status_code";
export const ATTR_RETRY_REASON = "reason";
export const ATTR_RETRY_DELAY_MS = "delay_ms";

/** The ATTR_ERROR_TYPE of a cancelled call; its status stays unset. */
export const ERROR_TYPE_CANCELED = "canceled";

// forge.ai.* attributes: what the conventions do not name yet.
export const ATTR_WORKFLOW_NAME = "forge.ai.workflow.name";
export const ATTR_WORKFLOW_REF = "forge.ai.workflow.ref";
export const ATTR_WORKFLOW_TRIGGER = "forge.ai.workflow.trigger";
export const ATTR_RUN_ID = "forge.ai.run.id";
export const ATTR_ROOT_RUN_ID = "forge.ai.root_run_id";
export const ATTR_PARENT_RUN_ID = "forge.ai.parent_run_id";
export const ATTR_NODE_ID = "forge.ai.node.id";
export const ATTR_NODE_TYPE = "forge.ai.node.type";
export const ATTR_NODE_ITERATION = "forge.ai.node.iteration";
export const ATTR_TOOL_LOCATION = "forge.ai.tool.location";
/** A cost the provider or gateway REPORTED, in US dollars. Never an estimate. */
export const ATTR_COST_USD = "forge.ai.cost.usd";
/** The name Reliant reported ATTR_COST_USD under before forge named it. Read, never emitted. */
export const ATTR_COST_USD_RELIANT = "reliant.cost_usd";
/** The convention a span arrived in, stamped at ingest. Never emitted by a helper. */
export const ATTR_CONVENTION = "forge.ai.convention";
/** The span's content was captured, stamped at ingest. Never emitted by a helper. */
export const ATTR_CONTENT_CAPTURED = "forge.ai.content.captured";
/** A captured body was cut at max_attribute_bytes, stamped at ingest. Never emitted by a helper. */
export const ATTR_CONTENT_TRUNCATED = "forge.ai.content.truncated";

// The Forge Change a call ran under (a prompt shipped as a Change): put them on
// the scope with changeAttributes() so every span of the call can be cut by
// prompt variant.
export const ATTR_CHANGE_KEY = "forge.change.key";
export const ATTR_CHANGE_VARIANT = "forge.change.variant";
export const ATTR_CHANGE_RUN = "forge.change.run";

// Who a span is for. Opaque ids only, never an email.
export const ATTR_USER_ID = "user.id";
export const ATTR_ORG_ID = "org.id";

/** The instrumentation scope of the spans this module starts. */
export const TRACER_NAME = "@reliantlabs/forge-web-runtime/genai";

// ── Scope ────────────────────────────────────────────────────────────────

const SCOPE_KEY = createContextKey("forge genai scope");

/**
 * Returns `ctx` (the active context by default) whose AI spans carry `attrs`:
 * the caller's identity (ATTR_USER_ID, ATTR_ORG_ID) or anything else a
 * breakdown groups on. A later value for a key replaces an earlier one.
 */
export function withScope(
  attrs: Attributes,
  ctx: Context = contextApi.active(),
): Context {
  const keys = Object.keys(attrs);
  if (keys.length === 0) return ctx;
  const merged: Attributes = { ...scope(ctx) };
  for (const k of keys) {
    delete merged[k];
    merged[k] = attrs[k];
  }
  return ctx.setValue(SCOPE_KEY, Object.freeze(merged));
}

/**
 * The forge.change.* attributes of a call made under a Forge Change: its key,
 * the variant the caller got (the declared default's name when it got the
 * default) and the measured run that decided it. Empty values are left out.
 * Put them on the scope so every span of the call carries them:
 *
 *   const r = store.evaluate("support-system-prompt", { targetingKey: userId });
 *   const ctx = withScope(changeAttributes("support-system-prompt", r.variant || "v3", r.run));
 */
export function changeAttributes(
  key: string,
  variant?: string,
  run?: string,
): Attributes {
  const out: Attributes = {};
  if (key) out[ATTR_CHANGE_KEY] = key;
  if (variant) out[ATTR_CHANGE_VARIANT] = variant;
  if (run) out[ATTR_CHANGE_RUN] = run;
  return out;
}

/** The attributes withScope and the start helpers put in `ctx`. */
export function scope(
  ctx: Context = contextApi.active(),
): Readonly<Attributes> {
  return (ctx.getValue(SCOPE_KEY) as Attributes | undefined) ?? {};
}

// ── Spans ────────────────────────────────────────────────────────────────

/** A started span and the context its children start from. */
export interface Started {
  ctx: Context;
  span: Span;
}

/** What every descriptor may add. */
interface Extra {
  /** Extra attributes for this span alone. */
  attributes?: Attributes;
  /** Links, set at start so a sampler sees them. */
  links?: Link[];
}

function setIf(attrs: Attributes, key: string, v: string | undefined): void {
  if (v) attrs[key] = v;
}

function spanName(op: string, subject: string | undefined): string {
  return subject ? `${op} ${subject}` : op;
}

function tracer() {
  // Read at span time, so a span started before the provider was registered
  // still reports once it has.
  return trace.getTracer(TRACER_NAME);
}

function start(
  ctx: Context,
  name: string,
  kind: SpanKind,
  own: Attributes,
  scoped: Attributes,
  extra: Extra,
): Started {
  const sctx = withScope(scoped, ctx);
  // Everything at start, so a sampler (keepSampler) sees it. Later keys win:
  // the scope, then the span's own, then its extras.
  const attributes: Attributes = {
    ...scope(sctx),
    ...own,
    ...(extra.attributes ?? {}),
  };
  const span = tracer().startSpan(
    name,
    { kind, attributes, links: extra.links ?? [] },
    sctx,
  );
  return { ctx: trace.setSpan(sctx, span), span };
}

/** One model call. */
export interface Chat extends Extra {
  /** gen_ai.provider.name: "anthropic", "openai", or a gateway's own name. */
  provider?: string;
  /** The model asked for (gen_ai.request.model). */
  model?: string;
  /** OP_CHAT when empty; OP_TEXT_COMPLETION, OP_GENERATE_CONTENT or OP_EMBEDDINGS. */
  operation?: string;
  stream?: boolean;
  /** The requested output limit; 0 is unset. */
  maxTokens?: number;
  temperature?: number;
}

/** Opens the CLIENT span "chat <model>" for one model call. Record the response with setResponse. */
export function startChat(
  c: Chat,
  ctx: Context = contextApi.active(),
): Started {
  const op = c.operation || OP_CHAT;
  const own: Attributes = { [ATTR_OPERATION_NAME]: op };
  setIf(own, ATTR_PROVIDER_NAME, c.provider);
  setIf(own, ATTR_REQUEST_MODEL, c.model);
  if (c.stream) own[ATTR_REQUEST_STREAM] = true;
  if (c.maxTokens && c.maxTokens > 0)
    own[ATTR_REQUEST_MAX_TOKENS] = c.maxTokens;
  if (c.temperature !== undefined)
    own[ATTR_REQUEST_TEMPERATURE] = c.temperature;
  return start(ctx, spanName(op, c.model), SpanKind.CLIENT, own, {}, c);
}

/** One agent turn. */
export interface Agent extends Extra {
  /** gen_ai.agent.name: what a "by agent" breakdown groups on. */
  name?: string;
  id?: string;
  /** gen_ai.conversation.id, carried by every span under the turn. */
  conversationId?: string;
}

/** Opens the INTERNAL span "invoke_agent <name>". The calls under it carry the agent's name and the conversation. */
export function startAgent(
  a: Agent,
  ctx: Context = contextApi.active(),
): Started {
  const scoped: Attributes = {};
  setIf(scoped, ATTR_AGENT_NAME, a.name);
  setIf(scoped, ATTR_CONVERSATION_ID, a.conversationId);
  const own: Attributes = { [ATTR_OPERATION_NAME]: OP_INVOKE_AGENT };
  setIf(own, ATTR_AGENT_ID, a.id);
  return start(
    ctx,
    spanName(OP_INVOKE_AGENT, a.name),
    SpanKind.INTERNAL,
    own,
    scoped,
    a,
  );
}

/** One tool call. */
export interface Tool extends Extra {
  name?: string;
  /** The model's id for the call. */
  callId?: string;
  /** "function", "extension" or "datastore". */
  type?: string;
  /** Where the tool ran: "local", "daemon", "remote". */
  location?: string;
}

/** Opens the INTERNAL span "execute_tool <name>". An error outcome is a failed tool call. */
export function startTool(
  t: Tool,
  ctx: Context = contextApi.active(),
): Started {
  const own: Attributes = { [ATTR_OPERATION_NAME]: OP_EXECUTE_TOOL };
  setIf(own, ATTR_TOOL_NAME, t.name);
  setIf(own, ATTR_TOOL_CALL_ID, t.callId);
  setIf(own, ATTR_TOOL_TYPE, t.type);
  setIf(own, ATTR_TOOL_LOCATION, t.location);
  return start(
    ctx,
    spanName(OP_EXECUTE_TOOL, t.name),
    SpanKind.INTERNAL,
    own,
    {},
    t,
  );
}

/** One segment of a workflow run. */
export interface Workflow extends Extra {
  name?: string;
  /** The workflow's versioned reference (a path, a registry ref, a hash). */
  ref?: string;
  /** What started the run. */
  trigger?: string;
  /** Stable across every segment of the run. */
  runId?: string;
  /** Empty is runId (a top-level run). */
  rootRunId?: string;
  /** Empty on a top-level run. */
  parentRunId?: string;
}

/** Opens the INTERNAL span "invoke_workflow <name>" for one segment of a run. */
export function startWorkflow(
  w: Workflow,
  ctx: Context = contextApi.active(),
): Started {
  const scoped: Attributes = {};
  setIf(scoped, ATTR_WORKFLOW_NAME, w.name);
  setIf(scoped, ATTR_RUN_ID, w.runId);
  setIf(scoped, ATTR_ROOT_RUN_ID, w.rootRunId || w.runId);
  const own: Attributes = { [ATTR_OPERATION_NAME]: OP_INVOKE_WORKFLOW };
  setIf(own, ATTR_WORKFLOW_REF, w.ref);
  setIf(own, ATTR_WORKFLOW_TRIGGER, w.trigger);
  setIf(own, ATTR_PARENT_RUN_ID, w.parentRunId);
  return start(
    ctx,
    spanName(OP_INVOKE_WORKFLOW, w.name),
    SpanKind.INTERNAL,
    own,
    scoped,
    w,
  );
}

/** One execution of a workflow node. */
export interface Node extends Extra {
  id?: string;
  type?: string;
  /** The node's execution count in the run, from 0. */
  iteration?: number;
}

/** Opens the INTERNAL span "workflow.node <id>". Every span under it carries the node's id. */
export function startNode(
  n: Node,
  ctx: Context = contextApi.active(),
): Started {
  const scoped: Attributes = {};
  setIf(scoped, ATTR_NODE_ID, n.id);
  const own: Attributes = {};
  setIf(own, ATTR_NODE_TYPE, n.type);
  own[ATTR_NODE_ITERATION] = n.iteration ?? 0;
  return start(
    ctx,
    spanName("workflow.node", n.id),
    SpanKind.INTERNAL,
    own,
    scoped,
    n,
  );
}

/** A call's token usage. A zero field is not recorded, except input and output, which always are. */
export interface Usage {
  /** Every prompt token, cache reads and writes included. */
  inputTokens?: number;
  /** Every completion token, reasoning included. */
  outputTokens?: number;
  cacheReadInputTokens?: number;
  cacheCreationInputTokens?: number;
  reasoningOutputTokens?: number;
}

/** Records `u` on `span`. */
export function setUsage(span: Span, u: Usage): void {
  const attrs: Attributes = {
    [ATTR_USAGE_INPUT_TOKENS]: u.inputTokens ?? 0,
    [ATTR_USAGE_OUTPUT_TOKENS]: u.outputTokens ?? 0,
  };
  if (u.cacheReadInputTokens && u.cacheReadInputTokens > 0)
    attrs[ATTR_USAGE_CACHE_READ_INPUT_TOKENS] = u.cacheReadInputTokens;
  if (u.cacheCreationInputTokens && u.cacheCreationInputTokens > 0)
    attrs[ATTR_USAGE_CACHE_CREATION_INPUT_TOKENS] = u.cacheCreationInputTokens;
  if (u.reasoningOutputTokens && u.reasoningOutputTokens > 0)
    attrs[ATTR_USAGE_REASONING_OUTPUT_TOKENS] = u.reasoningOutputTokens;
  span.setAttributes(attrs);
}

/** What a model call returned. */
export interface Response {
  /** The model that served the call. */
  model?: string;
  /** The provider's response id. */
  id?: string;
  /** Why the model stopped, one per choice. */
  finishReasons?: string[];
  usage?: Usage;
  /** The cost the provider or gateway REPORTED; undefined when none. Never an estimate. */
  costUsd?: number;
  /** How many times the call was retried before this response. */
  retries?: number;
}

/** Records `r` on a chat span. */
export function setResponse(span: Span, r: Response): void {
  const attrs: Attributes = {};
  setIf(attrs, ATTR_RESPONSE_MODEL, r.model);
  setIf(attrs, ATTR_RESPONSE_ID, r.id);
  if (r.finishReasons && r.finishReasons.length > 0)
    attrs[ATTR_RESPONSE_FINISH_REASONS] = [...r.finishReasons];
  if (r.costUsd !== undefined) attrs[ATTR_COST_USD] = r.costUsd;
  if (r.retries && r.retries > 0) attrs[ATTR_RETRIES] = r.retries;
  if (Object.keys(attrs).length > 0) span.setAttributes(attrs);
  setUsage(span, r.usage ?? {});
}

/** Records EVENT_FIRST_TOKEN on a streamed chat span: the span's start to it is the time to first token. */
export function firstToken(span: Span): void {
  span.addEvent(EVENT_FIRST_TOKEN);
}

/** One backoff before a retried call. */
export interface Retry {
  /** The attempt about to be retried, from 1. */
  attempt: number;
  /** The HTTP status that caused it; 0 or absent when none. */
  statusCode?: number;
  /** The cause in words ("rate_limit", "overloaded"). */
  reason?: string;
  /** The backoff, in milliseconds. */
  delayMs?: number;
}

/** Records EVENT_RETRY_WAIT on a chat span, once per backoff. Record the total with Response.retries. */
export function retryWait(span: Span, r: Retry): void {
  const attrs: Attributes = {
    [ATTR_RETRY_ATTEMPT]: r.attempt,
    [ATTR_RETRY_DELAY_MS]: Math.trunc(r.delayMs ?? 0),
  };
  if (r.statusCode) attrs[ATTR_HTTP_STATUS_CODE] = r.statusCode;
  setIf(attrs, ATTR_RETRY_REASON, r.reason);
  span.addEvent(EVENT_RETRY_WAIT, attrs);
}

/**
 * `err`'s error.type: ERROR_TYPE_CANCELED for an AbortError (an aborted
 * fetch or AbortSignal), "timeout" for a TimeoutError (AbortSignal.timeout),
 * else the error's name or class.
 */
export function errorType(err: unknown): string {
  if (err === undefined || err === null) return "";
  if (typeof err === "object") {
    const name = (err as { name?: unknown }).name;
    if (name === "AbortError") return ERROR_TYPE_CANCELED;
    if (name === "TimeoutError") return "timeout";
    if (typeof name === "string" && name !== "" && name !== "Error")
      return name;
    const ctor = (err as { constructor?: { name?: unknown } }).constructor
      ?.name;
    if (typeof ctor === "string" && ctor !== "" && ctor !== "Object")
      return ctor;
    return "Error";
  }
  return typeof err;
}

/**
 * Closes `span` with `err`'s outcome: undefined is success; a cancellation
 * records error.type=canceled and leaves the status unset, because a cancelled
 * call did not fail; anything else records its error.type and an error status.
 */
export function end(span: Span, err?: unknown): void {
  endWithErrorType(span, err, "");
}

/**
 * end with the error's class named by the caller (a provider's "rate_limit",
 * an HTTP status), for errors whose type says too little. An empty type is
 * errorType(err).
 */
export function endWithErrorType(span: Span, err: unknown, type: string): void {
  try {
    if (err === undefined || err === null) return;
    const et = type || errorType(err);
    span.setAttribute(ATTR_ERROR_TYPE, et);
    if (et === ERROR_TYPE_CANCELED) return;
    if (err instanceof Error) {
      span.recordException(err);
      span.setStatus({ code: SpanStatusCode.ERROR, message: err.message });
    } else {
      span.recordException(String(err));
      span.setStatus({ code: SpanStatusCode.ERROR, message: String(err) });
    }
  } finally {
    span.end();
  }
}

/**
 * Runs `fn` in the started span's context and ends the span with its outcome:
 * a returned value or resolved promise is success, a throw or rejection is
 * end(span, err) and is rethrown.
 *
 *   await genai.inSpan(genai.startTool({ name: "grep" }), () => grep(pattern));
 */
export function inSpan<T>(started: Started, fn: (span: Span) => T): T {
  let result: T;
  try {
    result = contextApi.with(started.ctx, fn, undefined, started.span);
  } catch (err) {
    end(started.span, err);
    throw err;
  }
  if (
    result !== null &&
    typeof result === "object" &&
    typeof (result as { then?: unknown }).then === "function"
  ) {
    return (result as unknown as PromiseLike<unknown>).then(
      (v) => {
        end(started.span);
        return v;
      },
      (err: unknown) => {
        end(started.span, err);
        throw err;
      },
    ) as T;
  }
  end(started.span);
  return result;
}

// ── Sampling ─────────────────────────────────────────────────────────────

/**
 * Whether a span that starts with `attrs` is an AI span: it carries
 * gen_ai.operation.name or any forge.ai.* attribute (a workflow node carries
 * no operation, but a run's tree needs it).
 */
export function isAISpan(attrs: Attributes | undefined): boolean {
  if (!attrs) return false;
  for (const k of Object.keys(attrs)) {
    if (k === ATTR_OPERATION_NAME || k.startsWith("forge.ai.")) return true;
  }
  return false;
}

/** A sampling decision: SamplingDecision in @opentelemetry/sdk-trace-base. */
export type SamplingDecision = 0 | 1 | 2;

/** SamplingResult in @opentelemetry/sdk-trace-base. */
export interface SamplingResult {
  decision: SamplingDecision;
  attributes?: Readonly<Attributes>;
  traceState?: TraceState;
}

/**
 * The Sampler of @opentelemetry/sdk-trace-base, declared here so the module
 * needs no SDK: any SDK sampler is one, and keepSampler's result is one.
 */
export interface Sampler {
  shouldSample(
    context: Context,
    traceId: string,
    spanName: string,
    spanKind: SpanKind,
    attributes: Attributes,
    links: Link[],
  ): SamplingResult;
  toString(): string;
}

/** SamplingDecision.RECORD_AND_SAMPLED. */
const RECORD_AND_SAMPLED = 2;

/**
 * A sampler that records and samples every AI span (isAISpan over its start
 * attributes) and leaves every other span to `base`. Token totals are sums
 * over AI spans, so a sampled-away call is a missing cost. A kept AI span
 * under an unsampled parent is exported without that parent.
 */
export function keepSampler(base: Sampler): Sampler {
  return {
    shouldSample(ctx, traceId, name, kind, attributes, links) {
      if (isAISpan(attributes)) {
        return {
          decision: RECORD_AND_SAMPLED,
          traceState: trace.getSpanContext(ctx)?.traceState,
        };
      }
      return base.shouldSample(ctx, traceId, name, kind, attributes, links);
    },
    toString() {
      return `KeepGenAI{${base.toString()}}`;
    },
  };
}

export type { AttributeValue };
