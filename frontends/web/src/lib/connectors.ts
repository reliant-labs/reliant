// Copyright (c) 2026 Reliant Labs

/**
 * The Connectors page's model: what the two systems underneath — integration
 * connections ("accounts", which run on Reliant's servers) and MCP servers
 * ("tools", which the person's machine connects to) — come to as ONE list of
 * services. Pure: it reads nothing and renders nothing.
 *
 *   connectors   what you have, one entry per service
 *   attention    what is broken and has a fix, worst first
 *   add          what you can add: accounts, then tools
 *   unavailable  accounts this deployment cannot offer (search says so)
 *
 * One entry per service: GitHub with two accounts and its MCP server is one
 * row. A server joins a service only when the backend says it IS that
 * service's recommended entry (MCPServer.recommendedName) and the service map
 * below names it: a custom server that merely shares a name is its own row.
 * An integration the deployment says it cannot connect is not offered as an
 * account, so its recommended server stands for the service until it can be
 * (Linear today), and then folds in with no change here.
 *
 * Nothing here reads a server's env, headers, URL or command: those can hold
 * secrets, and none of them may reach a search result or a label.
 */

import { ConfigScope, isMcpServerStatusUnknown, type MCPServer, type RecommendedServer } from "@/hooks/mcp-queries";
import type { Connection, Integration } from "@/hooks/connection-queries";
import type { Trigger } from "@/hooks/trigger-model";
import { integrationDisplayName } from "@/components/workflow/inputs/inputTypeNouns";

import { methodsUnavailableHere } from "./integrationAvailability";

/** Recommended MCP server name → the integration it is another way to connect. */
export const SERVICE_OF_MCP_ENTRY: Readonly<Record<string, string>> = {
  github: "github",
  linear: "linear",
};

/** The three accounts a first visit starts with, in this order. */
export const FEATURED_ACCOUNTS: readonly string[] = ["github", "slack", "gmail"];

/** What a service is for, in a few words. The catalog carries no short line. */
const BLURBS: Readonly<Record<string, string>> = {
  apollo: "Find sales contacts",
  attio: "Contacts and deals",
  aws: "Look up AWS resources",
  "chrome-devtools": "Inspect web pages",
  cogny: "Ads and web analytics",
  context7: "Up-to-date library docs",
  github: "Issues, pull requests and code",
  gmail: "Send, read and search email",
  google: "Drive, Docs and more",
  google_calendar: "Events and invites",
  google_sheets: "Spreadsheets",
  http: "Any other web API",
  linear: "Issues and projects",
  playwright: "Control a browser",
  postgres: "Look up data with SQL",
  reliant_cloud: "Your apps on Reliant Cloud",
  sentry: "Read and triage errors",
  serena: "Search and refactor code",
  slack: "Post and read messages",
  stripe: "Customers and payments",
  twilio: "Text messages",
};

/** The order accounts are offered in; unlisted ones follow by name, HTTP last. */
const ACCOUNT_ORDER: readonly string[] = [
  "github",
  "slack",
  "gmail",
  "google",
  "google_calendar",
  "google_sheets",
  "twilio",
  "sentry",
  "attio",
  "apollo",
  "cogny",
  "linear",
];
const LAST_ACCOUNT = "http";

/** The order recommended servers are offered in; unlisted ones follow as listed. */
const TOOL_ORDER: readonly string[] = ["playwright", "chrome-devtools", "postgres", "serena", "context7", "linear", "aws", "stripe", "github"];

/** The order an owner's products are named in; unlisted ones follow by name. */
const PRODUCT_ORDER: readonly string[] = ["google_drive", "google_docs", "google_slides", "google_tasks", "google_chat"];

export type ConnectorStatus =
  | "needs_attention"
  | "needs_reauth"
  | "revoked"
  | "disconnected"
  | "needs_setup"
  | "machine_silent"
  | "off"
  | "unknown"
  | "connected";

/**
 * An account that is no saved connection: on a hosted deployment, GitHub is
 * the account linked to the person's Reliant account (the delegated method),
 * and nothing about it is stored as a Connection.
 */
export interface LinkedAccount {
  /** Unset when GitHub could not be asked. */
  login?: string;
  needsReconnect: boolean;
  /** The GitHub App is installed nowhere, so no repository is in reach. */
  needsInstall: boolean;
}

/** Where one half of a connector works, and whether it needs a machine. */
export interface Reach {
  kind: "you" | "org" | "you-and-org" | "machine" | "project";
  /** "You, in all projects", "Only in shop", "All projects on alex-laptop". */
  label: string;
  needsMachine: boolean;
}

export interface Connector {
  /** The integration id, or "mcp:<server name>" for a server of its own. */
  key: string;
  name: string;
  /** Its integration, when it has an account half. */
  integration?: Integration;
  /** The mark: an integration id, or a server or recommended entry name. */
  icon: { integrationId?: string; serverName?: string };
  /** The accounts, the person's own first (default first, then by name), then the org's. */
  connections: Connection[];
  /** The account linked to the person's Reliant account, if this service uses it. */
  linked?: LinkedAccount;
  /** Products that use this service's connection (Google Docs through Google). */
  products: Integration[];
  /** The MCP servers that are this service. */
  servers: MCPServer[];
  /** The service's recommended MCP server, when none of `servers` is it yet. */
  mcpEntry?: RecommendedServer;
  /** A server of the person's own already holds `mcpEntry`'s name, so it cannot be set up. */
  mcpNameTaken: boolean;
  /** A server of the person's own: not one Reliant recommends. */
  custom: boolean;
  status: ConnectorStatus;
  /** The line under the name. */
  detail: string;
  reach: Reach[];
}

export type AttentionItem =
  | { kind: "server"; key: string; connectorKey: string; name: string; server: MCPServer & { attention: NonNullable<MCPServer["attention"]> } }
  | { kind: "linked"; key: string; connectorKey: string; name: string }
  | {
      kind: "account";
      key: string;
      connectorKey: string;
      name: string;
      connection: Connection;
      integration?: Integration;
      /** Whether the caller may change it: their own, or an org's as its admin. */
      canManage: boolean;
      /** The automations that name it. */
      automations: Trigger[];
    };

export interface AddEntry {
  /** "account:<integration id>" or "tool:<recommended name>". */
  key: string;
  kind: "account" | "tool";
  name: string;
  blurb: string;
  icon: { integrationId?: string; serverName?: string };
  integration?: Integration;
  products: Integration[];
  /** A tool entry, or an account's other way to connect. */
  mcpEntry?: RecommendedServer;
  mcpNameTaken: boolean;
}

export interface UnavailableAccount {
  key: string;
  name: string;
  blurb: string;
  icon: { integrationId?: string; serverName?: string };
  products: Integration[];
}

export interface ConnectorsInput {
  /** The caller's connections, and the active org's. */
  connections: readonly Connection[];
  integrations: readonly Integration[];
  servers: readonly MCPServer[];
  recommended: readonly RecommendedServer[];
  automations: readonly Trigger[];
  org?: { id: string; name: string; canAdminister: boolean };
  projectName?: string;
  /** A machine's name, or undefined when it isn't known. Never a guess. */
  machineName: (daemonId: string) => string | undefined;
  /** Set only where GitHub is delegated and an account is linked. */
  linkedGitHub?: LinkedAccount;
}

export interface ConnectorsModel {
  connectors: Connector[];
  attention: AttentionItem[];
  add: { accounts: AddEntry[]; tools: AddEntry[] };
  unavailable: UnavailableAccount[];
  /** The featured account entries a first visit opens with (also in `add.accounts`). */
  featured: AddEntry[];
}

// ── Helpers ─────────────────────────────────────────────────────────────────

/** The automations that name a connection, by connection id. */
export function automationsByConnection(triggers: readonly Trigger[]): Map<string, Trigger[]> {
  const out = new Map<string, Trigger[]>();
  for (const trigger of triggers) {
    if (!trigger.connectionId) continue;
    out.set(trigger.connectionId, [...(out.get(trigger.connectionId) ?? []), trigger]);
  }
  return out;
}

/** "Used by Nightly triage and PR review" / "Used by 4 automations" / "". */
export function usedBySentence(automations: readonly Trigger[]): string {
  if (automations.length === 0) return "";
  if (automations.length <= 2) return `Used by ${automations.map((a) => a.name || "an unnamed automation").join(" and ")}`;
  return `Used by ${automations.length} automations`;
}

/** The integrations someone can connect: they take a credential of some kind. */
export function connectableIntegrations(integrations: readonly Integration[]): Integration[] {
  return integrations.filter((integration) => integration.methods.some((method) => method.kind !== "none"));
}

/** A pasted-credential connection to an integration that requires hosts, made before it did. */
export function isUnpinned(connection: Connection, integration: Integration | undefined): boolean {
  return (
    !!integration?.requiresAllowedHosts &&
    (connection.authKind === "api_key" || connection.authKind === "basic") &&
    (connection.allowedHosts ?? []).length === 0
  );
}

/** Who a person signs in with for an integration: Gmail's sign-in is Google's. */
export function providerName(integrationId: string, displayName: string): string {
  return integrationId === "gmail" || integrationId === "google" || integrationId.startsWith("google_") ? "Google" : displayName;
}

/**
 * Why a connection needs signing in again, as a sentence. The server sends a
 * class ("invalid_grant"), which means nothing to a person and is never shown;
 * a reason it words as a sentence is shown as it is.
 */
export function reauthSentence(statusReason: string, provider: string): string {
  if (statusReason === "no_refresh_token") return `The saved sign-in expired and ${provider} gave no way to renew it.`;
  if (statusReason === "invalid_client") return `Reliant's registration with ${provider} is no longer accepted.`;
  if (/\s/.test(statusReason.trim()) && !/[a-z]_[a-z]/.test(statusReason)) return statusReason;
  return `${provider} stopped accepting the saved sign-in.`;
}

/** What a failed Test says, from the server's error class. */
export function testFailureSentence(errorClass: string, provider: string): string {
  if (errorClass === "unreachable") return `Reliant couldn't reach ${provider}. Try again in a moment.`;
  if (errorClass === "no_probe") return `${provider} has no way to check it.`;
  return `${provider} did not accept it. Sign in again, or remove it.`;
}

/** "Google Docs" under Google is "Docs". */
export function productShortName(product: Integration, owner: string): string {
  return product.displayName.startsWith(`${owner} `) ? product.displayName.slice(owner.length + 1) : product.displayName;
}

/** "Drive, Docs, Slides, Tasks and Chat, with one Google sign-in". */
export function productsSentence(products: readonly Integration[], owner: string): string {
  const names = products.map((product) => productShortName(product, owner));
  if (names.length === 0) return "";
  const list = names.length === 1 ? names[0] : `${names.slice(0, -1).join(", ")} and ${names[names.length - 1]}`;
  return `${list}, with one ${owner} sign-in`;
}

function rank(order: readonly string[], id: string): number {
  const at = order.indexOf(id);
  return at === -1 ? order.length : at;
}

function byAccountOrder(a: { id: string; displayName: string }, b: { id: string; displayName: string }): number {
  return (
    Number(a.id === LAST_ACCOUNT) - Number(b.id === LAST_ACCOUNT) ||
    rank(ACCOUNT_ORDER, a.id) - rank(ACCOUNT_ORDER, b.id) ||
    a.displayName.localeCompare(b.displayName)
  );
}

const accountName = (connection: Connection) => connection.accountLabel || connection.name;

function sortedConnections(connections: readonly Connection[]): Connection[] {
  return [...connections].sort(
    (a, b) =>
      Number(a.ownerKind === "org") - Number(b.ownerKind === "org") ||
      Number(b.isDefault) - Number(a.isDefault) ||
      a.name.localeCompare(b.name),
  );
}

function serverStatus(server: MCPServer, entry: RecommendedServer | undefined): ConnectorStatus {
  if (server.attention) return "needs_attention";
  if (!server.enabled) return "off";
  if (isMcpServerStatusUnknown(server)) return "machine_silent";
  if (server.connected) return "connected";
  return entry?.setupRequired ? "needs_setup" : "disconnected";
}

function connectionStatus(connection: Connection): ConnectorStatus {
  if (connection.status === "needs_reauth") return "needs_reauth";
  if (connection.status === "revoked") return "revoked";
  return connection.status === "unknown" ? "unknown" : "connected";
}

/** Worst first: what a row with several halves says. */
const STATUS_ORDER: readonly ConnectorStatus[] = [
  "needs_attention",
  "needs_reauth",
  "revoked",
  "disconnected",
  "needs_setup",
  "machine_silent",
  "unknown",
  "connected",
  "off",
];

const worstStatus = (statuses: readonly ConnectorStatus[]): ConnectorStatus =>
  [...statuses].sort((a, b) => STATUS_ORDER.indexOf(a) - STATUS_ORDER.indexOf(b))[0] ?? "connected";

function linkedStatus(linked: LinkedAccount): ConnectorStatus {
  if (linked.needsReconnect) return "needs_reauth";
  return linked.needsInstall ? "needs_setup" : "connected";
}

/** Whether a connector has an account half to show. */
export function hasAccount(connector: Pick<Connector, "connections" | "linked">): boolean {
  return connector.connections.length > 0 || !!connector.linked;
}

function accountReach(connections: readonly Connection[], orgName: string, linked: boolean): Reach[] {
  const mine = linked || connections.some((c) => c.ownerKind === "user");
  const org = connections.some((c) => c.ownerKind === "org");
  if (mine && org) return [{ kind: "you-and-org", label: `You and everyone at ${orgName}`, needsMachine: false }];
  if (org) return [{ kind: "org", label: `Everyone at ${orgName}`, needsMachine: false }];
  if (mine) return [{ kind: "you", label: "You, in all projects", needsMachine: false }];
  return [];
}

/** Where a server works: every project on one machine, or this project only. */
export function serverReachLabel(server: Pick<MCPServer, "scope" | "daemonId">, projectName: string, machine: string | undefined): string {
  if (server.scope === ConfigScope.GLOBAL) return `All projects on ${machine ?? "this machine"}`;
  return `Only in ${projectName}`;
}

function toolCount(n: number): string {
  return n === 1 ? "1 tool" : `${n} tools`;
}

function detailOf(connector: Omit<Connector, "detail" | "reach">, used: Map<string, Trigger[]>, machine: string | undefined): string {
  const { connections, linked, servers, custom, status } = connector;
  const names = [...(linked ? [linked.login ?? "your linked account"] : []), ...connections.map(accountName)];
  if (names.length > 0 && servers.length > 0) {
    const accounts = names.length === 1 ? "1 account" : `${names.length} accounts`;
    return `${accounts} and ${servers.length === 1 ? "an MCP server" : `${servers.length} MCP servers`}`;
  }
  if (names.length > 1) {
    return names.length <= 3 ? `${names.length} accounts: ${names.join(", ")}` : `${names.length} accounts`;
  }
  if (linked) return [linked.login, "Linked to your Reliant account"].filter(Boolean).join(" · ");
  if (connections.length === 1) {
    return [accountName(connections[0]!), usedBySentence(used.get(connections[0]!.id) ?? [])].filter(Boolean).join(" · ");
  }
  if (status === "machine_silent") return `Works again when ${machine ?? "the machine"} is back`;
  if (status === "off") return custom ? "Turned off · Custom" : "Turned off";
  const tools = toolCount(servers.reduce((sum, server) => sum + server.toolCount, 0));
  return [servers.length > 1 ? `${servers.length} servers` : "", tools, custom ? "Custom" : ""].filter(Boolean).join(" · ");
}

// ── The model ───────────────────────────────────────────────────────────────

export function buildConnectors(input: ConnectorsInput): ConnectorsModel {
  const { connections, integrations, servers, recommended, automations, org, machineName, linkedGitHub } = input;
  const projectName = input.projectName || "this project";
  const orgName = org?.name || "your organization";
  const used = automationsByConnection(automations);
  const entryByName = new Map(recommended.map((entry) => [entry.name, entry]));
  const integrationById = new Map(integrations.map((integration) => [integration.id, integration]));

  const productsOf = new Map<string, Integration[]>();
  for (const integration of integrations) {
    if (!integration.connectsThrough || !integrationById.has(integration.connectsThrough)) continue;
    productsOf.set(integration.connectsThrough, [...(productsOf.get(integration.connectsThrough) ?? []), integration]);
  }
  for (const products of productsOf.values()) {
    products.sort((a, b) => rank(PRODUCT_ORDER, a.id) - rank(PRODUCT_ORDER, b.id) || a.displayName.localeCompare(b.displayName));
  }

  // The caller's own, and the active org's: another org's never show.
  const accountsOf = new Map<string, Connection[]>();
  for (const connection of connections) {
    if (connection.ownerKind === "org" && connection.orgId !== org?.id) continue;
    accountsOf.set(connection.integrationId, [...(accountsOf.get(connection.integrationId) ?? []), connection]);
  }

  const connectable = connectableIntegrations(integrations);
  const offered = new Set(connectable.filter((i) => !methodsUnavailableHere(i.methods)).map((i) => i.id));
  const linkedOf = (id: string) => (id === "github" ? linkedGitHub : undefined);
  const isConnected = (id: string) => accountsOf.has(id) || !!linkedOf(id);
  /** Whether a service has an account half at all, here and now. */
  const hasAccountHalf = (id: string) => offered.has(id) || isConnected(id);

  const serversOfService = new Map<string, MCPServer[]>();
  const ownServers: MCPServer[] = [];
  for (const server of [...servers].sort((a, b) => a.name.localeCompare(b.name))) {
    const service = server.recommendedName ? SERVICE_OF_MCP_ENTRY[server.recommendedName] : undefined;
    if (service && hasAccountHalf(service)) serversOfService.set(service, [...(serversOfService.get(service) ?? []), server]);
    else ownServers.push(server);
  }

  const serverNames = new Set(servers.map((server) => server.name));
  const installedEntries = new Set(servers.flatMap((server) => (server.recommendedName ? [server.recommendedName] : [])));
  const otherWayOf = new Map<string, RecommendedServer>();
  for (const entry of recommended) {
    const service = SERVICE_OF_MCP_ENTRY[entry.name];
    if (service && !installedEntries.has(entry.name)) otherWayOf.set(service, entry);
  }

  const nameOfService = (id: string) => integrationById.get(id)?.displayName || integrationDisplayName(id);

  const assemble = (base: Omit<Connector, "detail" | "reach" | "status">): Connector => {
    const status = worstStatus([
      ...base.connections.map(connectionStatus),
      ...(base.linked ? [linkedStatus(base.linked)] : []),
      ...base.servers.map((server) => serverStatus(server, server.recommendedName ? entryByName.get(server.recommendedName) : undefined)),
    ]);
    const silent = base.servers.find((server) => isMcpServerStatusUnknown(server));
    const machine = silent?.daemonId ? machineName(silent.daemonId) : undefined;
    const reach: Reach[] = accountReach(base.connections, orgName, !!base.linked);
    for (const server of base.servers) {
      const label = serverReachLabel(server, projectName, server.daemonId ? machineName(server.daemonId) : undefined);
      if (reach.some((r) => r.needsMachine && r.label === label)) continue;
      reach.push({ kind: server.scope === ConfigScope.GLOBAL ? "machine" : "project", label, needsMachine: true });
    }
    const withStatus = { ...base, status };
    return { ...withStatus, detail: detailOf(withStatus, used, machine), reach };
  };

  const connectors: Connector[] = [];
  for (const id of new Set([...accountsOf.keys(), ...(linkedGitHub ? ["github"] : []), ...serversOfService.keys()])) {
    const integration = integrationById.get(id);
    const mcpEntry = otherWayOf.get(id);
    const own = serversOfService.get(id) ?? [];
    connectors.push(
      assemble({
        key: id,
        name: nameOfService(id),
        integration,
        icon: { integrationId: id },
        connections: sortedConnections(accountsOf.get(id) ?? []),
        linked: linkedOf(id),
        products: productsOf.get(id) ?? [],
        servers: own,
        mcpEntry,
        mcpNameTaken: !!mcpEntry && serverNames.has(mcpEntry.name),
        custom: false,
      }),
    );
  }
  for (const server of ownServers) {
    // A server Reliant flags as its own old install (it names the entry that
    // replaces it, under the same name) is that service, not a custom one.
    const flagged = server.attention?.replacement === server.name ? entryByName.get(server.name) : undefined;
    const entry = (server.recommendedName ? entryByName.get(server.recommendedName) : undefined) ?? flagged;
    connectors.push(
      assemble({
        key: `mcp:${server.name}`,
        name: entry?.displayName || server.name,
        icon: { serverName: server.recommendedName ?? server.name },
        connections: [],
        products: [],
        servers: [server],
        mcpNameTaken: false,
        custom: !entry && !server.attention,
      }),
    );
  }

  const problem = (c: Connector) => (c.status === "needs_attention" ? 0 : c.status === "needs_reauth" ? 1 : 2);
  connectors.sort(
    (a, b) =>
      problem(a) - problem(b) ||
      Number(!hasAccount(a)) - Number(!hasAccount(b)) ||
      a.name.localeCompare(b.name),
  );

  const attention: AttentionItem[] = [];
  const flaggedServers = connectors.flatMap((connector) =>
    connector.servers.flatMap((server) =>
      server.attention ? [{ connector, server: server as MCPServer & { attention: NonNullable<MCPServer["attention"]> } }] : [],
    ),
  );
  flaggedServers.sort((a, b) => a.server.attention.rank - b.server.attention.rank || a.server.name.localeCompare(b.server.name));
  for (const { connector, server } of flaggedServers) {
    attention.push({ kind: "server", key: `server:${server.name}`, connectorKey: connector.key, name: connector.name, server });
  }
  for (const connector of connectors) {
    if (connector.linked?.needsReconnect) {
      attention.push({ kind: "linked", key: `linked:${connector.key}`, connectorKey: connector.key, name: connector.name });
    }
    for (const connection of connector.connections) {
      if (connection.status !== "needs_reauth") continue;
      attention.push({
        kind: "account",
        key: `account:${connection.id}`,
        connectorKey: connector.key,
        name: connector.name,
        connection,
        integration: connector.integration,
        canManage: connection.ownerKind === "user" || !!org?.canAdminister,
        automations: used.get(connection.id) ?? [],
      });
    }
  }

  // Installing a service's MCP server does not connect its account.
  const accounts: AddEntry[] = connectable
    .filter((i) => offered.has(i.id) && !isConnected(i.id))
    .sort(byAccountOrder)
    .map((integration) => {
      const mcpEntry = otherWayOf.get(integration.id);
      return {
        key: `account:${integration.id}`,
        kind: "account",
        name: integration.displayName,
        blurb: BLURBS[integration.id] ?? `Your ${integration.displayName} account`,
        icon: { integrationId: integration.id },
        integration,
        products: productsOf.get(integration.id) ?? [],
        mcpEntry,
        mcpNameTaken: !!mcpEntry && serverNames.has(mcpEntry.name),
      };
    });

  // A recommended server is offered as a tool unless it is set up already, a
  // server of that name exists (setting it up would overwrite it), or its
  // service is offered as an account, which then holds it.
  const tools: AddEntry[] = recommended
    .filter((entry) => {
      if (serverNames.has(entry.name) || installedEntries.has(entry.name)) return false;
      const service = SERVICE_OF_MCP_ENTRY[entry.name];
      return !service || !hasAccountHalf(service);
    })
    .sort((a, b) => rank(TOOL_ORDER, a.name) - rank(TOOL_ORDER, b.name))
    .map((entry) => ({
      key: `tool:${entry.name}`,
      kind: "tool",
      name: entry.displayName || entry.name,
      blurb: BLURBS[entry.name] ?? entry.description,
      icon: { serverName: entry.name },
      products: [],
      mcpEntry: entry,
      mcpNameTaken: false,
    }));

  // A service this deployment cannot offer, and no tool stands for.
  const unavailable: UnavailableAccount[] = connectable
    .filter((i) => !hasAccountHalf(i.id) && !serversOfService.has(i.id))
    .filter((i) => !recommended.some((entry) => SERVICE_OF_MCP_ENTRY[entry.name] === i.id))
    .filter((i) => !ownServers.some((server) => server.recommendedName && SERVICE_OF_MCP_ENTRY[server.recommendedName] === i.id))
    .sort(byAccountOrder)
    .map((i) => ({
      key: `account:${i.id}`,
      name: i.displayName,
      blurb: BLURBS[i.id] ?? `Your ${i.displayName} account`,
      icon: { integrationId: i.id },
      products: productsOf.get(i.id) ?? [],
    }));

  const featured = FEATURED_ACCOUNTS.flatMap((id) => accounts.filter((entry) => entry.integration?.id === id));

  return { connectors, attention, add: { accounts, tools }, unavailable, featured };
}

// ── Search ──────────────────────────────────────────────────────────────────

export interface ConnectorSearchResults {
  connectors: Connector[];
  add: AddEntry[];
  unavailable: UnavailableAccount[];
  total: number;
}

const contains = (query: string, fields: ReadonlyArray<string | undefined>) =>
  fields.some((field) => field?.toLowerCase().includes(query));

/**
 * Everything `query` finds: by name, by what a service is for, by what is
 * inside it (Google's Docs) and by the account names it holds.
 */
export function searchConnectors(model: ConnectorsModel, query: string): ConnectorSearchResults {
  const q = query.trim().toLowerCase();
  const connectors = model.connectors.filter((c) =>
    contains(q, [
      c.name,
      c.integration ? BLURBS[c.integration.id] : undefined,
      ...c.products.map((p) => p.displayName),
      ...c.connections.flatMap((connection) => [connection.name, connection.accountLabel]),
      c.linked?.login,
      ...c.servers.map((server) => server.name),
      c.custom ? "custom" : undefined,
    ]),
  );
  const add = [...model.add.accounts, ...model.add.tools].filter((entry) =>
    contains(q, [entry.name, entry.blurb, entry.mcpEntry?.description, ...entry.products.map((p) => p.displayName)]),
  );
  const unavailable = model.unavailable.filter((entry) => contains(q, [entry.name, entry.blurb, ...entry.products.map((p) => p.displayName)]));
  return { connectors, add, unavailable, total: connectors.length + add.length + unavailable.length };
}
