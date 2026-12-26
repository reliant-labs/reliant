// Copyright (c) 2026 Reliant Labs

/**
 * One connector in "Your connectors": a disclosure button saying what it is,
 * its status in words, where it works and whether that needs a machine; what
 * can be done with it is inside.
 */

import { useState, type ReactNode } from "react";
import { ChevronDown, ChevronRight } from "lucide-react";

import type { Connector } from "@/lib/connectors";
import { cn } from "@/lib/utils";

import { ConnectorMark } from "./ConnectorMark";
import { Highlight, MachineNeed, ReachLabel, StatusBadge } from "./connectorBits";

export function ConnectorRow({
  connector,
  open,
  opensScreen = false,
  onToggle,
  projectName,
  projectId,
  query,
  children,
}: {
  connector: Connector;
  open: boolean;
  /** The button leads to the connector's own screen (a phone), not a panel below. */
  opensScreen?: boolean;
  onToggle: () => void;
  projectName: string;
  projectId?: string;
  /** The search that found it, to mark in its name. */
  query?: string;
  /** The opened panel; only rendered while open. */
  children: () => ReactNode;
}) {
  const id = `connector-${connector.key.replace(/[^a-zA-Z0-9]+/g, "-")}`;
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <li data-testid={`connector-${connector.key}`} data-status={connector.status} className={cn(open && "bg-foreground/[0.02]")}>
      <h3>
        <button
          type="button"
          id={`${id}-button`}
          aria-expanded={opensScreen ? undefined : open}
          aria-controls={open ? id : undefined}
          onClick={onToggle}
          className="flex w-full items-start gap-3 px-4 py-3 text-left transition-colors hover:bg-foreground/5 focus:outline-none focus-visible:ring-2 focus-visible:ring-inset focus-visible:ring-ring md:items-center md:gap-4"
        >
          <ConnectorMark icon={connector.icon} name={connector.name} custom={connector.custom} />
          <span className="flex min-w-0 flex-1 flex-col gap-1 md:flex-row md:items-center md:gap-4">
            <span className="min-w-0 flex-1">
              <span className="flex flex-wrap items-center gap-2">
                <span className="min-w-0 break-words text-ui font-medium text-foreground">
                  <Highlight text={connector.name} query={query} />
                </span>
                <StatusBadge status={connector.status} />
              </span>
              <span className="block break-words text-meta text-muted-foreground">{connector.detail}</span>
            </span>
            {/* A line per half: where it works, then whether that needs a machine. */}
            <span className="grid shrink-0 gap-x-4 gap-y-1 md:grid-cols-[15rem_12.5rem]">
              {connector.reach.map((reach) => (
                <span key={`${reach.kind}:${reach.label}`} className="contents max-md:flex max-md:flex-col max-md:gap-1">
                  <ReachLabel reach={reach} projectName={projectName} projectId={projectId} />
                  <MachineNeed needsMachine={reach.needsMachine} />
                </span>
              ))}
            </span>
          </span>
          <Chevron className="mt-1 size-4 shrink-0 text-muted-foreground md:mt-0" aria-hidden="true" />
        </button>
      </h3>
      {open && (
        <div id={id} role="region" aria-labelledby={`${id}-button`} className="space-y-5 px-4 pb-4 pt-1 md:pl-[4.75rem]">
          {children()}
        </div>
      )}
    </li>
  );
}

/** "Other ways to connect": open from the start, and closable. */
export function OtherWays({ children }: { children: ReactNode }) {
  const [open, setOpen] = useState(true);
  const Chevron = open ? ChevronDown : ChevronRight;
  return (
    <section className="space-y-3 border-t border-border-subtle pt-3">
      <h4>
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen((value) => !value)}
          className="inline-flex items-center gap-2 rounded-md text-ui font-semibold text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring touch:min-h-11"
        >
          <Chevron className="size-4" aria-hidden="true" />
          Other ways to connect
        </button>
      </h4>
      {open && <div className="space-y-4">{children}</div>}
    </section>
  );
}
