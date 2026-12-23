import { Search } from "lucide-react";
import { useCallback, useMemo, useState } from "react";
import { type MCPServer, type RecommendedServer, ConfigScope, isMcpServerStatusUnknown } from "../../hooks/mcp-queries";
import Input from "../forge-ui/input";
import Button from "@/components/forge-ui/button";
import { MCPAttentionPanel, type AttentionServer } from "./MCPAttentionPanel";
import { MCPServerListItem } from "./MCPServerListItem";
import { MCPTabs } from "./MCPTabs";
import { getMcpIconUrl } from "./mcpAvatar";
import { recommendedEntryFor } from "./mcpRecommendedMatch";

type InstalledStatusFilter = "all" | "active" | "inactive" | "disconnected" | "needs-setup";

// A server whose status is unknown (the machine gave no report) is not
// disconnected: it counts only under All.
function isDisconnected(server: MCPServer): boolean {
  return server.enabled && !server.connected && !isMcpServerStatusUnknown(server);
}

interface MCPInstalledTabProps {
  installedServers: MCPServer[];
  recommendedServers: RecommendedServer[];
  onConfigure: (server: MCPServer) => void;
  onRestart: (name: string) => void;
  onToggleEnabled: (name: string, enabled: boolean) => void;
  onMoveScope: (name: string, scope: ConfigScope) => void;
  onViewTools: (name: string) => void;
  onRemove: (name: string) => void;
  /** Replace on a server that needs attention (MCPServer.attention). */
  onReplace?: (server: AttentionServer) => void;
  /** Servers whose attention fix is in flight. */
  attentionBusy?: ReadonlySet<string>;
  onGoToDiscover: () => void;
  loadingActions?: Record<string, "configure" | "restart" | "remove" | "toggle" | "scope" | "tools" | null>;
}

export function MCPInstalledTab({
  installedServers,
  recommendedServers,
  onConfigure,
  onRestart,
  onToggleEnabled,
  onMoveScope,
  onViewTools,
  onRemove,
  onReplace,
  attentionBusy,
  onGoToDiscover,
  loadingActions = {},
}: MCPInstalledTabProps) {
  const [query, setQuery] = useState("");
  const [statusFilter, setStatusFilter] = useState<InstalledStatusFilter>("all");

  const recommendedByName = useMemo(() => {
    return new Map(recommendedServers.map((server) => [server.name, server]));
  }, [recommendedServers]);

  // Only a server that runs its recommended entry is set up through that
  // entry's fields; one that merely shares the name is not "needing setup".
  const hasSetupRequired = useCallback(
    (server: MCPServer): boolean => {
      const recommended = recommendedEntryFor(server, recommendedByName);
      return Boolean(recommended?.setupRequired);
    },
    [recommendedByName],
  );

  const displayNameFor = useCallback(
    (server: MCPServer) =>
      server.serverInfo?.name || recommendedEntryFor(server, recommendedByName)?.displayName || server.name,
    [recommendedByName],
  );

  const normalizedQuery = query.trim().toLowerCase();

  const filteredServers = useMemo(() => {
    return installedServers.filter((server) => {
      const displayName = server.serverInfo?.name || "";
      const matchesSearch =
        normalizedQuery.length === 0 ||
        server.name.toLowerCase().includes(normalizedQuery) ||
        displayName.toLowerCase().includes(normalizedQuery);

      if (!matchesSearch) {
        return false;
      }

      const disconnected = isDisconnected(server);
      const needsSetup = disconnected && hasSetupRequired(server);

      switch (statusFilter) {
        case "active":
          return server.enabled && server.connected;
        case "inactive":
          return !server.enabled;
        case "disconnected":
          return disconnected;
        case "needs-setup":
          return needsSetup;
        case "all":
        default:
          return true;
      }
    });
  }, [installedServers, normalizedQuery, statusFilter, hasSetupRequired]);

  const activeCount = useMemo(
    () => installedServers.filter((server) => server.enabled && server.connected).length,
    [installedServers],
  );

  const inactiveCount = useMemo(
    () => installedServers.filter((server) => !server.enabled).length,
    [installedServers],
  );

  const disconnectedCount = useMemo(
    () => installedServers.filter(isDisconnected).length,
    [installedServers],
  );

  const needsSetupCount = useMemo(
    () =>
      installedServers.filter(
        (server) => isDisconnected(server) && hasSetupRequired(server),
      ).length,
    [installedServers, hasSetupRequired],
  );

  const tabItems = useMemo(
    () => [
      { id: "all", label: "All", shortLabel: "All", count: installedServers.length },
      {
        id: "active",
        label: "Active",
        shortLabel: "On",
        count: activeCount,
      },
      {
        id: "inactive",
        label: "Inactive",
        shortLabel: "Off",
        count: inactiveCount,
      },
      {
        id: "disconnected",
        label: "Disconnected",
        shortLabel: "Down",
        count: disconnectedCount,
      },
      {
        id: "needs-setup",
        label: "Needs Setup",
        shortLabel: "Setup",
        count: needsSetupCount,
      },
    ],
    [installedServers.length, activeCount, inactiveCount, disconnectedCount, needsSetupCount],
  );

  return (
    <div className="space-y-4">
      <MCPAttentionPanel
        servers={installedServers}
        onReplace={(server) => onReplace?.(server)}
        onRemove={onRemove}
        busy={attentionBusy}
        displayNameFor={displayNameFor}
      />

      <div className="forge-ui relative">
        <Search
          className="pointer-events-none absolute left-3 top-1/2 h-4 w-4 -translate-y-1/2 text-ink-muted"
          aria-hidden="true"
        />
        <Input
          type="search"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Search installed servers"
          aria-label="Search installed MCP servers"
          className="pl-10"
        />
      </div>

      <MCPTabs
        tabs={tabItems}
        activeTab={statusFilter}
        onTabChange={(tabId) => setStatusFilter(tabId as InstalledStatusFilter)}
      />

      <div
        role="tabpanel"
        id={`mcp-tabpanel-${statusFilter}`}
        aria-labelledby={`mcp-tab-${statusFilter}`}
        className="space-y-3"
      >
        {filteredServers.length > 0 ? (
          <div className="grid grid-cols-1 lg:grid-cols-2 gap-2.5">
            {filteredServers.map((server) => {
              const displayName = displayNameFor(server);
              const needsSetup = isDisconnected(server) && hasSetupRequired(server);

              return (
                <MCPServerListItem
                  key={server.name}
                  name={server.name}
                  displayName={displayName}
                  connected={server.connected}
                  statusUnknown={isMcpServerStatusUnknown(server)}
                  enabled={server.enabled}
                  scope={server.scope}
                  toolCount={server.toolCount}
                  resourcesEnabled={server.resourcesEnabled}
                  promptsEnabled={server.promptsEnabled}
                  error={server.lastError}
                  needsSetup={needsSetup}
                  needsAttention={Boolean(server.attention)}
                  iconSrc={getMcpIconUrl(server.name)}
                  avatarSeedParts={[server.name, displayName, String(server.scope)]}
                  onConfigure={() => onConfigure(server)}
                  onRestart={() => onRestart(server.name)}
                  onToggleEnabled={(enabled) => onToggleEnabled(server.name, enabled)}
                  onMoveScope={(scope) => onMoveScope(server.name, scope)}
                  onViewTools={() => onViewTools(server.name)}
                  onRemove={() => onRemove(server.name)}
                  loadingAction={loadingActions[server.name] ?? null}
                />
              );
            })}
          </div>
        ) : (
          <div className="rounded-xl border border-dashed border-border/70 bg-background p-8 text-center">
            <h3 className="text-sm font-semibold text-foreground">No servers match your current view</h3>
            <p className="mt-1 text-sm text-muted-foreground">
              Try a different search or filter, or install a new MCP server from Discover.
            </p>
            <div className="mt-4">
              <Button type="button" size="sm" onClick={onGoToDiscover}>
                Go to Discover
              </Button>
            </div>
          </div>
        )}
      </div>
    </div>
  );
}
