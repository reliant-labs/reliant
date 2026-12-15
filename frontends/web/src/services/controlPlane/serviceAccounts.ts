// Copyright (c) 2026 Reliant Labs

/**
 * An org's Reliant Engine APPS and their app keys: control-plane's
 * `controlplane.v1.ServiceAccountService` (reliant
 * dev-docs/design/reliant-engine.md §4.1, D2). An app is a service account, a
 * member of exactly one org that never signs in; a key is an `rlat_` access
 * token acting as it, whose plaintext is returned exactly once (create and
 * rotate). Every rpc is a person's in the browser, needs the org admin role,
 * and is refused unless the org holds the `service_accounts` entitlement.
 *
 * THE SEAM. Settings › Engine apps talks to {@link ServiceAccountsApi}, never
 * to a generated client. reliant vendors control-plane protos only from a
 * control-plane main commit (`task contract:controlplane:check`), and
 * ServiceAccountService (control-plane#4361) is not on main yet, so there is
 * no generated client to call. Until it is vendored the app runs
 * {@link unwiredServiceAccountsApi}, whose `available` is false, which keeps
 * the page hidden (useEngineAppsAccess); tests and fixtures run
 * {@link createMemoryServiceAccountsApi}. Wiring the real client is one
 * adapter from the generated `ServiceAccountService` onto this interface,
 * mapping the wire messages field for field onto the types below (they follow
 * service_account.proto's names).
 */

import { Code, ConnectError } from "@connectrpc/connect";

import { hasErrorReason } from "@/lib/errorReasons";

/** The org entitlement that gates every app and key (control-plane entitlement.FeatureServiceAccounts). */
export const ENGINE_APPS_FEATURE = "service_accounts";

/** One app: a service account of the org. */
export interface EngineApp {
  /** The service account's user id: the acting user of its keys. */
  id: string;
  orgId: string;
  name: string;
  description: string;
  createdAt?: Date;
  /** Set once deleted; its keys are revoked. */
  deletedAt?: Date;
}

/** One key of an app, never with its secret. */
export interface EngineAppKey {
  id: string;
  appId: string;
  name: string;
  /** Identifies the key without the secret, e.g. "rlat_A3f9Kd2p". */
  displayPrefix: string;
  scopes: string[];
  createdAt?: Date;
  expiresAt?: Date;
  /** When it last authenticated, to the minute. */
  lastUsedAt?: Date;
  revokedAt?: Date;
}

/** A key just minted (create or rotate): the only time its secret exists outside the server. */
export interface MintedEngineAppKey {
  key: EngineAppKey;
  secret: string;
}

export interface ListEngineAppsResult {
  apps: EngineApp[];
  /** The scopes a key may carry, as the server says (ListServiceAccountsResponse.grantable_scopes). */
  grantableScopes: string[];
}

/** ServiceAccountService, in the page's terms. Every call names the org it acts in. */
export interface ServiceAccountsApi {
  /** False while this build has no client for the service: the page stays hidden. */
  readonly available: boolean;
  listApps(orgId: string): Promise<ListEngineAppsResult>;
  createApp(input: { orgId: string; name: string; description: string }): Promise<EngineApp>;
  deleteApp(input: { orgId: string; id: string }): Promise<void>;
  /** Every app's keys, newest first, revoked ones included (the audit trail). */
  listKeys(orgId: string): Promise<EngineAppKey[]>;
  createKey(input: { orgId: string; appId: string; name: string; scopes: string[]; expiresAt?: Date }): Promise<MintedEngineAppKey>;
  revokeKey(input: { orgId: string; id: string }): Promise<void>;
  /** A new key of the same name, scopes and expiry; the old one revoked, atomically. */
  rotateKey(input: { orgId: string; id: string }): Promise<MintedEngineAppKey>;
}

const UNWIRED_MESSAGE =
  "This version of Reliant cannot manage Engine apps yet: it has no client for the control plane's ServiceAccountService.";

function unwired(): Promise<never> {
  return Promise.reject(new Error(UNWIRED_MESSAGE));
}

/** The app's API until ServiceAccountService is vendored: unavailable, so nothing calls it. */
export const unwiredServiceAccountsApi: ServiceAccountsApi = {
  available: false,
  listApps: unwired,
  createApp: unwired,
  deleteApp: unwired,
  listKeys: unwired,
  createKey: unwired,
  revokeKey: unwired,
  rotateKey: unwired,
};

export interface EngineKeyScope {
  scope: string;
  label: string;
}

/**
 * The scopes this page may offer on an app key, with their labels, in
 * display order: runs, triggers, the inbox and billing:read. The picker shows
 * those the server also names in grantable_scopes, so the server decides and
 * this list only labels and bounds them: a scope missing here is never offered,
 * however the server answers. control-plane's store refuses every other scope
 * on a service account's key (approvals:decide and questions:answer are a
 * person's: D4).
 */
export const ENGINE_KEY_SCOPES: readonly EngineKeyScope[] = [
  { scope: "runs:start", label: "Start runs" },
  { scope: "runs:read", label: "Read runs, their state and events" },
  { scope: "runs:control", label: "Pause, resume, cancel and signal runs" },
  { scope: "triggers:fire", label: "Fire an existing trigger" },
  { scope: "triggers:manage", label: "Create, edit, enable and disable triggers" },
  { scope: "inbox:read", label: "Read the app's inbox" },
  { scope: "inbox:manage", label: "Dismiss and restore inbox items" },
  { scope: "billing:read", label: "Read the organization's costs and usage" },
];

/** The scopes to offer: the server's grantable ones this page knows, in this page's order. */
export function offeredEngineKeyScopes(grantable: readonly string[]): EngineKeyScope[] {
  return ENGINE_KEY_SCOPES.filter((s) => grantable.includes(s.scope));
}

/** What a new key starts with: start runs and read them back, when offered. */
export function defaultEngineKeyScopes(offered: readonly EngineKeyScope[]): string[] {
  return offered.map((s) => s.scope).filter((s) => s === "runs:start" || s === "runs:read");
}

/** Each app's keys, live ones first (newest first), then revoked ones (newest revocation first). */
export function keysByApp(keys: readonly EngineAppKey[]): Map<string, EngineAppKey[]> {
  const byApp = new Map<string, EngineAppKey[]>();
  for (const key of keys) {
    const list = byApp.get(key.appId) ?? [];
    list.push(key);
    byApp.set(key.appId, list);
  }
  const t = (d?: Date) => d?.getTime() ?? 0;
  for (const list of byApp.values()) {
    list.sort((a, b) => {
      if (!!a.revokedAt !== !!b.revokedAt) return a.revokedAt ? 1 : -1;
      return a.revokedAt ? t(b.revokedAt) - t(a.revokedAt) : t(b.createdAt) - t(a.createdAt);
    });
  }
  return byApp;
}

/** Whether a key authenticates at `nowMs`: neither revoked nor expired. */
export function isKeyLive(key: EngineAppKey, nowMs: number = Date.now()): boolean {
  return !key.revokedAt && !(key.expiresAt && key.expiresAt.getTime() <= nowMs);
}

/**
 * A refused call in words: the gates and limits service_account.proto
 * documents, else the server's own message (never the "[code]" prefix).
 */
export function engineAppsErrorMessage(err: unknown): string {
  if (err instanceof ConnectError) {
    switch (err.code) {
      case Code.AlreadyExists:
        return "An app with that name already exists in this organization.";
      case Code.ResourceExhausted:
        return "Limit reached: an organization holds at most 50 apps, and an app at most 10 live keys.";
      case Code.PermissionDenied:
        return hasErrorReason(err, "FEATURE_NOT_ENTITLED")
          ? "Engine apps are not enabled for this organization."
          : "Only an admin or owner of the organization can manage Engine apps.";
      case Code.NotFound:
        return "It no longer exists. Refresh to see the current list.";
      default:
        return err.rawMessage || "The request failed.";
    }
  }
  return err instanceof Error && err.message ? err.message : "The request failed.";
}

// ── In-memory implementation: fixtures and tests ────────────────────────────

export interface MemoryServiceAccountsSeed {
  apps?: EngineApp[];
  keys?: EngineAppKey[];
  grantableScopes?: string[];
}

/** The scopes control-plane#4361 grants a service account's key. */
export const SERVICE_ACCOUNT_GRANTABLE_SCOPES: readonly string[] = [
  "runs:start",
  "runs:read",
  "runs:control",
  "triggers:fire",
  "triggers:manage",
  "inbox:read",
  "inbox:manage",
];

/**
 * ServiceAccountService over memory, with the server's rules that the page
 * relies on: one live name per org (AlreadyExists), scopes a non-empty subset
 * of the grantable ones, rotate keeps name, scopes and expiry, delete revokes
 * every key. Secrets are deterministic so a test can assert the one it saw.
 */
export function createMemoryServiceAccountsApi(seed: MemoryServiceAccountsSeed = {}, now: () => Date = () => new Date()): ServiceAccountsApi {
  const apps = [...(seed.apps ?? [])];
  const keys = [...(seed.keys ?? [])];
  const grantable = [...(seed.grantableScopes ?? SERVICE_ACCOUNT_GRANTABLE_SCOPES)];
  let seq = 0;
  // Never one a seed already holds.
  const next = (prefix: string) => {
    let id = `${prefix}-${++seq}`;
    while (apps.some((a) => a.id === id) || keys.some((k) => k.id === id)) id = `${prefix}-${++seq}`;
    return id;
  };
  const appOf = (orgId: string, id: string) => {
    const app = apps.find((a) => a.id === id && a.orgId === orgId && !a.deletedAt);
    if (!app) throw new Error("not found");
    return app;
  };
  const mint = (appId: string, name: string, scopes: string[], expiresAt?: Date): MintedEngineAppKey => {
    const id = next("key");
    const secret = `rlat_${id.replace("-", "")}secret`;
    const key: EngineAppKey = { id, appId, name, displayPrefix: secret.slice(0, 12), scopes, createdAt: now(), expiresAt };
    keys.push(key);
    return { key: { ...key }, secret };
  };
  return {
    available: true,
    async listApps(orgId) {
      return { apps: apps.filter((a) => a.orgId === orgId && !a.deletedAt).map((a) => ({ ...a })), grantableScopes: [...grantable] };
    },
    async createApp({ orgId, name, description }) {
      if (apps.some((a) => a.orgId === orgId && !a.deletedAt && a.name === name)) throw new Error(`An app named "${name}" already exists`);
      const app: EngineApp = { id: next("app"), orgId, name, description, createdAt: now() };
      apps.push(app);
      return { ...app };
    },
    async deleteApp({ orgId, id }) {
      const app = apps.find((a) => a.id === id && a.orgId === orgId);
      if (!app) throw new Error("not found");
      app.deletedAt ??= now();
      for (const k of keys) if (k.appId === id) k.revokedAt ??= now();
    },
    async listKeys(orgId) {
      const ids = new Set(apps.filter((a) => a.orgId === orgId).map((a) => a.id));
      return keys.filter((k) => ids.has(k.appId)).map((k) => ({ ...k, scopes: [...k.scopes] }));
    },
    async createKey({ orgId, appId, name, scopes, expiresAt }) {
      appOf(orgId, appId);
      if (scopes.length === 0 || scopes.some((s) => !grantable.includes(s))) throw new Error("scopes must be a non-empty subset of the grantable scopes");
      return mint(appId, name, [...scopes], expiresAt);
    },
    async revokeKey({ orgId, id }) {
      const key = keys.find((k) => k.id === id);
      if (!key) throw new Error("not found");
      appOf(orgId, key.appId);
      key.revokedAt ??= now();
    },
    async rotateKey({ orgId, id }) {
      const key = keys.find((k) => k.id === id && !k.revokedAt);
      if (!key) throw new Error("not found");
      appOf(orgId, key.appId);
      const minted = mint(key.appId, key.name, [...key.scopes], key.expiresAt);
      key.revokedAt = now();
      return minted;
    },
  };
}
