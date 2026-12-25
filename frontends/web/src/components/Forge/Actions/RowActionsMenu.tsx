// Copyright (c) 2026 Reliant Labs

/**
 * The admin actions a data-browser row offers, as a menu: a row's kebab in
 * the grid, an "Actions" button on the row's page. Picking one opens its form
 * prefilled from the row (RowActionDialog.tsx). An action the viewer cannot
 * run is still listed: its form says why and where that is changed, which a
 * missing menu entry never could. A dangerous one is marked, in red.
 */

import { MoreHorizontal, SquareTerminal } from "lucide-react";

import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import type { AdminActionView } from "@/services/controlPlane/adminActions/adminActionsApi";

export function RowActionsMenu({
  actions,
  onPick,
  label,
  variant = "icon",
}: {
  actions: readonly AdminActionView[];
  onPick: (action: AdminActionView) => void;
  /** Names the row for assistive tech: "Admin actions for id 42". */
  label: string;
  /** "icon": the grid's kebab; "button": the row page's labelled button. */
  variant?: "icon" | "button";
}) {
  if (actions.length === 0) return null;
  return (
    <DropdownMenu
      trigger={
        variant === "icon" ? (
          <MoreHorizontal className="h-3.5 w-3.5" aria-hidden="true" />
        ) : (
          <span className="inline-flex items-center gap-1.5">
            <SquareTerminal className="h-3.5 w-3.5" aria-hidden="true" />
            Actions
          </span>
        )
      }
      triggerLabel={label}
      triggerClassName={
        variant === "icon"
          ? "flex h-6 w-6 items-center justify-center rounded text-ink-muted hover:bg-ink/5 hover:text-ink focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
          : "inline-flex h-7 items-center rounded-md border border-border px-2 text-ui text-ink hover:bg-ink/5 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring"
      }
      label="Admin actions"
      groups={[
        {
          label: "Admin actions",
          items: actions.map((action) => ({
            label: action.label,
            variant: action.dangerous ? ("danger" as const) : ("default" as const),
            onClick: () => onPick(action),
          })),
        },
      ]}
    />
  );
}
