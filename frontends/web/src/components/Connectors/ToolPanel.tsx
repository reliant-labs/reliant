// Copyright (c) 2026 Reliant Labs

/**
 * An opened connector's MCP server: on or off, where it works, its tools, its
 * settings, restart and remove.
 *
 * Where it works is picked and then applied with its own button: moving a
 * server rewrites a config file (one of them committed to the repository), and
 * a radio group selects on an arrow key.
 */

import { useId, useRef, useState } from "react";
import { RefreshCw, SlidersHorizontal, Trash2, Wrench } from "lucide-react";

import { ConfigScope, isMcpServerStatusUnknown, type MCPServer, type RecommendedServer } from "@/hooks/mcp-queries";

import Button from "../forge-ui/button";
import ConfirmationDialog from "../forge-ui/confirmation_dialog";
import Tag from "../forge-ui/tag";
import ToggleSwitch from "../forge-ui/toggle_switch";
import { recommendedEntryFor } from "../Settings/mcpRecommendedMatch";
import { PanelHeading } from "./connectorBits";
import type { McpActions } from "./useMcpActions";

export function ToolPanel({
  server,
  title,
  projectName,
  machine,
  recommendedByName,
  actions,
  onRemoved,
}: {
  server: MCPServer;
  /** What to call it: its recommended name, else its own. */
  title: string;
  projectName: string;
  /** The machine it runs on, or undefined when that isn't known. */
  machine: string | undefined;
  recommendedByName: ReadonlyMap<string, RecommendedServer>;
  actions: McpActions;
  onRemoved: () => void;
}) {
  const scope = server.scope === ConfigScope.UNSPECIFIED ? ConfigScope.PROJECT : server.scope;
  const [picked, setPicked] = useState<ConfigScope | null>(null);
  const [removing, setRemoving] = useState(false);
  const busy = actions.busy[server.name];
  const group = useId();
  const removeRef = useRef<HTMLSpanElement>(null);
  const onMachine = machine ?? "this machine";
  const needsSetup =
    server.enabled && !server.connected && !isMcpServerStatusUnknown(server) && !!recommendedEntryFor(server, recommendedByName)?.setupRequired;
  const choice = picked ?? scope;

  const places = [
    { value: ConfigScope.GLOBAL, label: `All projects on ${onMachine}`, hint: "Not on your other machines." },
    {
      value: ConfigScope.PROJECT,
      label: `Only in ${projectName}, for the team`,
      hint: `Saved in the ${projectName} repository, so teammates get it once it is committed.`,
    },
    { value: ConfigScope.PROJECT_LOCAL, label: `Only in ${projectName}, just for you`, hint: `Saved on ${onMachine} and not shared.` },
  ];

  return (
    <section className="space-y-3" data-testid={`tool-${server.name}`}>
      <div className="flex flex-wrap items-start justify-between gap-x-4 gap-y-2">
        <PanelHeading title={`${title} MCP server`} needsMachine />
        <ToggleSwitch
          checked={server.enabled}
          onChange={(enabled) => void actions.setEnabled(server.name, enabled)}
          disabled={busy === "toggle" || busy === "scope"}
          label={server.enabled ? "On" : "Off"}
          className="forge-ui flex-row-reverse touch:min-h-11"
        />
      </div>

      {server.lastError && (
        <p className="break-words rounded-md border border-border bg-background px-3 py-2 text-meta text-destructive-ink" role="status">
          {server.lastError}
        </p>
      )}

      <fieldset disabled={busy === "scope"} className="min-w-0">
        <legend className="mb-2 text-ui font-semibold text-foreground">Where it works</legend>
        <div className="divide-y divide-border-subtle rounded-lg border border-border bg-background">
          {places.map((place) => (
            <label key={place.value} className="flex cursor-pointer items-start gap-3 px-4 py-2.5 touch:min-h-11">
              <input
                type="radio"
                name={group}
                checked={choice === place.value}
                onChange={() => setPicked(place.value === scope ? null : place.value)}
                className="mt-1 size-4 accent-primary"
              />
              <span className="min-w-0">
                <span className="block text-ui text-foreground">{place.label}</span>
                <span className="block text-meta text-muted-foreground">{place.hint}</span>
              </span>
            </label>
          ))}
        </div>
        {picked !== null && (
          <div className="mt-2 flex flex-wrap items-center gap-2">
            <Button
              variant="primary"
              size="sm"
              loading={busy === "scope"}
              onClick={() => void actions.moveScope(server, picked).then(() => setPicked(null))}
              className="touch:min-h-11"
            >
              Change where it works
            </Button>
            <Button variant="ghost" size="sm" onClick={() => setPicked(null)} className="touch:min-h-11">
              Cancel
            </Button>
          </div>
        )}
      </fieldset>

      <div className="flex flex-wrap items-center gap-2">
        <Button
          variant="outline"
          size="sm"
          leftIcon={<Wrench />}
          loading={busy === "tools"}
          onClick={() => void actions.viewTools(server.name)}
          className="touch:min-h-11"
        >
          {server.toolCount === 1 ? "See 1 tool" : `See ${server.toolCount} tools`}
        </Button>
        <Button
          variant={needsSetup ? "primary" : "outline"}
          size="sm"
          leftIcon={<SlidersHorizontal />}
          onClick={() => actions.configure(server)}
          disabled={busy === "scope"}
          aria-label={`${needsSetup ? "Complete setup of" : "Settings for"} ${server.name}`}
          className="touch:min-h-11"
        >
          {needsSetup ? "Complete setup" : "Settings"}
        </Button>
        <Button
          variant="outline"
          size="sm"
          leftIcon={<RefreshCw />}
          loading={busy === "restart"}
          disabled={!server.enabled}
          onClick={() => void actions.restart(server.name)}
          aria-label={`Restart ${server.name}`}
          className="touch:min-h-11"
        >
          Restart
        </Button>
        {server.resourcesEnabled && <Tag>Resources</Tag>}
        {server.promptsEnabled && <Tag>Prompts</Tag>}
        <span ref={removeRef} className="ml-auto">
          <Button
            variant="ghost"
            size="sm"
            leftIcon={<Trash2 />}
            loading={busy === "remove"}
            onClick={() => setRemoving(true)}
            aria-label={`Remove ${server.name}`}
            className="text-destructive-ink! touch:min-h-11"
          >
            Remove
          </Button>
        </span>
      </div>

      <ConfirmationDialog
        open={removing}
        title={`Remove ${server.name}?`}
        // UninstallServer deletes the name from all three config files, not
        // only the one it is listed from, and the list does not say when a
        // project's server hides one saved for the whole machine.
        description={
          scope === ConfigScope.GLOBAL
            ? `It is removed from every project on ${onMachine}, with the settings saved for it.`
            : `It is removed from ${projectName}, with the settings saved for it. If ${server.name} is also saved for all projects on ${onMachine}, it is removed there too.`
        }
        confirmLabel="Remove server"
        onCancel={() => {
          setRemoving(false);
          requestAnimationFrame(() => removeRef.current?.querySelector("button")?.focus());
        }}
        onConfirm={() => {
          setRemoving(false);
          void actions.remove(server.name).then((removed) => removed && onRemoved());
        }}
      />
    </section>
  );
}
