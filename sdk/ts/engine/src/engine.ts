// The Engine client: one object per credential, its resources hung off it.

import type { Interceptor, Transport } from "@connectrpc/connect";
import { ApprovalsClient } from "./approvals.js";
import { EndUsersClient } from "./end-users.js";
import { resolveRetry, type RetryOptions } from "./retry.js";
import { RunsClient } from "./runs.js";
import { createEngineTransport, isBrowser, type Credential } from "./transport.js";
import { UsageClient } from "./usage.js";
import { WebhookEndpointsClient } from "./webhook-endpoints.js";
import { WorkflowsClient } from "./workflows.js";

/** Where Reliant's API is served. */
export const DEFAULT_BASE_URL = "https://api.reliantapi.com";

export interface EngineOptions {
  /**
   * Your app key: a service account's `rlat_` key. It acts for your whole
   * organization, so it belongs on your backend only. In a browser, use
   * `sessionToken`. A function is called on every request (for a key you
   * load from a secret store).
   */
  apiKey?: Credential;
  /**
   * An end-user session token (`engine.endUsers.createSessionToken`, minted on
   * your backend): what a browser uses. It reaches only its end user's runs,
   * with only its scopes. A function is called on every request, so it can
   * return a refreshed token.
   */
  sessionToken?: Credential;
  /** Default https://api.reliantapi.com. */
  baseUrl?: string;
  /** The fetch to call; default the global one. */
  fetch?: typeof globalThis.fetch;
  /**
   * How calls that are safe to repeat are retried (see RetryOptions), or
   * false for never.
   */
  retry?: RetryOptions | false;
  /** Interceptors run after the SDK's own (client header, auth). */
  interceptors?: Interceptor[];
  /**
   * A Connect transport to use as is, instead of the SDK's fetch transport:
   * `credential`, `fetch`, `baseUrl` and `interceptors` then do not apply.
   */
  transport?: Transport;
  /**
   * Silences the warning an app key in a browser prints. Only for a page that
   * is itself private (an internal admin tool on your own network).
   */
  dangerouslyAllowBrowser?: boolean;
}

let warnedBrowserKey = false;

/**
 * Reliant Engine's client.
 *
 *     const engine = new Engine({ apiKey: process.env.RELIANT_ENGINE_KEY });
 *     const run = await engine.runs.start({ workflow: "triage", endUser: "cust_8812" });
 *     for await (const ev of engine.runs.events(run.id)) console.log(ev.type);
 */
export class Engine {
  /** Start, read, cancel and follow runs. */
  readonly runs: RunsClient;
  /** Publish and manage your workflow catalog. App key only. */
  readonly workflows: WorkflowsClient;
  /** Your end users and their session tokens. App key only. */
  readonly endUsers: EndUsersClient;
  /** Where run events are delivered as webhooks. App key only. */
  readonly webhookEndpoints: WebhookEndpointsClient;
  /** What your runs cost. App key with billing:read only. */
  readonly usage: UsageClient;
  /**
   * What your runs wait on a person for. The app key lists them; deciding and
   * answering take your end user's session token.
   */
  readonly approvals: ApprovalsClient;

  constructor(options: EngineOptions = {}) {
    if (options.apiKey !== undefined && options.sessionToken !== undefined) {
      throw new TypeError("give an Engine either an apiKey or a sessionToken, not both");
    }
    if (options.apiKey !== undefined && isBrowser() && !options.dangerouslyAllowBrowser && !warnedBrowserKey) {
      warnedBrowserKey = true;
      console.warn(
        "@reliantlabs/engine: an app key (apiKey) is being used in a browser. " +
          "Anyone who loads this page can read it and act as your whole organization: " +
          "start runs, publish workflows, mint tokens for any end user. " +
          "Keep the app key on your backend and give the browser an end-user session token " +
          "(engine.endUsers.createSessionToken) via `new Engine({ sessionToken })`. " +
          "Rotate this key if it has shipped to users.",
      );
    }
    const transport = createEngineTransport({
      baseUrl: options.baseUrl ?? DEFAULT_BASE_URL,
      credential: options.apiKey ?? options.sessionToken,
      fetch: options.fetch,
      transport: options.transport,
      interceptors: options.interceptors,
    });
    const ctx = { retry: resolveRetry(options.retry) };
    this.runs = new RunsClient(transport, ctx);
    this.workflows = new WorkflowsClient(transport, ctx);
    this.endUsers = new EndUsersClient(transport, ctx);
    this.webhookEndpoints = new WebhookEndpointsClient(transport, ctx);
    this.usage = new UsageClient(transport, ctx);
    this.approvals = new ApprovalsClient(transport, ctx);
  }
}

/** For tests: forget that the browser-key warning was printed. */
export function resetBrowserKeyWarning(): void {
  warnedBrowserKey = false;
}
