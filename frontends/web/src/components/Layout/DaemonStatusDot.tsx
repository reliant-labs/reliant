import { type CSSProperties } from "react";
import { useNavigate } from "@tanstack/react-router";
import { ArrowUpCircle } from "lucide-react";

import { useDaemonStatus } from "../../hooks/useDaemonStatus";
import { cn } from "../../lib/utils";
import { useGlobalUpdatesStore } from "../../store/globalUpdatesStore";
import Tooltip from "../forge-ui/tooltip";
import { useLocalSignInRefused } from "@/lib/localMachine";
import { machineDisplayName } from "@/lib/machineName";
import { machineUpdateNotice } from "@/lib/machineUpdate";
import { machineSettingsPath, settingsPath } from "@/lib/paths";

const RECENT_HEARTBEAT_SECONDS = 60;

type DaemonConnectionStatus = "connected" | "loading" | "recent" | "refused" | "offline";

function getHeartbeatAgeSeconds(lastSeen: number | null): number | null {
  if (!lastSeen) return null;
  return Math.max(0, Math.floor(Date.now() / 1000) - lastSeen);
}

function getStatusMeta(status: DaemonConnectionStatus, daemonName?: string, heartbeatAgeSeconds?: number | null) {
  switch (status) {
    case "connected":
      return {
        label: daemonName ? `Machine connected: ${daemonName}` : "Machine connected",
        dotClassName: "bg-success ring-2 ring-success/15",
      };
    case "loading":
      return {
        label: "Checking your machine...",
        dotClassName: "bg-muted-foreground/60 animate-pulse",
      };
    case "recent":
      return {
        label: `Last seen ${heartbeatAgeSeconds ?? "a moment"}s ago — reconnecting...`,
        dotClassName: "bg-warning ring-2 ring-warning/15",
      };
    case "refused":
      return {
        label: "This computer's sign-in is no longer valid. Sign out and in again to reconnect it",
        dotClassName: "bg-destructive ring-2 ring-destructive/15",
      };
    case "offline":
    default:
      return {
        label: "No machine connected",
        dotClassName: "bg-destructive ring-2 ring-destructive/15",
      };
  }
}

/**
 * The top bar's machine: a status dot and the machine's name, so the bar says
 * WHICH machine. The name shows from the xl breakpoint; narrower, the dot
 * alone (its tooltip names it).
 */
export function DaemonStatusDot() {
  const navigate = useNavigate();
  const { daemons, activeDaemon, loading } = useDaemonStatus();
  const daemonLastSeen = useGlobalUpdatesStore((state) => state.daemonLastSeen);

  const signInRefused = useLocalSignInRefused();

  const heartbeatAgeSeconds = getHeartbeatAgeSeconds(daemonLastSeen);
  const hasRecentHeartbeat =
    heartbeatAgeSeconds !== null && heartbeatAgeSeconds <= RECENT_HEARTBEAT_SECONDS;
  const status: DaemonConnectionStatus = activeDaemon
    ? "connected"
    : signInRefused
      ? "refused"
      : loading
        ? "loading"
        : daemons.length === 0 && hasRecentHeartbeat
          ? "recent"
          : "offline";

  const name = activeDaemon ? machineDisplayName(activeDaemon) : undefined;
  const meta = getStatusMeta(status, name, heartbeatAgeSeconds);
  // An outdated machine says so here too: the top bar is the one place every
  // screen shows it. The machine's page has the update command.
  const update = activeDaemon ? machineUpdateNotice(activeDaemon) : null;
  const label = update ? `${meta.label}. ${update.summary}` : meta.label;
  const open = () => {
    if (activeDaemon) {
      void navigate({ to: machineSettingsPath(activeDaemon.daemonId) });
    } else {
      void navigate({ to: settingsPath("machines") });
    }
  };

  return (
    <Tooltip content={label} side="bottom" delay={300} triggerClassName="block">
      <button
        type="button"
        data-testid="header-machine-chip"
        className="inline-flex h-7 min-w-7 max-w-[12rem] items-center justify-center gap-2 rounded-md px-2 text-meta text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
        aria-label={`${label}. Open machine settings`}
        onClick={open}
        style={{ WebkitAppRegion: "no-drag" } as CSSProperties}
      >
        <span className={cn("size-2 shrink-0 rounded-full", meta.dotClassName)} aria-hidden="true" />
        <span className="hidden truncate xl:inline">{name ?? (status === "loading" ? "Checking…" : "No machine")}</span>
        {update && (
          <ArrowUpCircle
            className="size-3.5 shrink-0 text-warning-ink"
            aria-hidden="true"
            data-testid="header-machine-update"
          />
        )}
      </button>
    </Tooltip>
  );
}
