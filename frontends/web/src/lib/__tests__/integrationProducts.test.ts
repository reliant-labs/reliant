import { describe, expect, it } from "vitest";

import type { Connection, Integration } from "@/hooks/connection-queries";
import { missingScopes, ownerConnection, productAccess, productGroups } from "../integrationProducts";

const DRIVE = "https://www.googleapis.com/auth/drive";
const DOCS = "https://www.googleapis.com/auth/documents";

const oauth = (available = true) => ({ kind: "oauth2" as const, available, unavailableReason: "", fieldLabels: {} });
const google: Integration = { id: "google", displayName: "Google", methods: [oauth()], params: [] };
const drive: Integration = { id: "google_drive", displayName: "Google Drive", methods: [], params: [], connectsThrough: "google", requiredScopes: [DRIVE] };
const docs: Integration = { id: "google_docs", displayName: "Google Docs", methods: [], params: [], connectsThrough: "google", requiredScopes: [DOCS] };
const slack: Integration = { id: "slack", displayName: "Slack", methods: [oauth()], params: [] };

const conn = (over: Partial<Connection>): Connection => ({
  id: "c",
  integrationId: "google",
  authKind: "oauth2",
  name: "",
  accountLabel: "ada@acme.test",
  senderId: "",
  status: "active",
  statusReason: "",
  isDefault: false,
  lastUsedAt: "",
  createdAt: "",
  ownerKind: "user",
  orgId: "",
  scopes: [],
  ...over,
});

describe("productGroups", () => {
  it("groups products under their listed owner, by name", () => {
    expect(productGroups([docs, slack, drive, google]).map((g) => [g.owner.id, g.products.map((p) => p.id)])).toEqual([
      ["google", ["google_docs", "google_drive"]],
    ]);
  });

  it("drops products whose owner is not listed", () => {
    expect(productGroups([drive, slack])).toEqual([]);
  });
});

describe("ownerConnection", () => {
  it("picks the caller's default connection to the owner, never an org's", () => {
    const connections = [
      conn({ id: "org", ownerKind: "org", orgId: "o1", isDefault: true }),
      conn({ id: "other", integrationId: "gmail", isDefault: true }),
      conn({ id: "first" }),
      conn({ id: "default", isDefault: true }),
    ];
    expect(ownerConnection(connections, "google")?.id).toBe("default");
    expect(ownerConnection(connections.slice(0, 3), "google")?.id).toBe("first");
    expect(ownerConnection([], "google")).toBeUndefined();
  });
});

describe("productAccess", () => {
  it("asks to connect the owner when there is no connection", () => {
    expect(productAccess(drive, google, undefined)).toBe("connect");
  });

  it("is unavailable when the owner can't be signed in to here", () => {
    expect(productAccess(drive, { ...google, methods: [oauth(false)] }, undefined)).toBe("unavailable");
  });

  it("needs access when the grant lacks the product's scopes, compared exactly", () => {
    const granted = conn({ scopes: ["openid", "https://www.googleapis.com/auth/userinfo.email", DRIVE] });
    expect(productAccess(drive, google, granted)).toBe("enabled");
    expect(productAccess(docs, google, granted)).toBe("needs_access");
    expect(missingScopes(docs, granted)).toEqual([DOCS]);
    expect(productAccess(docs, google, conn({ scopes: [`${DOCS}.readonly`] }))).toBe("needs_access");
  });

  it("needs every one of a multi-scope product's scopes, and a broader scope does not stand in", () => {
    const readonly = (scope: string) => `https://www.googleapis.com/auth/${scope}.readonly`;
    const searchScopes = [readonly("drive"), readonly("calendar"), readonly("chat.messages"), readonly("chat.spaces"), readonly("chat.memberships")];
    const search: Integration = {
      id: "google_workspace_search",
      displayName: "Google Workspace Search",
      methods: [],
      params: [],
      connectsThrough: "google",
      requiredScopes: searchScopes,
    };
    expect(productAccess(search, google, conn({ scopes: searchScopes }))).toBe("enabled");
    const partial = conn({ scopes: [DRIVE, ...searchScopes.slice(1, 3)] });
    expect(productAccess(search, google, partial)).toBe("needs_access");
    expect(missingScopes(search, partial)).toEqual([readonly("drive"), readonly("chat.spaces"), readonly("chat.memberships")]);
  });

  it("asks to sign in again when the owner's connection is not active", () => {
    expect(productAccess(drive, google, conn({ status: "needs_reauth", scopes: [DRIVE] }))).toBe("reauth");
  });
});
