import { AlertTriangle, Trash2 } from "lucide-react";
import { useMemo } from "react";
import { MCPAttentionFix, MCPAttentionSeverity, type MCPServer } from "../../hooks/mcp-queries";
import { cn } from "../../lib/utils";
import Button from "@/components/forge-ui/button";
import { MCPAvatar, getMcpIconUrl } from "./mcpAvatar";

/** An installed server the server flagged (MCPServer.attention), with its fix. */
export type AttentionServer = MCPServer & { attention: NonNullable<MCPServer["attention"]> };

/** The installed servers that need attention, worst first. */
export function serversNeedingAttention(servers: MCPServer[]): AttentionServer[] {
  return servers
    .filter((server): server is AttentionServer => Boolean(server.attention))
    .sort((a, b) => a.attention.rank - b.attention.rank || a.name.localeCompare(b.name));
}

interface MCPAttentionPanelProps {
  servers: MCPServer[];
  onReplace: (server: AttentionServer) => void;
  onRemove: (name: string) => void;
  /** Servers whose fix is in flight. */
  busy?: ReadonlySet<string>;
  /** The name a server's card shows, so its tile matches the card's. */
  displayNameFor?: (server: MCPServer) => string;
}

/**
 * The installed servers that need attention, each with its problem and its
 * fix, above the installed list. Every word comes from the server
 * (MCPServer.attention); nothing changes until a button is clicked. Renders
 * nothing when no server needs attention.
 */
export function MCPAttentionPanel({ servers, onReplace, onRemove, busy, displayNameFor }: MCPAttentionPanelProps) {
  const flagged = useMemo(() => serversNeedingAttention(servers), [servers]);
  if (flagged.length === 0) return null;

  const heading = flagged.length === 1 ? "1 server needs attention" : `${flagged.length} servers need attention`;

  return (
    <section
      aria-labelledby="mcp-attention-heading"
      className="overflow-hidden rounded-xl border border-warning-border bg-card"
    >
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-warning-border bg-warning-surface px-4 py-3">
        <AlertTriangle className="h-4 w-4 shrink-0 text-warning-ink" aria-hidden="true" />
        <h3 id="mcp-attention-heading" className="text-ui font-semibold text-foreground">
          {heading}
        </h3>
        <span className="ml-auto text-meta text-muted-foreground">Nothing changes until you click a button.</span>
      </div>
      <ul className="divide-y divide-warning-border">
        {flagged.map((server) => (
          <AttentionRow
            key={server.name}
            server={server}
            busy={busy?.has(server.name) ?? false}
            displayName={displayNameFor?.(server) ?? server.name}
            onReplace={() => onReplace(server)}
            onRemove={() => onRemove(server.name)}
          />
        ))}
      </ul>
    </section>
  );
}

function AttentionRow({
  server,
  busy,
  displayName,
  onReplace,
  onRemove,
}: {
  server: AttentionServer;
  busy: boolean;
  displayName: string;
  onReplace: () => void;
  onRemove: () => void;
}) {
  const { attention } = server;
  const replace = attention.fix === MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE;
  const critical = attention.severity === MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_CRITICAL;
  const label = replace ? "Replace" : "Remove";

  return (
    <li className="flex items-center gap-3 px-4 py-3" aria-label={`${server.name}: ${attention.reason}`}>
      <MCPAvatar
        name={displayName}
        iconSrc={getMcpIconUrl(server.name)}
        colorSeedParts={[server.name, displayName, String(server.scope)]}
        alt={`${server.name} icon`}
      />
      <div className="min-w-0 flex-1 text-ui">
        <p>
          <span className="font-semibold text-foreground">{server.name}</span>
          <span className="text-muted-foreground"> · </span>
          <span className={cn("font-medium", critical ? "text-destructive-ink" : "text-warning-ink")}>
            {attention.reason}
          </span>
        </p>
        <p className="mt-0.5 text-foreground">{attention.detail}</p>
        <p className="mt-0.5 text-muted-foreground">
          <b className="font-semibold text-foreground">{label}</b> {attention.fixNote}
        </p>
      </div>
      <div className="flex w-24 shrink-0 justify-end">
        {replace ? (
          <Button type="button" size="sm" onClick={onReplace} loading={busy} disabled={busy}>
            Replace
          </Button>
        ) : (
          <Button
            type="button"
            size="sm"
            variant="outline"
            leftIcon={<Trash2 className="h-3.5 w-3.5" />}
            onClick={onRemove}
            loading={busy}
            disabled={busy}
          >
            Remove
          </Button>
        )}
      </div>
    </li>
  );
}
