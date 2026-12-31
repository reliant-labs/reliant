// Copyright (c) 2025 Reliant Labs

/**
 * The Connectors page with three MCP installs an older catalog shipped
 * that now need attention (MCPServer.attention): postgres (read-only bypass,
 * Replace opens setup), linear (searches hang, Replace in one click) and zen
 * (crashes at start, Remove), beside two that need none. Their text is what
 * ListServers sends for them (internal/projectconfig/mcp_attention.go); the
 * recommended entries are the two that replace postgres and linear.
 *
 * Every value is fake: env values are masked as ListServers masks them.
 */
import type { MessageInitShape } from "@bufbuild/protobuf";

import { ConfigScope } from "@/gen/reliant/v1/common_pb";
import {
  MCPAttentionFix,
  MCPAttentionSeverity,
  MCPServerStatus,
  MCPService,
  type MCPServerSchema,
  type RecommendedServerSchema,
} from "@/gen/reliant/v1/mcp_pb";

import { defineFixturePack, type FixturePack } from "../../transport";
import { serve } from "../handlers/serve";

const MASKED = "••••••••";

const base = {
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
    ...base,
    name: "postgres",
    toolCount: 1,
    config: {
      type: "stdio",
      command: "bash",
      args: ["-lc", 'npx -y @modelcontextprotocol/server-postgres "$POSTGRES_CONNECTION_STRING"'],
      env: [`POSTGRES_CONNECTION_STRING=${MASKED}mydb`],
    },
    attention: {
      severity: MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_CRITICAL,
      rank: 0,
      reason: "Its read-only mode can be bypassed",
      detail: "This server is meant to only read, but a query can get past that and change or delete your data.",
      fix: MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE,
      fixNote: "opens setup for a stricter server. You enter your connection string there.",
      replacement: "postgres",
      needsSetup: true,
      setupNote:
        "The new server, DBHub, runs on your machine in read-only mode. It needs Node.js 22.5 or later. It reads your connection string from a new setting, so enter it again below.",
    },
  },
  {
    ...base,
    name: "linear",
    toolCount: 5,
    config: { type: "stdio", command: "npx", args: ["-y", "linear-mcp-server"], env: [`LINEAR_API_KEY=${MASKED}a1b2`] },
    attention: {
      severity: MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_WARNING,
      rank: 1,
      reason: "Searches hang",
      detail: "When a search finds an issue, this server never answers and your agent is left waiting.",
      fix: MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE,
      fixNote: "switches to Linear's own server. Your saved key is kept.",
      replacement: "linear",
      needsSetup: false,
    },
  },
  {
    ...base,
    name: "zen",
    status: MCPServerStatus.MCP_SERVER_STATUS_DISCONNECTED,
    connected: false,
    healthy: false,
    toolCount: 0,
    config: {
      type: "stdio",
      command: "uvx",
      args: ["--from", "git+https://github.com/BeehiveInnovations/zen-mcp-server.git", "pal-mcp-server"],
      env: ["DEFAULT_MODEL=auto"],
    },
    attention: {
      severity: MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_WARNING,
      rank: 2,
      reason: "Crashes when it starts",
      detail: "A library it depends on changed, and a fresh copy of it now crashes as it starts. We have no replacement for it.",
      fix: MCPAttentionFix.MCP_ATTENTION_FIX_REMOVE,
      fixNote: "deletes it from this project.",
      needsSetup: false,
    },
  },
  {
    ...base,
    name: "context7",
    toolCount: 2,
    config: {
      type: "http",
      command: "",
      url: "https://mcp.context7.com/mcp",
      env: [`CONTEXT7_API_KEY=${MASKED}c7c7`],
      headers: { CONTEXT7_API_KEY: "${CONTEXT7_API_KEY}" },
    },
    recommendedName: "context7",
  },
  {
    ...base,
    name: "shop-docs",
    toolCount: 3,
    config: { type: "http", url: "https://mcp.shop.invalid/docs", headers: { Authorization: "Bearer fixture-not-a-secret" }, args: [], env: [] },
    serverInfo: { name: "shop-docs", version: "0.4.2" },
  },
];

const recommended: MessageInitShape<typeof RecommendedServerSchema>[] = [
  {
    name: "postgres",
    displayName: "PostgreSQL",
    description: "Inspect schemas and run read-only SQL on a PostgreSQL database",
    category: "Database",
    setupRequired: true,
    setupInstructions: "Runs DBHub on your machine in read-only mode. Needs Node.js 22.5 or later.",
    configFields: [
      {
        key: "DSN",
        label: "PostgreSQL Connection String",
        type: "password",
        required: true,
        placeholder: "postgresql://readonly_user:password@localhost:5432/mydb",
        helpText: "Use a read-only database user. Write $ in a password as %24.",
        validationRegex: "^postgres(ql)?://",
        validationMessage: "Must start with postgres:// or postgresql://",
      },
    ],
    config: { type: "stdio", command: "bash", args: ["-lc", "exec npx -y @bytebase/dbhub@2.4.0 --transport stdio"], env: ["DSN="] },
    installed: true,
  },
  {
    name: "linear",
    displayName: "Linear",
    description: "Manage issues, projects, and workflows in Linear",
    category: "Project Management",
    setupRequired: true,
    configFields: [{ key: "LINEAR_API_KEY", label: "Linear API Key", type: "password", required: true }],
    config: {
      type: "http",
      command: "",
      url: "https://mcp.linear.app/mcp",
      env: ["LINEAR_API_KEY="],
      headers: { Authorization: "Bearer ${LINEAR_API_KEY}" },
    },
    installed: true,
  },
  {
    name: "context7",
    displayName: "Context7",
    description: "Version-specific library documentation",
    category: "Development",
    config: { type: "http", command: "", url: "https://mcp.context7.com/mcp" },
    installed: true,
  },
];

export function mcpAttentionOverlay(): FixturePack {
  return defineFixturePack({
    name: "mcp-attention",
    scenario: serve(MCPService, {
      listServers: () => ({ servers, total: servers.length }),
      listRecommended: () => ({ recommended, total: recommended.length }),
    }),
  });
}
