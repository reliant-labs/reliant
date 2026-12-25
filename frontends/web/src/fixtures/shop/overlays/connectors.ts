// Copyright (c) 2026 Reliant Labs

/**
 * The Connectors page with a bit of everything, for an admin of Acme: two
 * GitHub accounts (their own and the org's), Acme's Slack, a Gmail that needs
 * signing in again, the automations that name them, and three MCP servers
 * (postgres flagged as needing attention, playwright in every project on the
 * cloud machine, the custom shop-docs). Linear cannot be connected as an
 * account here, so its server is what is offered.
 *
 * `empty` is a first visit: the same catalog, nothing connected.
 *
 * Every value is fake: env values are masked as ListServers masks them.
 */
import type { MessageInitShape } from "@bufbuild/protobuf";

import { ConfigScope } from "@/gen/reliant/v1/common_pb";
import {
  ConnectionAuthKind,
  ConnectionOwnerKind,
  ConnectionService,
  ConnectionStatus,
  type ConnectionSchema,
  type IntegrationSchema,
} from "@/gen/reliant/v1/connection_pb";
import {
  MCPAttentionFix,
  MCPAttentionSeverity,
  MCPServerStatus,
  MCPService,
  type MCPServerSchema,
  type RecommendedServerSchema,
} from "@/gen/reliant/v1/mcp_pb";
import { TriggerHealthStatus, TriggerOverlapPolicy, TriggerService, type TriggerSchema } from "@/gen/reliant/v1/trigger_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";
import { DAY, DEMO_ORG, HOUR } from "../shopStory";
import { DAEMON_IDS, isoAgo, PROJECT_IDS } from "../workspace";

const method = (kind: ConnectionAuthKind, available = true) => ({ kind, available, unavailableReason: available ? "" : "not set", fieldLabels: {} });

const integration = (
  id: string,
  displayName: string,
  kind: ConnectionAuthKind = ConnectionAuthKind.OAUTH2,
  extra: { connectsThrough?: string; requiredScopes?: string[]; methods?: ReturnType<typeof method>[] } = {},
): MessageInitShape<typeof IntegrationSchema> => ({ id, displayName, methods: [method(kind)], connectionParams: [], ...extra });

/** A product of Google's connection has no way to connect of its own, as ListIntegrations answers. */
const product = (id: string, displayName: string) =>
  integration(id, displayName, ConnectionAuthKind.OAUTH2, { methods: [], connectsThrough: "google", requiredScopes: [`https://www.googleapis.com/auth/${id}`] });

const integrations = [
  integration("github", "GitHub"),
  integration("slack", "Slack"),
  integration("gmail", "Gmail"),
  integration("google", "Google"),
  product("google_drive", "Google Drive"),
  product("google_docs", "Google Docs"),
  product("google_slides", "Google Slides"),
  product("google_tasks", "Google Tasks"),
  product("google_chat", "Google Chat"),
  integration("google_calendar", "Google Calendar"),
  integration("google_sheets", "Google Sheets"),
  integration("twilio", "Twilio", ConnectionAuthKind.BASIC),
  integration("sentry", "Sentry", ConnectionAuthKind.API_KEY),
  integration("attio", "Attio"),
  integration("apollo", "Apollo", ConnectionAuthKind.API_KEY),
  integration("cogny", "Cogny", ConnectionAuthKind.API_KEY),
  integration("http", "HTTP", ConnectionAuthKind.API_KEY),
  integration("linear", "Linear", ConnectionAuthKind.OAUTH2, { methods: [method(ConnectionAuthKind.OAUTH2, false)] }),
];

const connection = (
  id: string,
  integrationId: string,
  accountLabel: string,
  lastUsed: number,
  extra: { isDefault?: boolean; status?: ConnectionStatus; statusReason?: string; ownerKind?: ConnectionOwnerKind; orgId?: string } = {},
): MessageInitShape<typeof ConnectionSchema> => ({
  id,
  integrationId,
  authKind: ConnectionAuthKind.OAUTH2,
  name: accountLabel,
  accountLabel,
  status: ConnectionStatus.ACTIVE,
  statusReason: "",
  isDefault: false,
  lastUsedAt: isoAgo(lastUsed),
  createdAt: isoAgo(20 * DAY),
  updatedAt: isoAgo(lastUsed),
  ownerKind: ConnectionOwnerKind.USER,
  orgId: "",
  params: {},
  ...extra,
});

const org = { ownerKind: ConnectionOwnerKind.ORG, orgId: DEMO_ORG };

/** Built when asked: isoAgo reads the demo clock, which a caller may pin first. */
const connections = () => [
  connection("shop-conn-github", "github", "alex-example", 2 * HOUR, { isDefault: true }),
  connection("shop-conn-github-ci", "github", "acme-ci", DAY, org),
  connection("shop-conn-slack", "slack", "acme.slack.com", 3 * HOUR, { ...org, isDefault: true }),
  connection("shop-conn-gmail", "gmail", "alex@example.com", 2 * DAY, {
    isDefault: true,
    status: ConnectionStatus.NEEDS_REAUTH,
    statusReason: "invalid_grant",
  }),
];

const automation = (id: string, name: string, connectionId: string): MessageInitShape<typeof TriggerSchema> => ({
  id,
  name,
  projectId: PROJECT_IDS.shop,
  connectionId,
  enabled: true,
  workflow: "agent",
  createdAt: isoAgo(20 * DAY),
  updatedAt: isoAgo(DAY),
  health: { status: TriggerHealthStatus.HEALTHY },
  source: { case: "schedule", value: { cron: ["0 8 * * *"], timezone: "UTC", overlap: TriggerOverlapPolicy.SKIP } },
});

const automations = () => [
  automation("shop-conn-digest", "Morning digest", "shop-conn-gmail"),
  automation("shop-conn-triage", "Nightly triage", "shop-conn-github"),
  automation("shop-conn-review", "PR review", "shop-conn-github"),
  automation("shop-conn-notes", "Release notes", "shop-conn-github-ci"),
  automation("shop-conn-alerts", "Deploy alerts", "shop-conn-slack"),
  automation("shop-conn-standup", "Standup summary", "shop-conn-slack"),
  automation("shop-conn-orders", "New order digest", "shop-conn-slack"),
];

const healthy = {
  status: MCPServerStatus.MCP_SERVER_STATUS_HEALTHY,
  connected: true,
  healthy: true,
  resourcesEnabled: false,
  promptsEnabled: false,
  enabled: true,
  scope: ConfigScope.PROJECT,
};

const servers: MessageInitShape<typeof MCPServerSchema>[] = [
  {
    ...healthy,
    name: "postgres",
    toolCount: 3,
    recommendedName: "postgres",
    config: { type: "stdio", command: "npx", args: ["-y", "@modelcontextprotocol/server-postgres"], env: ["POSTGRES_CONNECTION_STRING=••••••••mydb"] },
    attention: {
      severity: MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_CRITICAL,
      rank: 0,
      reason: "Its read-only mode can be bypassed",
      detail: "It should only read, but it could change or delete your data.",
      fix: MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE,
      fixNote: "sets up a stricter one.",
      replacement: "postgres",
      needsSetup: true,
    },
  },
  {
    ...healthy,
    name: "playwright",
    toolCount: 24,
    recommendedName: "playwright",
    scope: ConfigScope.GLOBAL,
    daemonId: DAEMON_IDS.cloud,
    config: { type: "stdio", command: "npx", args: ["-y", "@playwright/mcp@latest"], env: [] },
  },
  {
    ...healthy,
    name: "shop-docs",
    toolCount: 3,
    config: { type: "http", url: "https://mcp.shop.invalid/docs", args: [], env: [] },
    serverInfo: { name: "shop-docs", version: "0.4.2" },
  },
];

const entry = (name: string, displayName: string, description: string, setupRequired = false): MessageInitShape<typeof RecommendedServerSchema> => ({
  name,
  displayName,
  description,
  category: "Development",
  setupRequired,
  config: { type: "stdio", command: "npx", args: [], env: [] },
});

const recommended = [
  entry("playwright", "Playwright", "Drive a browser"),
  entry("chrome-devtools", "Chrome DevTools", "Inspect and debug web pages"),
  entry("postgres", "PostgreSQL", "Inspect schemas and run read-only SQL", true),
  entry("serena", "Serena", "Semantic code search and editing"),
  entry("context7", "Context7", "Version-specific library documentation"),
  entry("linear", "Linear", "Manage issues and projects in Linear", true),
  entry("aws", "AWS", "Look up AWS resources"),
  entry("stripe", "Stripe", "Customers and payments", true),
  entry("github", "GitHub", "Repositories, issues and pull requests", true),
];

export function connectorsOverlay({ empty = false }: { empty?: boolean } = {}): FixturePack {
  const installed = empty ? [] : servers;
  return defineFixturePack({
    name: empty ? "connectors-new" : "connectors",
    scenario: {
      ...serve(ConnectionService, {
        listIntegrations: () => ({ integrations }),
        listConnections: (req) => ({ connections: (empty ? [] : connections()).filter((c) => !req.integrationId || c.integrationId === req.integrationId) }),
      }),
      ...serve(TriggerService, {
        listTriggers: () => ({ triggers: empty ? [] : automations() }),
      }),
      ...serve(MCPService, {
        listServers: () => ({ servers: installed, total: installed.length }),
        listRecommended: () => ({ recommended, total: recommended.length }),
      }),
    },
  });
}
