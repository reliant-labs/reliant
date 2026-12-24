// Copyright (c) 2026 Reliant Labs

/** The small pieces the Connectors page's rows and panels share. */

import { Cloud, Monitor, User, Users } from "lucide-react";

import type { ConnectorStatus, Reach } from "@/lib/connectors";
import { cn } from "@/lib/utils";

import { ProjectMark } from "../Layout/ProjectMark";
import { WorkflowBadge } from "../workflows/WorkflowSourceBadge";

/** A status is always a word; its colour only repeats it. */
export const STATUS_BADGE: Record<ConnectorStatus, { label: string; variant: "neutral" | "warning" | "error" }> = {
  needs_attention: { label: "Needs attention", variant: "warning" },
  needs_reauth: { label: "Needs sign-in again", variant: "warning" },
  revoked: { label: "Revoked", variant: "error" },
  disconnected: { label: "Disconnected", variant: "error" },
  needs_setup: { label: "Needs setup", variant: "warning" },
  machine_silent: { label: "Machine not answering", variant: "neutral" },
  unknown: { label: "Unknown", variant: "neutral" },
  connected: { label: "Connected", variant: "neutral" },
  off: { label: "Off", variant: "neutral" },
};

export function StatusBadge({ status }: { status: ConnectorStatus }) {
  const badge = STATUS_BADGE[status];
  return <WorkflowBadge label={badge.label} variant={badge.variant} />;
}

export function MachineNeed({ needsMachine, className }: { needsMachine: boolean; className?: string }) {
  const Icon = needsMachine ? Monitor : Cloud;
  return (
    <span className={cn("inline-flex min-w-0 items-center gap-2 text-ui text-muted-foreground", className)}>
      <Icon className="size-4 shrink-0" aria-hidden="true" />
      <span className="min-w-0">{needsMachine ? "Needs a machine" : "Works without a machine"}</span>
    </span>
  );
}

export function ReachLabel({ reach, projectName, projectId }: { reach: Reach; projectName: string; projectId?: string }) {
  const Icon = reach.kind === "you" ? User : reach.kind === "machine" ? Monitor : Users;
  return (
    <span className="inline-flex min-w-0 items-center gap-2 text-ui text-muted-foreground">
      {reach.kind === "project" ? (
        <ProjectMark name={projectName} id={projectId} className="size-4 shrink-0" />
      ) : (
        <Icon className="size-4 shrink-0" aria-hidden="true" />
      )}
      <span className="min-w-0 break-words">{reach.label}</span>
    </span>
  );
}

/** `text` with the first match of `query` in bold, for search results. */
export function Highlight({ text, query }: { text: string; query?: string }) {
  const q = query?.trim().toLowerCase();
  const at = q ? text.toLowerCase().indexOf(q) : -1;
  if (!q || at === -1) return <>{text}</>;
  return (
    <>
      {text.slice(0, at)}
      <mark className="bg-transparent font-semibold text-foreground">{text.slice(at, at + q.length)}</mark>
      {text.slice(at + q.length)}
    </>
  );
}

/** A heading over one half of an opened connector. */
export function PanelHeading({ title, needsMachine, children, id }: { title: string; needsMachine?: boolean; children?: React.ReactNode; id?: string }) {
  return (
    <div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1">
        <h4 id={id} className="text-ui font-semibold text-foreground">
          {title}
        </h4>
        {needsMachine !== undefined && <MachineNeed needsMachine={needsMachine} />}
      </div>
      {children && <p className="mt-1 text-ui text-muted-foreground">{children}</p>}
    </div>
  );
}
