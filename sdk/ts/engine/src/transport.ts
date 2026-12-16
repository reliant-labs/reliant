// The Connect transport every Engine call runs over. It is fetch-based
// (@connectrpc/connect-web's Connect protocol over JSON), so the same code runs
// in Node 18+, edge runtimes (Cloudflare Workers, Vercel Edge, Deno, Bun) and
// the browser, unary calls and the run event stream alike.

import type { Interceptor, Transport } from "@connectrpc/connect";
import { createConnectTransport } from "@connectrpc/connect-web";
import { ENGINE_SDK_CLIENT_ID, RELIANT_CLIENT_HEADER } from "./version.js";

/** A credential, or a function returning one (for a token you refresh). */
export type Credential = string | (() => string | Promise<string>);

export interface TransportOptions {
  baseUrl: string;
  credential: Credential | undefined;
  fetch?: typeof globalThis.fetch;
  transport?: Transport;
  interceptors?: Interceptor[];
}

export function createEngineTransport(options: TransportOptions): Transport {
  if (options.transport) return options.transport;
  return createConnectTransport({
    baseUrl: options.baseUrl,
    // Looked up on every call, not captured at construction: a host (or a
    // test) that installs its fetch later is still the one used.
    fetch: (input, init) => (options.fetch ?? globalThis.fetch)(input, init),
    interceptors: [...engineInterceptors(options.credential), ...(options.interceptors ?? [])],
  });
}

/** The SDK's stages: name the client, then authenticate. */
export function engineInterceptors(credential: Credential | undefined): Interceptor[] {
  return [
    (next) => async (req) => {
      if (!req.header.has(RELIANT_CLIENT_HEADER)) req.header.set(RELIANT_CLIENT_HEADER, ENGINE_SDK_CLIENT_ID);
      return next(req);
    },
    (next) => async (req) => {
      const token = await resolveCredential(credential);
      if (token && !req.header.has("Authorization")) req.header.set("Authorization", `Bearer ${token}`);
      return next(req);
    },
  ];
}

async function resolveCredential(credential: Credential | undefined): Promise<string | undefined> {
  if (credential === undefined) return undefined;
  return typeof credential === "function" ? await credential() : credential;
}

/**
 * Whether this code runs in a web page: a window with a document. Node, Deno
 * 2, Bun and the edge runtimes (workers have no `document`) are not.
 */
export function isBrowser(): boolean {
  const g = globalThis as { window?: unknown; document?: unknown };
  return typeof g.window !== "undefined" && typeof g.document !== "undefined";
}
