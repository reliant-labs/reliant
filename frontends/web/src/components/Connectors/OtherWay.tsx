// Copyright (c) 2026 Reliant Labs

/** A service's recommended MCP server, as another way to connect it. */

import type { RecommendedServer } from "@/hooks/mcp-queries";

import Button from "../forge-ui/button";
import { MachineNeed } from "./connectorBits";

export function OtherWay({
  entry,
  serviceName,
  nameTaken,
  disabledReason,
  pending,
  onSetUp,
}: {
  entry: RecommendedServer;
  serviceName: string;
  /** A server of the person's own already holds the entry's name. */
  nameTaken: boolean;
  /** Why tools can't be added right now (no project). */
  disabledReason?: string;
  pending: boolean;
  onSetUp: () => void;
}) {
  const reason = disabledReason ?? (nameTaken ? `A server named ${entry.name} is already set up. Remove it to set this one up.` : undefined);
  return (
    <div className="flex flex-wrap items-center gap-x-4 gap-y-3 rounded-lg border border-border bg-background px-4 py-3">
      <div className="min-w-0 flex-[1_1_18rem]">
        <p className="flex flex-wrap items-center gap-x-4 gap-y-1">
          <span className="text-ui font-medium text-foreground">{serviceName} MCP server</span>
          <MachineNeed needsMachine />
        </p>
        <p className="mt-1 text-ui text-muted-foreground">
          Your machine connects to {serviceName} with a token you paste, so it needs a machine on, and its actions don’t get the same approval
          checks.
        </p>
        {reason && <p className="mt-1 text-meta text-muted-foreground">{reason}</p>}
      </div>
      <Button
        variant="outline"
        size="sm"
        onClick={onSetUp}
        loading={pending}
        disabled={!!reason}
        aria-label={`Set up the ${serviceName} MCP server`}
        className="max-sm:w-full touch:min-h-11"
      >
        Set up
      </Button>
    </div>
  );
}
