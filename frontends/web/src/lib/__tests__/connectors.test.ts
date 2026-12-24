/**
 * The Connectors page's model (lib/connectors.ts): one entry per service,
 * what needs attention, what can be added, and what a search finds.
 */
import { describe, expect, it } from "vitest";

import { ConfigScope, MCPAttentionFix, MCPAttentionSeverity, MCPServerStatus, type MCPServer, type RecommendedServer } from "@/hooks/mcp-queries";
import type { AuthMethod, Connection, Integration } from "@/hooks/connection-queries";
import type { Trigger } from "@/hooks/trigger-model";

import {
  automationsByConnection,
  buildConnectors,
  connectableIntegrations,
  isUnpinned,
  productsSentence,
  reauthSentence,
  searchConnectors,
  testFailureSentence,
  usedBySentence,
  type ConnectorsInput,
} from "../connectors";

const method = (kind: AuthMethod["kind"], available = true): AuthMethod => ({ kind, available, unavailableReason: "", fieldLabels: {} });

const integration = (id: string, displayName: string, over: Partial<Integration> = {}): Integration => ({
  id,
  displayName,
  methods: [method("oauth2")],
  params: [],
  ...over,
});

const product = (id: string, displayName: string): Integration =>
  integration(id, displayName, { methods: [], connectsThrough: "google", requiredScopes: [`scope:${id}`] });

const INTEGRATIONS: Integration[] = [
  integration("attio", "Attio"),
  integration("github", "GitHub"),
  integration("gmail", "Gmail"),
  integration("google", "Google"),
  product("google_chat", "Google Chat"),
  product("google_docs", "Google Docs"),
  product("google_drive", "Google Drive"),
  product("google_slides", "Google Slides"),
  product("google_tasks", "Google Tasks"),
  integration("growth", "Growth", { methods: [method("none")] }),
  integration("http", "HTTP", { methods: [method("api_key")], requiresAllowedHosts: true }),
  integration("linear", "Linear", { methods: [method("oauth2", false)] }),
  integration("slack", "Slack"),
  integration("twilio", "Twilio", { methods: [method("basic")] }),
];

const connection = (id: string, integrationId: string, over: Partial<Connection> = {}): Connection => ({
  id,
  integrationId,
  authKind: "oauth2",
  name: id,
  accountLabel: "",
  senderId: "",
  status: "active",
  statusReason: "",
  isDefault: false,
  lastUsedAt: "",
  createdAt: "",
  ownerKind: "user",
  orgId: "",
  ...over,
});

const entry = (name: string, displayName: string, over: Partial<RecommendedServer> = {}): RecommendedServer => ({
  name,
  displayName,
  description: `${displayName} tools`,
  category: "Development",
  config: { type: "stdio", command: "npx" },
  installed: false,
  ...over,
});

const RECOMMENDED = [
  entry("playwright", "Playwright"),
  entry("github", "GitHub", { setupRequired: true }),
  entry("postgres", "PostgreSQL", { setupRequired: true }),
  entry("linear", "Linear", { setupRequired: true }),
  entry("context7", "Context7"),
];

const server = (name: string, over: Partial<MCPServer> = {}): MCPServer => ({
  name,
  status: MCPServerStatus.MCP_SERVER_STATUS_HEALTHY,
  connected: true,
  healthy: true,
  enabled: true,
  scope: ConfigScope.PROJECT,
  config: { type: "stdio", command: "npx" },
  toolCount: 3,
  resourcesEnabled: false,
  promptsEnabled: false,
  ...over,
});

const silent = { status: MCPServerStatus.MCP_SERVER_STATUS_UNSPECIFIED, connected: false, healthy: false };

const trigger = (id: string, name: string, connectionId?: string) => ({ id, name, connectionId }) as Trigger;

const input = (over: Partial<ConnectorsInput> = {}): ConnectorsInput => ({
  connections: [],
  integrations: INTEGRATIONS,
  servers: [],
  recommended: RECOMMENDED,
  automations: [],
  org: { id: "org-acme", name: "Acme", canAdminister: false },
  projectName: "shop",
  machineName: (id) => (id === "d-laptop" ? "alex-laptop" : undefined),
  ...over,
});

const keys = <T extends { key: string }>(list: T[]) => list.map((item) => item.key);
const find = (over: Partial<ConnectorsInput>, key: string) => buildConnectors(input(over)).connectors.find((c) => c.key === key)!;

describe("one entry per service", () => {
  it("is one GitHub for two accounts, personal first, saying both", () => {
    const github = find(
      {
        connections: [
          connection("c-ci", "github", { name: "CI", accountLabel: "acme-ci", ownerKind: "org", orgId: "org-acme" }),
          connection("c-me", "github", { name: "Me", accountLabel: "alex-example", isDefault: true }),
        ],
      },
      "github",
    );
    expect(github.connections.map((c) => c.id)).toEqual(["c-me", "c-ci"]);
    expect(github.detail).toBe("2 accounts: alex-example, acme-ci");
    expect(github.reach).toEqual([{ kind: "you-and-org", label: "You and everyone at Acme", needsMachine: false }]);
    expect(github.status).toBe("connected");
  });

  it("folds the recommended MCP server into the account's row, with a line for each reach", () => {
    const model = buildConnectors(
      input({
        connections: [connection("c-me", "github"), connection("c-ci", "github", { ownerKind: "org", orgId: "org-acme" })],
        servers: [server("github", { recommendedName: "github" })],
      }),
    );
    expect(keys(model.connectors)).toEqual(["github"]);
    const github = model.connectors[0]!;
    expect(github.detail).toBe("2 accounts and an MCP server");
    expect(github.reach.map((r) => [r.label, r.needsMachine])).toEqual([
      ["You and everyone at Acme", false],
      ["Only in shop", true],
    ]);
    expect(github.mcpEntry).toBeUndefined();
    expect(keys(model.add.tools)).not.toContain("tool:github");
    expect(keys(model.add.accounts)).not.toContain("account:github");
  });

  it("folds a recommended server in under whatever name it was installed", () => {
    const model = buildConnectors(input({ servers: [server("work-gh", { recommendedName: "github" })] }));
    expect(keys(model.connectors)).toEqual(["github"]);
    expect(model.connectors[0]!.name).toBe("GitHub");
  });

  it("keeps a custom server that only shares a service's name as its own row", () => {
    const model = buildConnectors(input({ connections: [connection("c-me", "github")], servers: [server("github")] }));
    expect(keys(model.connectors)).toEqual(["github", "mcp:github"]);
    const [account, custom] = model.connectors;
    expect(account!.servers).toEqual([]);
    expect(custom!.custom).toBe(true);
    expect(custom!.name).toBe("github");
    expect(custom!.detail).toBe("3 tools · Custom");
    // The recommended server is still the account's other way, but its name is
    // taken: setting it up would overwrite the custom one.
    expect(account!.mcpEntry?.name).toBe("github");
    expect(account!.mcpNameTaken).toBe(true);
  });

  it("never offers a recommended server whose name a custom one holds", () => {
    const model = buildConnectors(input({ servers: [server("postgres")] }));
    expect(keys(model.add.tools)).not.toContain("tool:postgres");
    expect(find({ servers: [server("postgres")] }, "mcp:postgres").name).toBe("postgres");
  });

  it("offers a service once: as an account, with the server as its other way", () => {
    const model = buildConnectors(input());
    expect(keys(model.add.accounts)).toContain("account:github");
    expect(keys(model.add.tools)).not.toContain("tool:github");
    expect(model.add.accounts.find((a) => a.key === "account:github")!.mcpEntry?.name).toBe("github");
  });

  it("offers an integration this deployment cannot connect as its tool only (Linear today)", () => {
    const model = buildConnectors(input());
    expect(keys(model.add.accounts)).not.toContain("account:linear");
    expect(keys(model.add.tools)).toContain("tool:linear");
    expect(model.unavailable.map((u) => u.name)).not.toContain("Linear");
  });

  it("folds Linear into one entry once its integration is available", () => {
    const live = INTEGRATIONS.map((i) => (i.id === "linear" ? { ...i, methods: [method("oauth2")] } : i));
    const before = buildConnectors(input({ integrations: live }));
    expect(keys(before.add.accounts)).toContain("account:linear");
    expect(keys(before.add.tools)).not.toContain("tool:linear");

    const set = buildConnectors(input({ integrations: live, servers: [server("linear", { recommendedName: "linear" })] }));
    expect(keys(set.connectors)).toEqual(["linear"]);
    expect(keys(set.add.accounts)).not.toContain("account:linear");
  });

  it("keeps a connection's row when its integration is no longer available", () => {
    const linear = find({ connections: [connection("c-lin", "linear", { accountLabel: "alex" })] }, "linear");
    expect(linear.name).toBe("Linear");
    expect(linear.detail).toBe("alex");
  });

  it("never shows another org's accounts, and no org's without an active org", () => {
    const other = connection("c-other", "slack", { ownerKind: "org", orgId: "org-other" });
    expect(buildConnectors(input({ connections: [other] })).connectors).toEqual([]);
    const acme = connection("c-acme", "slack", { ownerKind: "org", orgId: "org-acme" });
    expect(buildConnectors(input({ connections: [acme], org: undefined })).connectors).toEqual([]);
    expect(find({ connections: [acme] }, "slack").reach).toEqual([{ kind: "org", label: "Everyone at Acme", needsMachine: false }]);
  });

  it("says who names a single account, and counts past two", () => {
    const slack = connection("c-s", "slack", { accountLabel: "acme.slack.com" });
    const automations = [trigger("1", "A", "c-s"), trigger("2", "B", "c-s"), trigger("3", "C", "c-s")];
    expect(find({ connections: [slack], automations }, "slack").detail).toBe("acme.slack.com · Used by 3 automations");
    expect(find({ connections: [slack], automations: automations.slice(0, 1) }, "slack").detail).toBe("acme.slack.com · Used by A");
  });

  it("lists a Google connection's products under Google", () => {
    const google = find({ connections: [connection("c-g", "google")] }, "google");
    expect(google.products.map((p) => p.id)).toEqual(["google_drive", "google_docs", "google_slides", "google_tasks", "google_chat"]);
    expect(productsSentence(google.products, "Google")).toBe("Drive, Docs, Slides, Tasks and Chat, with one Google sign-in");
  });

  it("offers accounts in a set order with HTTP last, and no integration that takes no credential", () => {
    expect(buildConnectors(input()).add.accounts.map((a) => a.name)).toEqual(["GitHub", "Slack", "Gmail", "Google", "Twilio", "Attio", "HTTP"]);
  });

  it("features GitHub, Slack and Gmail for a first visit", () => {
    expect(keys(buildConnectors(input()).featured)).toEqual(["account:github", "account:slack", "account:gmail"]);
  });
});

describe("status and reach of a tool", () => {
  it("names the machine of a global-scope server, and never guesses one", () => {
    const named = find({ servers: [server("playwright", { scope: ConfigScope.GLOBAL, daemonId: "d-laptop", recommendedName: "playwright" })] }, "mcp:playwright");
    expect(named.name).toBe("Playwright");
    expect(named.reach).toEqual([{ kind: "machine", label: "All projects on alex-laptop", needsMachine: true }]);
    for (const daemonId of [undefined, "d-unknown"]) {
      const unnamed = find({ servers: [server("playwright", { scope: ConfigScope.GLOBAL, daemonId })] }, "mcp:playwright");
      expect(unnamed.reach[0]!.label).toBe("All projects on this machine");
    }
  });

  it("says the project for both project scopes", () => {
    for (const scope of [ConfigScope.PROJECT, ConfigScope.PROJECT_LOCAL]) {
      expect(find({ servers: [server("docs", { scope })] }, "mcp:docs").reach[0]!.label).toBe("Only in shop");
    }
  });

  it("is never connected when the machine gave no report", () => {
    const row = find({ servers: [server("playwright", { ...silent, scope: ConfigScope.GLOBAL, daemonId: "d-laptop" })] }, "mcp:playwright");
    expect(row.status).toBe("machine_silent");
    expect(row.detail).toBe("Works again when alex-laptop is back");
    expect(find({ servers: [server("x", silent)] }, "mcp:x").detail).toBe("Works again when the machine is back");
  });

  it("tells off, disconnected and needing setup apart", () => {
    const off = { enabled: false, connected: false, status: MCPServerStatus.MCP_SERVER_STATUS_DISABLED };
    const down = { connected: false, status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED };
    expect(find({ servers: [server("a", off)] }, "mcp:a").status).toBe("off");
    expect(find({ servers: [server("a", down)] }, "mcp:a").status).toBe("disconnected");
    expect(find({ servers: [server("postgres", { ...down, recommendedName: "postgres" })] }, "mcp:postgres").status).toBe("needs_setup");
    // A server that only shares the name is not asked to finish setup.
    expect(find({ servers: [server("postgres", down)] }, "mcp:postgres").status).toBe("disconnected");
  });

  it("shows the account's status over a silent machine's when both are set up", () => {
    const github = find(
      {
        connections: [connection("c", "github", { status: "needs_reauth" })],
        servers: [server("github", { ...silent, recommendedName: "github" })],
      },
      "github",
    );
    expect(github.status).toBe("needs_reauth");
  });
});

describe("needs attention", () => {
  const attention = (rank: number, replacement?: string) => ({
    severity: MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_WARNING,
    rank,
    reason: "Broken",
    detail: "It is broken.",
    fix: replacement ? MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE : MCPAttentionFix.MCP_ATTENTION_FIX_REMOVE,
    fixNote: "does the thing.",
    replacement,
    needsSetup: false,
  });

  it("lists flagged servers worst first, then accounts that need signing in", () => {
    const model = buildConnectors(
      input({
        connections: [connection("c-gm", "gmail", { status: "needs_reauth" }), connection("c-ok", "slack"), connection("c-gone", "twilio", { status: "revoked" })],
        servers: [server("zen", { attention: attention(2) }), server("postgres", { attention: attention(0, "postgres") })],
        automations: [trigger("1", "Morning digest", "c-gm")],
      }),
    );
    expect(keys(model.attention)).toEqual(["server:postgres", "server:zen", "account:c-gm"]);
    const account = model.attention[2]!;
    expect(account.kind === "account" && account.automations.map((a) => a.name)).toEqual(["Morning digest"]);
    // The rows with problems sort first.
    expect(model.connectors.slice(0, 2).map((c) => c.status)).toEqual(["needs_attention", "needs_attention"]);
    expect(model.connectors[2]!.key).toBe("gmail");
  });

  it("names a flagged old install as its service, not as custom", () => {
    const row = find({ servers: [server("postgres", { attention: attention(0, "postgres") })] }, "mcp:postgres");
    expect(row.name).toBe("PostgreSQL");
    expect(row.custom).toBe(false);
    expect(row.detail).toBe("3 tools");
  });

  it("lets only an admin fix an org's account", () => {
    const org = connection("c-org", "slack", { ownerKind: "org", orgId: "org-acme", status: "needs_reauth" });
    const item = (canAdminister: boolean) => buildConnectors(input({ connections: [org], org: { id: "org-acme", name: "Acme", canAdminister } })).attention[0]!;
    expect(item(false)).toMatchObject({ kind: "account", canManage: false });
    expect(item(true)).toMatchObject({ kind: "account", canManage: true });
  });
});

describe("search", () => {
  const model = buildConnectors(
    input({
      connections: [connection("c-s", "slack", { name: "Team", accountLabel: "acme.slack.com" })],
      servers: [server("shop-docs", { config: { type: "http", command: "", url: "https://secret.example", env: ["TOKEN=hunter2"], headers: { Authorization: "Bearer hunter2" } } })],
    }),
  );
  const found = (query: string) => {
    const results = searchConnectors(model, query);
    return [...keys(results.connectors), ...keys(results.add), ...results.unavailable.map((u) => `unavailable:${u.name}`)];
  };

  it("covers what you have and what you can add, and what is inside a connector", () => {
    expect(found("docs")).toEqual(["mcp:shop-docs", "account:google", "tool:context7"]);
    expect(found("  DOCS ")).toEqual(["mcp:shop-docs", "account:google", "tool:context7"]);
    expect(found("acme.slack")).toEqual(["slack"]);
    expect(found("notion")).toEqual([]);
    expect(searchConnectors(model, "notion").total).toBe(0);
  });

  it("never matches a server's env, headers or URL", () => {
    for (const secret of ["hunter2", "secret.example", "Bearer", "TOKEN"]) expect(found(secret)).toEqual([]);
  });

  it("says a service this deployment cannot connect, rather than finding nothing", () => {
    const off = INTEGRATIONS.map((i) => (i.id === "gmail" ? { ...i, methods: [method("oauth2", false)] } : i));
    expect(searchConnectors(buildConnectors(input({ integrations: off })), "gmail").unavailable.map((u) => u.name)).toEqual(["Gmail"]);
  });
});

describe("helpers", () => {
  it("never shows a provider's error class", () => {
    for (const reason of ["invalid_grant", "rejected", "unauthorized_client", "access_denied: invalid_grant", ""]) {
      expect(reauthSentence(reason, "Google")).toBe("Google stopped accepting the saved sign-in.");
    }
    expect(reauthSentence("no_refresh_token", "Google")).toBe("The saved sign-in expired and Google gave no way to renew it.");
    expect(reauthSentence("The token was revoked in Slack.", "Slack")).toBe("The token was revoked in Slack.");
    for (const errorClass of ["needs_reauth", "unauthorized", "weird_thing"]) {
      expect(testFailureSentence(errorClass, "Slack")).not.toContain(errorClass);
    }
  });

  it("offers only integrations that take a credential", () => {
    expect(connectableIntegrations(INTEGRATIONS).map((i) => i.id)).not.toContain("growth");
  });

  it("counts the automations that name each connection", () => {
    const used = automationsByConnection([trigger("t1", "A", "c"), trigger("t2", "B", "c"), trigger("t3", "C")]);
    expect(used.get("c")?.map((t) => t.id)).toEqual(["t1", "t2"]);
    expect(usedBySentence([trigger("a", "A"), trigger("b", "B")])).toBe("Used by A and B");
    expect(usedBySentence([trigger("a", "A"), trigger("b", "B"), trigger("c", "C")])).toBe("Used by 3 automations");
  });

  it("marks a pasted key without hosts as unpinned only where hosts are required", () => {
    const http = INTEGRATIONS.find((i) => i.id === "http");
    expect(isUnpinned(connection("c", "http", { authKind: "api_key" }), http)).toBe(true);
    expect(isUnpinned(connection("c", "http", { authKind: "api_key", allowedHosts: ["api.example.com"] }), http)).toBe(false);
    expect(isUnpinned(connection("c", "twilio", { authKind: "api_key" }), INTEGRATIONS.find((i) => i.id === "twilio"))).toBe(false);
  });
});
