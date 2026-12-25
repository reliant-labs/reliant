// Copyright (c) 2026 Reliant Labs

/**
 * What is broken and has a fix, accounts and tools alike, each with one button.
 * A server's words come from the server (MCPServer.attention). Nothing changes
 * until a button is clicked. Renders nothing when nothing needs attention.
 */

import { AlertTriangle, Trash2 } from "lucide-react";

import { MCPAttentionFix, MCPAttentionSeverity } from "@/hooks/mcp-queries";
import { providerName, reauthSentence, type AttentionItem } from "@/lib/connectors";
import { settingsPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import Button from "../forge-ui/button";
import { ConnectorMark } from "./ConnectorMark";
import { SignInAgain } from "./SignInAgain";
import type { ConnectAccount } from "./useConnectAccount";
import type { McpActions } from "./useMcpActions";

export function AttentionPanel({
  items,
  orgName,
  actions,
  account,
  onRemoved,
}: {
  items: readonly AttentionItem[];
  orgName?: string;
  actions: McpActions;
  account: ConnectAccount;
  /** A removed server's button is gone with it: move focus somewhere. */
  onRemoved: () => void;
}) {
  if (items.length === 0) return null;
  const connectors = new Set(items.map((item) => item.connectorKey)).size;
  const heading = connectors === 1 ? "1 connector needs attention" : `${connectors} connectors need attention`;

  return (
    <section aria-labelledby="connectors-attention-heading" className="overflow-hidden rounded-xl border border-warning-border bg-card">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-warning-border bg-warning-surface px-4 py-3">
        <AlertTriangle className="size-4 shrink-0 text-warning-ink" aria-hidden="true" />
        <h2 id="connectors-attention-heading" aria-label={heading} className="text-ui font-semibold text-foreground">
          <span className="max-sm:hidden">{heading}</span>
          <span className="sm:hidden" aria-hidden="true">
            {connectors === 1 ? "1 needs attention" : `${connectors} need attention`}
          </span>
        </h2>
        <span className="ml-auto text-meta text-muted-foreground max-sm:hidden">Nothing changes until you click a button.</span>
      </div>
      <ul className="divide-y divide-warning-border">
        {items.map((item) => (
          <li key={item.key} className="flex items-center gap-3 px-4 py-3" data-testid={`attention-${item.key}`}>
            {item.kind === "server" ? (
              <ServerItem item={item} actions={actions} onRemoved={onRemoved} />
            ) : item.kind === "linked" ? (
              <LinkedItem name={item.name} />
            ) : (
              <AccountItem item={item} orgName={orgName} account={account} />
            )}
          </li>
        ))}
      </ul>
    </section>
  );
}

function Words({ name, reason, critical, children }: { name: string; reason: string; critical?: boolean; children: React.ReactNode }) {
  return (
    <div className="min-w-0 flex-1 text-ui">
      <p>
        <span className="font-semibold text-foreground">{name}</span>
        <span className="text-muted-foreground max-sm:hidden"> · </span>
        <span className={cn("font-medium max-sm:block", critical ? "text-destructive-ink" : "text-warning-ink")}>{reason}</span>
      </p>
      <p className="mt-0.5 text-muted-foreground max-sm:sr-only">{children}</p>
    </div>
  );
}

function ServerItem({
  item,
  actions,
  onRemoved,
}: {
  item: Extract<AttentionItem, { kind: "server" }>;
  actions: McpActions;
  onRemoved: () => void;
}) {
  const { server, name } = item;
  const { attention } = server;
  const replace = attention.fix === MCPAttentionFix.MCP_ATTENTION_FIX_REPLACE;
  const busy = actions.busy[server.name] === "replace" || actions.busy[server.name] === "remove";
  const fix = replace ? "Replace" : "Remove";
  // Two installs of one service are told apart by their own names.
  const title = name.toLowerCase().replace(/[^a-z0-9]/g, "").startsWith(server.name.toLowerCase().replace(/[^a-z0-9]/g, "")) ? name : server.name;
  return (
    <>
      <ConnectorMark icon={{ serverName: server.recommendedName ?? server.name }} name={title} />
      <Words name={title} reason={attention.reason} critical={attention.severity === MCPAttentionSeverity.MCP_ATTENTION_SEVERITY_CRITICAL}>
        {attention.detail}{" "}
        <span className="text-foreground">
          <b className="font-semibold">{fix}</b> {attention.fixNote}
        </span>
      </Words>
      {replace ? (
        <Button
          size="sm"
          variant="primary"
          onClick={() => actions.replace(server)}
          loading={busy}
          disabled={busy}
          aria-label={`Replace ${server.name}`}
          className="touch:min-h-11"
        >
          Replace
        </Button>
      ) : (
        <Button
          size="sm"
          variant="outline"
          leftIcon={<Trash2 />}
          onClick={() => void actions.remove(server.name).then((removed) => removed && onRemoved())}
          loading={busy}
          disabled={busy}
          aria-label={`Remove ${server.name}`}
          className="touch:min-h-11"
        >
          Remove
        </Button>
      )}
    </>
  );
}

function LinkedItem({ name }: { name: string }) {
  return (
    <>
      <ConnectorMark icon={{ integrationId: "github" }} name={name} />
      <Words name={name} reason="Needs sign-in again">
        The account linked to your Reliant account stopped working.
      </Words>
      <a href={settingsPath("git-connections")} className="inline-flex shrink-0 items-center text-ui font-medium text-primary-ink hover:underline touch:min-h-11">
        Reconnect in Settings
      </a>
    </>
  );
}

function AccountItem({ item, orgName, account }: { item: Extract<AttentionItem, { kind: "account" }>; orgName?: string; account: ConnectAccount }) {
  const { connection, name, automations, canManage, integration } = item;
  const provider = providerName(connection.integrationId, name);
  const affected = automations.length === 0 ? "" : automations.length <= 2 ? automations.map((a) => a.name || "An unnamed automation").join(" and ") : `${automations.length} automations`;
  const oauth = connection.authKind === "oauth2";
  const next = !canManage ? `An admin of ${orgName ?? "its organization"} can sign it in again.` : oauth ? "" : "Add it again with a new key.";
  const label = connection.name || connection.accountLabel || name;
  return (
    <>
      <ConnectorMark icon={{ integrationId: connection.integrationId }} name={name} />
      <Words name={name} reason="Needs sign-in again">
        {reauthSentence(connection.statusReason, provider)}{" "}
        <span className="text-foreground">
          {affected ? `${affected} can’t use ${name} until ${canManage && oauth ? "you sign in" : "it is fixed"}. ` : ""}
          {next}
        </span>
      </Words>
      {canManage &&
        (oauth ? (
          <SignInAgain connection={connection} provider={provider} ariaLabel={`Sign in again to ${name} (${label})`} />
        ) : (
          integration && (
            <Button size="sm" variant="primary" onClick={() => account.connect(integration)} aria-label={`Connect ${name} again`} className="touch:min-h-11">
              Connect again
            </Button>
          )
        ))}
    </>
  );
}
