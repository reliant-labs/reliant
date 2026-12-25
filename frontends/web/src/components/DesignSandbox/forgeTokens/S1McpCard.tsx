/**
 * The MCP server card Settings used to show, at rest, kept for the token
 * sandbox's S1 baseline (Badge and Tag outside .forge-ui). The app no longer
 * renders it: components/Connectors does.
 */

import { AlertCircle, Settings } from "lucide-react";

import Button from "@/components/forge-ui/button";
import { ConfigScope } from "../../../hooks/mcp-queries";
import { cn } from "../../../lib/utils";
import Badge from "../../forge-ui/badge";
import Tag from "../../forge-ui/tag";
import { MCPAvatar } from "../../Settings/mcpAvatar";

const SCOPE_LABELS: Record<ConfigScope, string> = {
  [ConfigScope.UNSPECIFIED]: "Project",
  [ConfigScope.GLOBAL]: "Global",
  [ConfigScope.PROJECT]: "Project",
  [ConfigScope.PROJECT_LOCAL]: "Project (Local)",
};

interface S1McpCardProps {
  name: string;
  displayName?: string;
  connected: boolean;
  enabled?: boolean;
  scope?: ConfigScope;
  toolCount: number;
  resourcesEnabled?: boolean;
  promptsEnabled?: boolean;
  error?: string;
}

export function S1McpCard({
  name,
  displayName,
  connected,
  enabled = true,
  scope = ConfigScope.PROJECT,
  toolCount,
  resourcesEnabled = false,
  promptsEnabled = false,
  error,
}: S1McpCardProps) {
  const title = displayName || name;
  const statusText = !enabled ? "Inactive" : connected ? "Active" : "Disconnected";
  const statusVariant: "warning" | "success" | "error" = !enabled ? "warning" : connected ? "success" : "error";
  const scopeLabel = SCOPE_LABELS[scope];

  return (
    <div className="group rounded-2xl border border-border/70 bg-card/70 hover:bg-card transition-colors px-4 py-3">
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex flex-1 items-start gap-3">
          <MCPAvatar name={title} colorSeedParts={[name, title, scopeLabel]} alt={`${title} icon`} />

          <div className="min-w-0">
            <div className="flex min-w-0 items-center gap-1.5 overflow-hidden whitespace-nowrap">
              <span className="min-w-0 truncate font-medium text-sm">{title}</span>
              <Badge variant={statusVariant} label={statusText} />
              <Tag className="shrink-0 max-w-[8rem] truncate">{scopeLabel}</Tag>
            </div>

            <div className="mt-1 flex min-h-5 items-center gap-2 overflow-hidden text-xs text-muted-foreground">
              <button type="button" className="shrink-0 cursor-not-allowed text-xs text-muted-foreground underline-offset-2 opacity-70" disabled>
                {`${toolCount} tools`}
              </button>
              {resourcesEnabled && <Tag className="shrink-0">Resources</Tag>}
              {promptsEnabled && <Tag className="shrink-0">Prompts</Tag>}
            </div>

            {error && (
              <div className="mt-2 inline-flex max-w-full items-start gap-1.5 rounded-md border border-destructive/20 bg-destructive/5 px-2 py-1 text-xs text-destructive-ink">
                <AlertCircle className="mt-0.5 h-3.5 w-3.5 shrink-0" />
                <span className="line-clamp-2 break-words">{error}</span>
              </div>
            )}
          </div>
        </div>

        <div className="relative shrink-0">
          <Button
            type="button"
            variant="ghost"
            size="md"
            className={cn("opacity-100 sm:opacity-0 sm:group-hover:opacity-100 sm:focus-visible:opacity-100")}
            icon={<Settings />}
            aria-label={`Server settings for ${title}`}
          />
        </div>
      </div>
    </div>
  );
}
