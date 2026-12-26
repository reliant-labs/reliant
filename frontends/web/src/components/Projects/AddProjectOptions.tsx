// Copyright (c) 2025 Reliant Labs

import { useId } from "react";

import { cn } from "@/lib/utils";

import type { AddProjectAction } from "./picker/addProjectActionModel";

/**
 * The ways to add a project as choice tiles, each with the sentence that says
 * what it does (or, when it can't be used yet, why). The leading action comes
 * first and takes the accent; a quiet one is a text link underneath. Shared by
 * the Add project dialog and the first-run state, so both offer the same.
 */
export function AddProjectOptions({ actions }: { actions: AddProjectAction[] }) {
  const tiles = actions.filter((action) => !action.quiet);
  return (
    <div className="flex flex-col gap-3" data-testid="add-project-options">
      <div className={cn("grid gap-3", tiles.length > 1 && "sm:grid-cols-2")}>
        {tiles.map((action, index) => (
          // An odd count: the leading tile takes the row, the rest pair up.
          <AddProjectTile key={action.kind} action={action} wide={index === 0 && tiles.length % 2 === 1 && tiles.length > 1} />
        ))}
      </div>
      {actions
        .filter((action) => action.quiet)
        .map((action) => (
          <button
            key={action.kind}
            type="button"
            onClick={action.onClick}
            disabled={action.disabled}
            title={action.description}
            data-testid={action.testId}
            className="self-center rounded-md px-3 py-1 text-ui text-ink-muted hover:bg-foreground/5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60"
          >
            {action.label}
          </button>
        ))}
    </div>
  );
}

function AddProjectTile({ action, wide }: { action: AddProjectAction; wide: boolean }) {
  const descriptionId = useId();
  const Icon = action.icon;
  return (
    <button
      type="button"
      onClick={action.onClick}
      disabled={action.disabled}
      aria-describedby={descriptionId}
      data-testid={action.testId}
      data-variant={action.lead ? "primary" : "secondary"}
      className={cn(
        "flex h-full flex-col items-start gap-2 rounded-md border p-4 text-left transition-colors",
        "focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring",
        "disabled:cursor-not-allowed disabled:opacity-60",
        wide && "sm:col-span-2",
        action.lead
          ? "border-accent-border bg-accent-surface enabled:hover:border-accent"
          : "border-border bg-background enabled:hover:border-border-strong",
      )}
    >
      <span className="flex items-center gap-2">
        <Icon
          className={cn("h-4 w-4 shrink-0", action.lead ? "text-accent-ink" : "text-ink-muted")}
          aria-hidden="true"
        />
        <span className="text-sm font-medium text-ink">{action.label}</span>
      </span>
      <span id={descriptionId} className="text-pretty text-xs text-ink-muted">
        {action.description}
      </span>
    </button>
  );
}
