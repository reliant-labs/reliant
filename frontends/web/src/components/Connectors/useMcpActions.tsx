// Copyright (c) 2026 Reliant Labs

/**
 * Everything the Connectors page does with an MCP server — add, replace,
 * turn on and off, restart, move, configure, list its tools, remove — and the
 * dialogs those open (the setup wizard, the custom server form, the tools
 * list). The writes are MCPService's generated mutations, which refetch what
 * the server recorded.
 */

import { useMemo, useState, type ReactNode } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { toast } from "sonner";

import {
  configToProto,
  ConfigScope,
  fetchMcpServerTools,
  type MCPServer,
  type MCPServerConfig,
  type MCPTool,
  type RecommendedServer,
} from "@/hooks/mcp-queries";
import {
  useInstallServer,
  useMoveServerScope,
  useRestartServer,
  useSetServerEnabled,
  useUninstallServer,
  useUpdateServerConfig,
} from "@/hooks/mcp-service-hooks_gen";
import { useScopePreferences, useUpdateScopePreferences } from "@/hooks/settings-queries";
import { reportError } from "@/lib/errorReporting";

import Modal from "../forge-ui/modal";
import { MCPCustomServerModal } from "../Settings/MCPCustomServerModal";
import { MCPSetupWizard } from "../Settings/MCPSetupWizard";
import { editableServerFor } from "../Settings/mcpRecommendedMatch";

export type AttentionServer = MCPServer & { attention: NonNullable<MCPServer["attention"]> };

/** What is in flight for one server. */
export type ServerAction = "restart" | "remove" | "toggle" | "scope" | "tools" | "replace";

type WizardMode = "install" | "edit" | "replace";

/**
 * The config InstallServer is sent for a recommended entry: the entry's own,
 * with the values entered merged over its env template.
 */
function entryInstallConfig(server: RecommendedServer, envConfig: Record<string, string>, overrides?: Partial<MCPServerConfig>): MCPServerConfig {
  const config: MCPServerConfig = { ...server.config };

  const mergedEnv: Record<string, string> = {};
  if (server.config.env) {
    server.config.env.forEach((envVar) => {
      const [key, ...valueParts] = envVar.split("=");
      mergedEnv[key!] = valueParts.join("=");
    });
  }

  Object.entries(envConfig).forEach(([key, value]) => {
    if (value && value.trim()) {
      mergedEnv[key] = value;
    }
  });

  if (Object.keys(mergedEnv).length > 0) {
    config.env = Object.entries(mergedEnv).map(([k, v]) => `${k}=${v}`);
  }

  if (overrides) {
    if (overrides.command !== undefined) config.command = overrides.command;
    if (overrides.args !== undefined) config.args = overrides.args;
    if (overrides.type !== undefined) config.type = overrides.type;
    if (overrides.url !== undefined) config.url = overrides.url;
    if (overrides.headers !== undefined) config.headers = overrides.headers;
  }
  return config;
}

/**
 * The stored values a replacement entry's settings carry over: each of the
 * entry's fields the installed server has a value for under the same key,
 * as listed (masked). InstallServer restores a masked value from the one
 * stored under its key in the same scope, so the secret never reaches here.
 */
function carriedOverSettings(server: MCPServer, entry: RecommendedServer): Record<string, string> {
  const listed = new Map(
    (server.config.env ?? []).map((envVar) => {
      const [key, ...valueParts] = envVar.split("=");
      return [key, valueParts.join("=")] as const;
    }),
  );
  const carried: Record<string, string> = {};
  for (const field of entry.configFields ?? []) {
    const value = listed.get(field.key);
    if (value) carried[field.key] = value;
  }
  return carried;
}

const getErrorMessage = (error: unknown): string => (error instanceof Error ? error.message : String(error));

export interface McpActions {
  /** In flight per server name. */
  busy: Readonly<Record<string, ServerAction>>;
  /** Recommended entries being added, by name. */
  installing: ReadonlySet<string>;
  add: (entry: RecommendedServer) => void;
  addCustom: () => void;
  replace: (server: AttentionServer) => void;
  configure: (server: MCPServer) => void;
  restart: (name: string) => Promise<unknown>;
  /** Resolves true when the server was removed. */
  remove: (name: string) => Promise<boolean>;
  setEnabled: (name: string, enabled: boolean) => Promise<unknown>;
  moveScope: (server: MCPServer, scope: ConfigScope) => Promise<void>;
  viewTools: (name: string) => Promise<unknown>;
  dialogs: ReactNode;
}

export function useMcpActions(projectId: string | null, recommended: readonly RecommendedServer[]): McpActions {
  const queryClient = useQueryClient();
  const installServer = useInstallServer();
  const restartServer = useRestartServer();
  const uninstallServer = useUninstallServer();
  const setServerEnabled = useSetServerEnabled();
  const moveServerScope = useMoveServerScope();
  const updateServerConfig = useUpdateServerConfig();

  const [installing, setInstalling] = useState<ReadonlySet<string>>(new Set());
  const [busy, setBusy] = useState<Record<string, ServerAction>>({});
  const [customOpen, setCustomOpen] = useState(false);
  const [toolsOf, setToolsOf] = useState<{ name: string; tools: MCPTool[] } | null>(null);
  const [wizardServer, setWizardServer] = useState<RecommendedServer | null>(null);
  const [wizardMode, setWizardMode] = useState<WizardMode>("install");
  const [wizardInitialConfig, setWizardInitialConfig] = useState<Record<string, string>>({});
  // replace: the installed server the wizard's entry replaces.
  const [replaceTarget, setReplaceTarget] = useState<AttentionServer | null>(null);

  const { defaultMcpScope } = useScopePreferences().data;
  const { mutateAsync: updatePreferences } = useUpdateScopePreferences();

  const recommendedByName = useMemo(() => new Map(recommended.map((server) => [server.name, server])), [recommended]);

  /** Runs one server's action, marking it busy, and reporting a failure. True when it succeeded. */
  const act = async (name: string, action: ServerAction, run: () => Promise<void>, failed: string) => {
    setBusy((prev) => ({ ...prev, [name]: action }));
    try {
      await run();
      return true;
    } catch (error) {
      console.error(`${failed}:`, error);
      reportError(error, { component: "connectors", operation: action, server_name: name });
      toast.error(`${failed}: ${getErrorMessage(error)}`);
      return false;
    } finally {
      setBusy((prev) => {
        const next = { ...prev };
        delete next[name];
        return next;
      });
    }
  };

  const rememberDefaultScope = async (scope: ConfigScope) => {
    try {
      await updatePreferences({ defaultMcpScope: scope });
    } catch (error) {
      console.error("Failed to persist default MCP scope:", error);
      toast.info("Installed successfully, but failed to remember default scope.");
    }
  };

  const doInstall = async (
    server: RecommendedServer,
    envConfig: Record<string, string>,
    scope: ConfigScope,
    rememberScope: boolean,
    options?: { configOverrides?: Partial<MCPServerConfig> },
  ) => {
    if (!projectId) return;
    setInstalling((prev) => new Set(prev).add(server.name));
    try {
      const response = await installServer.mutateAsync({
        projectId,
        name: server.name,
        config: configToProto(entryInstallConfig(server, envConfig, options?.configOverrides)),
        scope,
      });
      if (!response.success) throw new Error(response.message || "MCP server failed to start after saving configuration");
      if (rememberScope) await rememberDefaultScope(scope);
      toast.success(`${server.displayName} installed successfully`);
    } catch (error) {
      console.error("Failed to install server:", error);
      reportError(error, { component: "connectors", operation: "install", server_name: server.displayName });
      toast.error(`Failed to install ${server.displayName}: ${getErrorMessage(error)}`);
      throw error;
    } finally {
      setInstalling((prev) => {
        const next = new Set(prev);
        next.delete(server.name);
        return next;
      });
    }
  };

  /**
   * Replace an installed server that needs attention with the recommended
   * entry that replaces it: InstallServer with the entry's config, under the
   * server's own name and in the scope it is listed from, its stored values
   * carried over masked. A replacement that does not start is undone by the
   * server, which puts the old one back.
   */
  const doReplace = async (server: AttentionServer, entry: RecommendedServer, envConfig: Record<string, string>) => {
    if (!projectId) return;
    setBusy((prev) => ({ ...prev, [server.name]: "replace" }));
    try {
      const response = await installServer.mutateAsync({
        projectId,
        name: server.name,
        config: configToProto(entryInstallConfig(entry, envConfig)),
        scope: server.scope,
      });
      if (!response.success) throw new Error(response.message || "The new server did not start");
      toast.success(`${server.name} now runs ${entry.displayName}'s recommended server`);
    } catch (error) {
      console.error("Failed to replace server:", error);
      reportError(error, { component: "connectors", operation: "replace", server_name: server.name });
      toast.error(`Failed to replace ${server.name}: ${getErrorMessage(error)}`);
      throw error;
    } finally {
      setBusy((prev) => {
        const next = { ...prev };
        delete next[server.name];
        return next;
      });
    }
  };

  const closeWizard = () => {
    setWizardServer(null);
    setReplaceTarget(null);
  };

  const openWizard = (mode: WizardMode, entry: RecommendedServer, current: Record<string, string>) => {
    setWizardMode(mode);
    setWizardInitialConfig(current);
    setWizardServer(entry);
  };

  const replace = (server: AttentionServer) => {
    const entry = server.attention.replacement ? recommendedByName.get(server.attention.replacement) : undefined;
    if (!entry) {
      toast.error(`The server that replaces ${server.name} is not available`);
      return;
    }
    const carried = carriedOverSettings(server, entry);
    if (server.attention.needsSetup) {
      setReplaceTarget(server);
      openWizard("replace", entry, carried);
      return;
    }
    // A failure is reported by doReplace; the panel stays as it was.
    void doReplace(server, entry, carried).catch(() => undefined);
  };

  const configure = (server: MCPServer) => {
    const editable = editableServerFor(server, recommendedByName);
    if (!editable) {
      toast.info("This server has no settings to edit");
      return;
    }
    const currentEnv: Record<string, string> = {};
    for (const envVar of server.config.env ?? []) {
      const [key, ...valueParts] = envVar.split("=");
      const value = valueParts.join("=");
      if (!value.includes("_reliant_shared_demo_")) currentEnv[key!] = value;
    }
    openWizard("edit", editable, currentEnv);
  };

  const restart = (name: string) =>
    act(
      name,
      "restart",
      async () => {
        if (!projectId) return;
        await restartServer.mutateAsync({ projectId, name });
        toast.success("Server restarted successfully");
      },
      "Failed to restart server",
    );

  const remove = (name: string) =>
    act(
      name,
      "remove",
      async () => {
        if (!projectId) return;
        await uninstallServer.mutateAsync({ projectId, name });
        toast.success("Server removed successfully");
      },
      "Failed to uninstall server",
    );

  const setEnabled = (name: string, enabled: boolean) =>
    act(
      name,
      "toggle",
      async () => {
        if (!projectId) return;
        const response = await setServerEnabled.mutateAsync({ projectId, name, enabled });
        if (!response.success) throw new Error(response.message || "Failed to update server state");
        toast.success(enabled ? "Server enabled" : "Server disabled");
      },
      `Failed to ${enabled ? "enable" : "disable"} server`,
    );

  const moveScope = async (server: MCPServer, scope: ConfigScope) => {
    if (server.scope === scope) return;
    await act(
      server.name,
      "scope",
      async () => {
        if (!projectId) return;
        const response = await moveServerScope.mutateAsync({ projectId, name: server.name, scope });
        if (!response.success) throw new Error(response.message || "Failed to move server scope");
        toast.success("Where it works is updated");
      },
      "Failed to change where it works",
    );
  };

  const viewTools = (name: string) =>
    act(
      name,
      "tools",
      async () => {
        if (!projectId) return;
        setToolsOf({ name, tools: await fetchMcpServerTools(queryClient, projectId, name) });
      },
      "Failed to load tools",
    );

  const handleWizardInstall = async (
    envConfig: Record<string, string>,
    scope: ConfigScope,
    rememberScope: boolean,
    options?: { configOverrides?: Partial<MCPServerConfig> },
  ) => {
    if (!wizardServer) return;
    if (wizardMode === "replace" && replaceTarget) {
      await doReplace(replaceTarget, wizardServer, envConfig);
      closeWizard();
      return;
    }
    await doInstall(wizardServer, envConfig, scope, rememberScope, options);
    setWizardServer(null);
  };

  const handleWizardUpdate = async (envConfig: Record<string, string>) => {
    if (!projectId || !wizardServer) return;
    const filtered = Object.fromEntries(Object.entries(envConfig).filter(([, value]) => value && value.trim()));
    try {
      await updateServerConfig.mutateAsync({ projectId, name: wizardServer.name, env: filtered });
      toast.success("Configuration updated successfully");
      setWizardServer(null);
    } catch (error) {
      console.error("Failed to update configuration:", error);
      reportError(error, { component: "connectors", operation: "wizard_update", server_name: wizardServer.name });
      toast.error(`Failed to update configuration: ${getErrorMessage(error)}`);
      throw error;
    }
  };

  const installCustom = async (
    name: string,
    config: { command: string; args?: string[]; env?: string[]; headers?: Record<string, string>; type: string; url?: string },
    scope: ConfigScope,
    rememberScope: boolean,
  ) => {
    if (!projectId) return;
    const response = await installServer.mutateAsync({ projectId, name, config: configToProto(config), scope });
    if (!response.success) throw new Error(response.message || "MCP server failed to start after saving configuration");
    if (rememberScope) await rememberDefaultScope(scope);
    toast.success(`Custom MCP server "${name}" installed`);
  };

  const dialogs = (
    <>
      {wizardServer && (
        <MCPSetupWizard
          mode={wizardMode}
          server={wizardServer}
          currentConfig={wizardInitialConfig}
          defaultScope={defaultMcpScope}
          onInstall={handleWizardInstall}
          onUpdate={handleWizardUpdate}
          onClose={closeWizard}
          replaceName={replaceTarget?.name}
          replaceNote={replaceTarget?.attention.setupNote}
        />
      )}

      {customOpen && (
        <MCPCustomServerModal
          defaultScope={defaultMcpScope}
          onClose={() => setCustomOpen(false)}
          onSave={async (name, config, scope, rememberScope) => {
            await installCustom(name, config, scope, rememberScope);
            setCustomOpen(false);
          }}
        />
      )}

      {toolsOf && (
        <Modal open onClose={() => setToolsOf(null)} size="md" title={`${toolsOf.name} tools`}>
          {toolsOf.tools.length === 0 ? (
            <p className="text-sm text-muted-foreground">No tools are currently available for this server.</p>
          ) : (
            <div className="space-y-2">
              {toolsOf.tools.map((tool) => (
                <div key={tool.name} className="rounded-md border border-border/70 p-3">
                  <p className="break-words text-sm font-semibold text-foreground">{tool.name}</p>
                  {tool.description ? (
                    <p className="mt-1 text-xs text-muted-foreground">{tool.description}</p>
                  ) : (
                    <p className="mt-1 text-xs italic text-muted-foreground">No description provided.</p>
                  )}
                </div>
              ))}
            </div>
          )}
        </Modal>
      )}
    </>
  );

  return {
    busy,
    installing,
    add: (entry) => openWizard("install", entry, {}),
    addCustom: () => setCustomOpen(true),
    replace,
    configure,
    restart,
    remove,
    setEnabled,
    moveScope,
    viewTools,
    dialogs,
  };
}
