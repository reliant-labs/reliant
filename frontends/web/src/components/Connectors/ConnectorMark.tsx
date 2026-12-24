// Copyright (c) 2026 Reliant Labs

/**
 * A connector's mark, on one tile wherever it appears: its integration's
 * logo, else its recommended server's bundled mark, else its initials (a
 * custom server never borrows a service's logo).
 */

import { cn } from "@/lib/utils";

import { IntegrationLogoTile } from "../icons/IntegrationLogo";
import { getMcpIconUrl, MCPAvatar } from "../Settings/mcpAvatar";

/** Server names whose mark is an integration's. */
const INTEGRATION_MARKS = new Set(["github", "linear", "slack"]);

/** Marks drawn for a light ground: a white tile, or inverted in dark. */
const ON_WHITE = new Set(["postgres", "sqlite", "docker"]);
const MONOCHROME = new Set(["aws"]);

export function ConnectorMark({
  icon,
  name,
  custom = false,
  className,
}: {
  icon: { integrationId?: string; serverName?: string };
  name: string;
  custom?: boolean;
  className?: string;
}) {
  const server = icon.serverName?.toLowerCase() ?? "";
  const integrationId = icon.integrationId ?? (!custom && INTEGRATION_MARKS.has(server) ? server : undefined);
  if (integrationId) {
    return <IntegrationLogoTile icon={integrationId} size="md" className={cn("h-10 w-10 rounded-lg", className)} />;
  }
  const src = custom ? undefined : getMcpIconUrl(server);
  if (!src) {
    return (
      <span aria-hidden className="flex shrink-0">
        <MCPAvatar name={name} colorSeedParts={[name]} className={cn("h-10 w-10 rounded-lg", className)} />
      </span>
    );
  }
  return (
    <span
      aria-hidden
      className={cn(
        "flex h-10 w-10 shrink-0 items-center justify-center rounded-lg border border-border/60",
        ON_WHITE.has(server) ? "bg-white" : "bg-background",
        className,
      )}
    >
      <img src={src} alt="" className={cn("h-5 w-5 object-contain", MONOCHROME.has(server) && "dark:invert")} />
    </span>
  );
}
