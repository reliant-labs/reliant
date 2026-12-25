// Copyright (c) 2026 Reliant Labs

/**
 * What the Connectors page reads, and the model it makes of it
 * (lib/connectors.ts). The two halves load and fail on their own: accounts
 * (ConnectionService) need no project or machine; tools (MCPService) are read
 * for the app's current project.
 */

import { useMemo } from "react";

import {
  useAllConnections,
  useIntegrations,
  type Connection,
  type Integration,
} from "@/hooks/connection-queries";
import { useMcpRecommended, useMcpServers, type MCPServer, type RecommendedServer } from "@/hooks/mcp-queries";
import { useTriggers } from "@/hooks/trigger-queries";
import { useGitHubCredential } from "@/hooks/useGitHubCredential";
import { useDaemonList } from "@/hooks/useOnboardingQueries";
import { useActiveOrg } from "@/hooks/useOrgs";
import { buildConnectors } from "@/lib/connectors";
import { machineDisplayName } from "@/lib/machineName";
import { canAdministerMembers } from "@/services/controlPlane/members";
import { useProjectStore } from "@/store/projectStore";

const NO_CONNECTIONS: Connection[] = [];
const NO_INTEGRATIONS: Integration[] = [];
const NO_SERVERS: MCPServer[] = [];
const NO_RECOMMENDED: RecommendedServer[] = [];

export function useConnectorsData() {
  const project = useProjectStore((state) => state.currentProject);
  const projectId = project?.id ?? null;

  const connections = useAllConnections();
  const integrations = useIntegrations();
  const triggers = useTriggers(undefined);
  const { active: activeOrg } = useActiveOrg();
  const servers = useMcpServers(projectId);
  const recommended = useMcpRecommended(projectId);

  // Where GitHub is delegated, the account is the one linked to the person's
  // Reliant account: no connection row says so.
  const delegatedGitHub = !!integrations.data?.some(
    (integration) => integration.id === "github" && integration.methods.some((method) => method.kind === "delegated" && method.available),
  );
  const github = useGitHubCredential({ enabled: delegatedGitHub });
  const githubLinked = delegatedGitHub && github.hasToken;
  const githubLogin = github.accountLogin;
  const githubNeedsReconnect = github.health === "needsReconnect" || github.health === "expired";
  const githubNeedsInstall = github.kind === "github_app" && github.installations.length === 0;
  const githubChecking = delegatedGitHub && github.isLoading;

  const serverList = servers.data ?? NO_SERVERS;
  // Machines are read only to name the ones a server says it is on.
  const daemons = useDaemonList({ enabled: serverList.some((server) => !!server.daemonId), refetchInterval: false });

  const org = activeOrg ? { id: activeOrg.id, name: activeOrg.name, canAdminister: canAdministerMembers(activeOrg.role) } : undefined;
  const orgId = org?.id;
  const orgName = org?.name;
  const canAdminister = org?.canAdminister ?? false;

  const model = useMemo(
    () =>
      buildConnectors({
        connections: connections.data ?? NO_CONNECTIONS,
        integrations: integrations.data ?? NO_INTEGRATIONS,
        servers: serverList,
        recommended: recommended.data ?? NO_RECOMMENDED,
        automations: triggers.data ?? [],
        org: orgId ? { id: orgId, name: orgName ?? "", canAdminister } : undefined,
        projectName: project?.name,
        machineName: (daemonId) => {
          const machine = daemons.data?.find((entry) => entry.daemonId === daemonId);
          return machine ? machineDisplayName(machine) : undefined;
        },
        linkedGitHub: githubLinked ? { login: githubLogin, needsReconnect: githubNeedsReconnect, needsInstall: githubNeedsInstall } : undefined,
      }),
    [connections.data, integrations.data, serverList, recommended.data, triggers.data, orgId, orgName, canAdminister, project?.name, daemons.data, githubLinked, githubLogin, githubNeedsReconnect, githubNeedsInstall],
  );

  const accountsError = connections.error ?? integrations.error;
  const toolsError = servers.error ?? recommended.error;
  const toolsLoaded = servers.isSuccess && recommended.isSuccess;

  return {
    model,
    project,
    org,
    machineName: (daemonId: string | undefined) => {
      const machine = daemonId ? daemons.data?.find((entry) => entry.daemonId === daemonId) : undefined;
      return machine ? machineDisplayName(machine) : undefined;
    },
    integrations: integrations.data ?? NO_INTEGRATIONS,
    connections: connections.data ?? NO_CONNECTIONS,
    servers: serverList,
    recommended: recommended.data ?? NO_RECOMMENDED,
    triggers: triggers.data ?? [],
    accounts: {
      loading: connections.isLoading || integrations.isLoading || githubChecking,
      loaded: connections.isSuccess && integrations.isSuccess && !githubChecking,
      /** Set only while there is no retry in flight. */
      error: accountsError && !connections.isFetching && !integrations.isFetching ? accountsError : null,
      retry: () => {
        void connections.refetch();
        void integrations.refetch();
      },
    },
    /** The linked account could not be read, so whether GitHub is connected is unknown. */
    githubError: delegatedGitHub && github.isError ? { retry: () => void github.refresh() } : null,
    githubInstallUrl: github.installUrl,
    tools: {
      loading: !!projectId && !toolsLoaded && (servers.isFetching || recommended.isFetching),
      loaded: toolsLoaded,
      refreshing: toolsLoaded && (servers.isFetching || recommended.isFetching),
      error: toolsError && !servers.isFetching && !recommended.isFetching ? toolsError : null,
      errorUpdatedAt: Math.max(servers.errorUpdatedAt, recommended.errorUpdatedAt),
      retry: () => {
        void servers.refetch();
        void recommended.refetch();
      },
    },
  };
}

export type ConnectorsData = ReturnType<typeof useConnectorsData>;
