// Copyright (c) 2026 Reliant Labs

/**
 * The wire under the group console's write tests (groupReview.writes.*.test.tsx):
 * every RPC the console sends, as the transport received it, so a test asserts
 * the exact request a write makes (which app, which environment id, which
 * name) rather than what a picker shows.
 *
 * Each test file routes the fixture preview's transport through it:
 *
 *   vi.mock("@/lib/connect", async (o) => (await import("./groupWrites")).recordingConnect(await o()));
 *
 * Writes are refused by the fixture pack (SHOP_SERVE is read-only), so a test
 * answers the ones its flow needs with `answer(...)`; any other write still
 * reaches the transport, is recorded, and is refused.
 *
 * A request carrying a set's synthetic environment id (`appset:<name>`,
 * hooks/appSet.tsx) is refused and remembered: `expectNoSyntheticIds()` fails
 * the test on any, read or write.
 */

import { create, isMessage, toJson, type DescMessage, type DescMethod, type MessageInitShape } from "@bufbuild/protobuf";
import { Code, ConnectError, type Transport } from "@connectrpc/connect";
import { expect } from "vitest";

export interface Sent {
  /** `Service/Method`, the service's short name (`DeployService/Promote`). */
  rpc: string;
  /** The request as JSON (proto field names in camelCase, as toJson writes them). */
  body: Record<string, unknown>;
}

type Answerer = (body: Record<string, unknown>) => MessageInitShape<DescMessage> | Error;

const sent: Sent[] = [];
const synthetic: Sent[] = [];
const answers = new Map<string, Answerer>();

const rpcOf = (method: DescMethod) => `${method.parent.name}/${method.name}`;

function jsonOf(method: DescMethod, input: unknown): Record<string, unknown> {
  try {
    const message = isMessage(input) ? input : create(method.input, input as never);
    return toJson(method.input, message as never, { alwaysEmitImplicit: false }) as Record<string, unknown>;
  } catch {
    return JSON.parse(JSON.stringify(input ?? {}, (_k, v) => (typeof v === "bigint" ? v.toString() : v))) as Record<string, unknown>;
  }
}

function note(method: DescMethod, input: unknown): Sent {
  const entry = { rpc: rpcOf(method), body: jsonOf(method, input) };
  sent.push(entry);
  if (JSON.stringify(entry.body).includes("appset:")) synthetic.push(entry);
  return entry;
}

function wrap(inner: Transport): Transport {
  return {
    async unary(method, signal, timeoutMs, header, input, contextValues) {
      const entry = note(method, input);
      if (synthetic.includes(entry)) throw new ConnectError(`synthetic environment id sent to ${entry.rpc}`, Code.InvalidArgument);
      const answerer = answers.get(entry.rpc);
      if (answerer) {
        const answer = answerer(entry.body);
        if (answer instanceof Error) throw answer;
        return { stream: false, service: method.parent, method, header: new Headers(), message: create(method.output, answer as never), trailer: new Headers() } as never;
      }
      return inner.unary(method, signal, timeoutMs, header, input, contextValues);
    },
    async stream(method, signal, timeoutMs, header, input, contextValues) {
      const recorded = (async function* () {
        for await (const message of input) {
          const entry = note(method, message);
          if (synthetic.includes(entry)) throw new ConnectError(`synthetic environment id sent to ${entry.rpc}`, Code.InvalidArgument);
          yield message;
        }
      })();
      return inner.stream(method, signal, timeoutMs, header, recorded, contextValues);
    },
  };
}

/** lib/connect.ts with its test seam recording (module comment). */
export function recordingConnect<M extends { setTransport: (t: Transport | null) => () => void }>(actual: M): M {
  return { ...actual, setTransport: (t: Transport | null) => actual.setTransport(t ? wrap(t) : t) };
}

/** Answer `rpc` (`Service/Method`) with `respond(request)`; an Error is thrown as the RPC's failure. */
export function answer(rpc: string, respond: Answerer = () => ({})): void {
  answers.set(rpc, respond);
}

/** Every request to `rpc` so far, oldest first. */
export function sentTo(rpc: string): Record<string, unknown>[] {
  return sent.filter((entry) => entry.rpc === rpc).map((entry) => entry.body);
}

/** Every RPC sent so far, as `Service/Method`. */
export function rpcsSent(): string[] {
  return sent.map((entry) => entry.rpc);
}

/** Forget what was sent and answered: call in beforeEach. */
export function resetWire(): void {
  sent.length = 0;
  synthetic.length = 0;
  answers.clear();
}

/** No request so far carried a synthetic `appset:` environment id: call in afterEach. */
export function expectNoSyntheticIds(): void {
  expect(synthetic.map((entry) => `${entry.rpc} ${JSON.stringify(entry.body)}`)).toEqual([]);
}
