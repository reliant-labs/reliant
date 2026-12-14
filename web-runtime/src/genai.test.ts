// Part of @reliantlabs/forge-web-runtime — the web twin of forge/pkg.
//
// The GenAI helpers against forge/pkg/observe/genai's golden vectors
// (testdata/sdk_vectors.json), which the Go package's tests and the Python
// package's tests replay too: a vector all three pass is a span the twins
// agree on, name, kind, parent, attributes (with types), events and status.
// The constants are held to testdata/attrs.json, generated from attrs.go.
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";

import {
  type Attributes,
  type AttributeValue,
  type Context,
  context as contextApi,
  ROOT_CONTEXT,
  type Span,
  SpanKind,
  SpanStatusCode,
  trace,
} from "@opentelemetry/api";
import { AsyncLocalStorageContextManager } from "@opentelemetry/context-async-hooks";
import {
  AlwaysOffSampler,
  BasicTracerProvider,
  InMemorySpanExporter,
  ParentBasedSampler,
  type ReadableSpan,
  type Sampler as SDKSampler,
  SimpleSpanProcessor,
} from "@opentelemetry/sdk-trace-base";
import { afterEach, describe, expect, it } from "vitest";

import * as genai from "./genai.js";

const testdata = resolve(
  dirname(fileURLToPath(import.meta.url)),
  "../../pkg/observe/genai/testdata",
);
const load = (name: string) =>
  JSON.parse(readFileSync(resolve(testdata, name), "utf8"));

type Typed =
  | { string: string }
  | { int: number }
  | { double: number }
  | { bool: boolean }
  | { string_array: string[] };
type TypedAttrs = Record<string, Typed>;

interface Step {
  do: string;
  as?: string;
  in?: string;
  span?: string;
  args?: Record<string, unknown> & {
    attributes?: TypedAttrs;
    usage?: Record<string, number>;
  };
  attributes?: TypedAttrs;
  error?: { kind: string; message?: string; error_type?: string };
}

interface WantSpan {
  name: string;
  kind: string;
  parent: string | null;
  attributes: TypedAttrs;
  events: { name: string; attributes?: TypedAttrs }[];
  status: { code: string; description?: string };
}

interface Case {
  name: string;
  sampler?: string;
  steps: Step[];
  want: { spans: Record<string, WantSpan>; dropped?: string[] };
}

const vectors = load("sdk_vectors.json") as { cases: Case[] };
const contract = load("attrs.json") as {
  go: string;
  name: string;
  value: string;
  emitted: boolean;
}[];

function valueOf(t: Typed): AttributeValue {
  return Object.values(t)[0] as AttributeValue;
}

function attrsOf(t: TypedAttrs | undefined): Attributes {
  const out: Attributes = {};
  for (const [k, v] of Object.entries(t ?? {})) out[k] = valueOf(v);
  return out;
}

/** An exported value in the vectors' typed form, as an OTLP exporter types it. */
function typed(v: unknown): Typed | { unsupported: string } {
  if (typeof v === "string") return { string: v };
  if (typeof v === "boolean") return { bool: v };
  if (typeof v === "number")
    return Number.isInteger(v) ? { int: v } : { double: v };
  if (Array.isArray(v) && v.every((x) => typeof x === "string"))
    return { string_array: [...v] };
  return { unsupported: String(v) };
}

function typedAttrs(a: Attributes | undefined): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(a ?? {})) out[k] = typed(v);
  return out;
}

/** snake_case vector args → the TS descriptor's camelCase. */
function camel(args: Record<string, unknown> = {}): Record<string, unknown> {
  const out: Record<string, unknown> = {};
  for (const [k, v] of Object.entries(args)) {
    out[k.replace(/_([a-z])/g, (_, c: string) => c.toUpperCase())] = v;
  }
  return out;
}

function errorFor(e: NonNullable<Step["error"]>): unknown {
  switch (e.kind) {
    case "canceled":
      return new DOMException("aborted", "AbortError");
    case "timeout":
      return new DOMException("timed out", "TimeoutError");
    case "error":
      return new Error(e.message);
  }
  throw new Error(`unknown error kind ${e.kind}`);
}

const starts: Record<string, (d: never, ctx: Context) => genai.Started> = {
  start_workflow: genai.startWorkflow,
  start_node: genai.startNode,
  start_agent: genai.startAgent,
  start_chat: genai.startChat,
  start_tool: genai.startTool,
};

function replay(c: Case): Record<string, Span> {
  const ctxs: Record<string, Context> = {};
  const spans: Record<string, Span> = {};
  const ctxIn = (s: Step) => (s.in ? ctxs[s.in]! : ROOT_CONTEXT);
  const spanOf = (s: Step) => spans[s.span!]!;
  for (const s of c.steps) {
    const args = camel(s.args);
    if (s.args?.attributes) args.attributes = attrsOf(s.args.attributes);
    if (s.do === "scope") {
      ctxs[s.as!] = genai.withScope(attrsOf(s.attributes), ctxIn(s));
    } else if (s.do in starts) {
      const { ctx, span } = starts[s.do]!(args as never, ctxIn(s));
      ctxs[s.as!] = ctx;
      spans[s.as!] = span;
    } else if (s.do === "start_plain") {
      const span = trace
        .getTracer("plain")
        .startSpan(args.name as string, {}, ctxIn(s));
      ctxs[s.as!] = trace.setSpan(ctxIn(s), span);
      spans[s.as!] = span;
    } else if (s.do === "set_usage") {
      genai.setUsage(spanOf(s), args);
    } else if (s.do === "set_response") {
      genai.setResponse(spanOf(s), {
        ...args,
        usage: s.args?.usage ? camel(s.args.usage) : undefined,
      });
    } else if (s.do === "first_token") {
      genai.firstToken(spanOf(s));
    } else if (s.do === "retry_wait") {
      genai.retryWait(spanOf(s), args as unknown as genai.Retry);
    } else if (s.do === "end") {
      if (s.error)
        genai.endWithErrorType(
          spanOf(s),
          errorFor(s.error),
          s.error.error_type ?? "",
        );
      else genai.end(spanOf(s));
    } else {
      throw new Error(`unknown step ${s.do}`);
    }
  }
  return spans;
}

const kinds: Record<number, string> = {
  [SpanKind.INTERNAL]: "internal",
  [SpanKind.CLIENT]: "client",
  [SpanKind.SERVER]: "server",
};
const codes: Record<number, string> = {
  [SpanStatusCode.UNSET]: "unset",
  [SpanStatusCode.ERROR]: "error",
  [SpanStatusCode.OK]: "ok",
};

let provider: BasicTracerProvider | undefined;

function install(sampler?: SDKSampler): InMemorySpanExporter {
  const exporter = new InMemorySpanExporter();
  provider = new BasicTracerProvider({
    sampler,
    spanProcessors: [new SimpleSpanProcessor(exporter)],
  });
  trace.setGlobalTracerProvider(provider);
  return exporter;
}

afterEach(async () => {
  trace.disable();
  contextApi.disable();
  await provider?.shutdown();
  provider = undefined;
});

describe("golden vectors", () => {
  for (const c of vectors.cases) {
    it(c.name, () => {
      let sampler: SDKSampler | undefined;
      if (c.sampler === "keep_never")
        sampler = genai.keepSampler(new AlwaysOffSampler());
      else if (c.sampler) throw new Error(`unknown sampler ${c.sampler}`);
      const exporter = install(sampler);
      const started = replay(c);

      const ended = new Map<string, ReadableSpan>();
      for (const s of exporter.getFinishedSpans())
        ended.set(s.spanContext().spanId, s);
      const stepOf = new Map<string, string>();
      for (const [step, sp] of Object.entries(started))
        stepOf.set(sp.spanContext().spanId, step);

      for (const step of c.want.dropped ?? []) {
        expect(
          ended.has(started[step]!.spanContext().spanId),
          `${step} was exported`,
        ).toBe(false);
      }
      expect(ended.size).toBe(Object.keys(c.want.spans).length);
      for (const [step, want] of Object.entries(c.want.spans)) {
        const got = ended.get(started[step]!.spanContext().spanId);
        expect(got, `span ${step} was not exported`).toBeDefined();
        expect(got!.name, step).toBe(want.name);
        expect(kinds[got!.kind], step).toBe(want.kind);
        const parentId = got!.parentSpanContext?.spanId;
        expect(
          parentId ? (stepOf.get(parentId) ?? "<unknown>") : null,
          step,
        ).toBe(want.parent);
        expect(typedAttrs(got!.attributes), step).toEqual(want.attributes);
        expect(
          got!.events.map((e) => e.name),
          step,
        ).toEqual(want.events.map((e) => e.name));
        want.events.forEach((we, i) => {
          if (we.attributes)
            expect(
              typedAttrs(got!.events[i]!.attributes),
              `${step}: ${we.name}`,
            ).toEqual(we.attributes);
        });
        expect(codes[got!.status.code], step).toBe(want.status.code);
        if (want.status.description !== undefined)
          expect(got!.status.message, step).toBe(want.status.description);
      }
    });
  }
});

describe("the attribute contract", () => {
  const exported = genai as unknown as Record<string, unknown>;

  it("has every attrs.go constant, with its value", () => {
    for (const e of contract) {
      expect(exported[e.name], `${e.go} (${e.value}) as ${e.name}`).toBe(
        e.value,
      );
    }
  });

  it("has nothing attrs.go lacks", () => {
    const names = new Set(contract.map((e) => e.name));
    const extra = Object.keys(exported).filter(
      (k) => /^(ATTR|OP|EVENT|ERROR_TYPE)_/.test(k) && !names.has(k),
    );
    expect(extra).toEqual([]);
  });
});

describe("inSpan", () => {
  it("runs in the span's context, nests, and ends with the outcome", async () => {
    contextApi.setGlobalContextManager(
      new AsyncLocalStorageContextManager().enable(),
    );
    const exporter = install();
    const out = await genai.inSpan(
      genai.startAgent({ name: "triager" }),
      async () => {
        await genai.inSpan(
          genai.startChat({ provider: "openai", model: "gpt-5" }),
          async (span) => {
            await Promise.resolve();
            genai.setResponse(span, {
              usage: { inputTokens: 1, outputTokens: 2 },
            });
          },
        );
        await expect(
          genai.inSpan(genai.startTool({ name: "grep" }), async () => {
            throw new TypeError("bad pattern");
          }),
        ).rejects.toThrow("bad pattern");
        return 42;
      },
    );
    expect(out).toBe(42);
    const by = (n: string) =>
      exporter.getFinishedSpans().find((s) => s.name === n)!;
    const agent = by("invoke_agent triager");
    expect(by("chat gpt-5").parentSpanContext?.spanId).toBe(
      agent.spanContext().spanId,
    );
    expect(by("chat gpt-5").attributes[genai.ATTR_AGENT_NAME]).toBe("triager");
    const tool = by("execute_tool grep");
    expect(tool.parentSpanContext?.spanId).toBe(agent.spanContext().spanId);
    expect(tool.attributes[genai.ATTR_ERROR_TYPE]).toBe("TypeError");
    expect(tool.status.code).toBe(SpanStatusCode.ERROR);
  });

  it("ends a synchronous span, and a throw", () => {
    const exporter = install();
    expect(genai.inSpan(genai.startTool({ name: "add" }), () => 3)).toBe(3);
    expect(() =>
      genai.inSpan(genai.startTool({ name: "boom" }), () => {
        throw new Error("x");
      }),
    ).toThrow("x");
    expect(
      exporter.getFinishedSpans().map((s) => [s.name, s.status.code]),
    ).toEqual([
      ["execute_tool add", SpanStatusCode.UNSET],
      ["execute_tool boom", SpanStatusCode.ERROR],
    ]);
  });
});

describe("errorType", () => {
  it("classifies cancellations, timeouts and classes", () => {
    class RateLimited extends Error {}
    expect(genai.errorType(undefined)).toBe("");
    expect(genai.errorType(new DOMException("", "AbortError"))).toBe(
      "canceled",
    );
    expect(genai.errorType(new DOMException("", "TimeoutError"))).toBe(
      "timeout",
    );
    expect(genai.errorType(new TypeError("x"))).toBe("TypeError");
    expect(genai.errorType(new RateLimited("x"))).toBe("RateLimited");
    expect(genai.errorType("oops")).toBe("string");
  });
});

describe("keepSampler", () => {
  it("is an SDK sampler and names its base", () => {
    const s: SDKSampler = genai.keepSampler(
      new ParentBasedSampler({ root: new AlwaysOffSampler() }),
    );
    expect(s.toString()).toBe(
      "KeepGenAI{ParentBased{root=AlwaysOffSampler, remoteParentSampled=AlwaysOnSampler, remoteParentNotSampled=AlwaysOffSampler, localParentSampled=AlwaysOnSampler, localParentNotSampled=AlwaysOffSampler}}",
    );
  });
});

describe("changeAttributes", () => {
  it("names the change's key, variant and run, leaving out empty values", () => {
    expect(
      genai.changeAttributes("support-system-prompt", "v4", "run-7"),
    ).toEqual({
      [genai.ATTR_CHANGE_KEY]: "support-system-prompt",
      [genai.ATTR_CHANGE_VARIANT]: "v4",
      [genai.ATTR_CHANGE_RUN]: "run-7",
    });
    expect(genai.changeAttributes("k", "v")).toEqual({
      "forge.change.key": "k",
      "forge.change.variant": "v",
    });
    expect(genai.changeAttributes("k", "", "")).toEqual({
      "forge.change.key": "k",
    });
  });
});
