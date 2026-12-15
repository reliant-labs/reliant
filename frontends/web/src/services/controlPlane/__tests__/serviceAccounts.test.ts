// Copyright (c) 2026 Reliant Labs

/**
 * The Engine apps seam: which scopes a key is offered (the server's grantable
 * ones, bounded by the page's catalog), how keys are grouped and ordered, the
 * words for each refusal, and the in-memory ServiceAccountService the page's
 * tests and fixtures run on. The unwired API is unavailable and calls nothing.
 */

import { Code, ConnectError } from "@connectrpc/connect";
import { describe, expect, it } from "vitest";

import {
  createMemoryServiceAccountsApi,
  defaultEngineKeyScopes,
  type EngineAppKey,
  engineAppsErrorMessage,
  isKeyLive,
  keysByApp,
  offeredEngineKeyScopes,
  SERVICE_ACCOUNT_GRANTABLE_SCOPES,
  unwiredServiceAccountsApi,
} from "../serviceAccounts";

const day = 86_400_000;
const key = (id: string, appId: string, extra: Partial<EngineAppKey> = {}): EngineAppKey => ({
  id,
  appId,
  name: id,
  displayPrefix: `rlat_${id}`,
  scopes: ["runs:start"],
  ...extra,
});

describe("offeredEngineKeyScopes", () => {
  it("offers only the server's grantable scopes that the page knows, in the page's order", () => {
    const offered = offeredEngineKeyScopes(["inbox:read", "approvals:decide", "runs:start", "reliant:api", "billing:read"]);
    expect(offered.map((s) => s.scope)).toEqual(["runs:start", "inbox:read", "billing:read"]);
  });

  it("offers every run, trigger and inbox scope control-plane grants, and billing:read only when the server does", () => {
    const offered = offeredEngineKeyScopes(SERVICE_ACCOUNT_GRANTABLE_SCOPES).map((s) => s.scope);
    expect(offered).toEqual([...SERVICE_ACCOUNT_GRANTABLE_SCOPES]);
    expect(offered).not.toContain("billing:read");
  });

  it("never offers a person's scope, whatever the server answers", () => {
    const offered = offeredEngineKeyScopes(["approvals:decide", "questions:answer", "reliant:api", "token:write"]);
    expect(offered).toEqual([]);
  });

  it("starts a new key on runs:start and runs:read when they are offered", () => {
    expect(defaultEngineKeyScopes(offeredEngineKeyScopes(SERVICE_ACCOUNT_GRANTABLE_SCOPES))).toEqual(["runs:start", "runs:read"]);
    expect(defaultEngineKeyScopes(offeredEngineKeyScopes(["inbox:read"]))).toEqual([]);
  });
});

describe("keysByApp", () => {
  it("groups keys by app, live ones newest first, then revoked ones by revocation", () => {
    const t = (n: number) => new Date(n * day);
    const grouped = keysByApp([
      key("old", "a", { createdAt: t(1) }),
      key("revoked-early", "a", { createdAt: t(2), revokedAt: t(3) }),
      key("new", "a", { createdAt: t(5) }),
      key("revoked-late", "a", { createdAt: t(2), revokedAt: t(6) }),
      key("other", "b", { createdAt: t(1) }),
    ]);
    expect(grouped.get("a")?.map((k) => k.id)).toEqual(["new", "old", "revoked-late", "revoked-early"]);
    expect(grouped.get("b")?.map((k) => k.id)).toEqual(["other"]);
  });
});

describe("isKeyLive", () => {
  it("is false once revoked or expired", () => {
    const now = 10 * day;
    expect(isKeyLive(key("k", "a"), now)).toBe(true);
    expect(isKeyLive(key("k", "a", { expiresAt: new Date(now + day) }), now)).toBe(true);
    expect(isKeyLive(key("k", "a", { expiresAt: new Date(now) }), now)).toBe(false);
    expect(isKeyLive(key("k", "a", { revokedAt: new Date(now - day) }), now)).toBe(false);
  });
});

describe("engineAppsErrorMessage", () => {
  it("names the gate or limit that refused the call", () => {
    expect(engineAppsErrorMessage(new ConnectError("dup", Code.AlreadyExists))).toMatch(/already exists/);
    expect(engineAppsErrorMessage(new ConnectError("cap", Code.ResourceExhausted))).toMatch(/at most 50 apps.*10 live keys/);
    expect(engineAppsErrorMessage(new ConnectError("no", Code.PermissionDenied))).toMatch(/admin or owner/);
    const notEntitled = new ConnectError("no", Code.PermissionDenied, new Headers({ "x-forge-error-reason": "FEATURE_NOT_ENTITLED" }));
    expect(engineAppsErrorMessage(notEntitled)).toMatch(/not enabled/);
  });

  it("falls back to the server's message without its code prefix", () => {
    expect(engineAppsErrorMessage(new ConnectError("name too long", Code.InvalidArgument))).toBe("name too long");
    expect(engineAppsErrorMessage(new Error("boom"))).toBe("boom");
    expect(engineAppsErrorMessage("??")).toBe("The request failed.");
  });
});

describe("unwiredServiceAccountsApi", () => {
  it("is unavailable, and refuses every call with why", async () => {
    expect(unwiredServiceAccountsApi.available).toBe(false);
    await expect(unwiredServiceAccountsApi.listApps("org-a")).rejects.toThrow(/cannot manage Engine apps yet/);
  });
});

describe("createMemoryServiceAccountsApi", () => {
  it("keeps one live name per org, and lists only the org's own apps", async () => {
    const api = createMemoryServiceAccountsApi();
    await api.createApp({ orgId: "org-a", name: "bot", description: "" });
    await api.createApp({ orgId: "org-b", name: "bot", description: "" });
    await expect(api.createApp({ orgId: "org-a", name: "bot", description: "" })).rejects.toThrow(/already exists/);
    expect((await api.listApps("org-a")).apps.map((a) => a.orgId)).toEqual(["org-a"]);
  });

  it("returns a secret only when minting, rotates with the same name, scopes and expiry, and revokes the old key", async () => {
    const api = createMemoryServiceAccountsApi();
    const app = await api.createApp({ orgId: "org-a", name: "bot", description: "" });
    const expiresAt = new Date(Date.now() + 30 * day);
    const first = await api.createKey({ orgId: "org-a", appId: app.id, name: "prod", scopes: ["runs:start", "inbox:read"], expiresAt });
    expect(first.secret).toMatch(/^rlat_/);
    expect(JSON.stringify(await api.listKeys("org-a"))).not.toContain(first.secret);

    const rotated = await api.rotateKey({ orgId: "org-a", id: first.key.id });
    expect(rotated.secret).not.toBe(first.secret);
    expect(rotated.key).toMatchObject({ name: "prod", scopes: ["runs:start", "inbox:read"], expiresAt });
    const keys = await api.listKeys("org-a");
    expect(keys.find((k) => k.id === first.key.id)?.revokedAt).toBeInstanceOf(Date);
  });

  it("refuses a scope the server does not grant, and another org's app", async () => {
    const api = createMemoryServiceAccountsApi();
    const app = await api.createApp({ orgId: "org-a", name: "bot", description: "" });
    await expect(api.createKey({ orgId: "org-a", appId: app.id, name: "k", scopes: ["approvals:decide"] })).rejects.toThrow(/grantable/);
    await expect(api.createKey({ orgId: "org-a", appId: app.id, name: "k", scopes: [] })).rejects.toThrow(/grantable/);
    await expect(api.createKey({ orgId: "org-b", appId: app.id, name: "k", scopes: ["runs:start"] })).rejects.toThrow(/not found/);
  });

  it("revokes every key of a deleted app", async () => {
    const api = createMemoryServiceAccountsApi();
    const app = await api.createApp({ orgId: "org-a", name: "bot", description: "" });
    await api.createKey({ orgId: "org-a", appId: app.id, name: "k", scopes: ["runs:start"] });
    await api.deleteApp({ orgId: "org-a", id: app.id });
    expect((await api.listApps("org-a")).apps).toEqual([]);
    expect((await api.listKeys("org-a")).every((k) => k.revokedAt)).toBe(true);
  });
});
