// Copyright (c) 2025 Reliant Labs

/**
 * The buttons of an approval that carries options (approval.proto
 * ApprovalOption) in place of plain Approve / Deny: an integration tool's
 * elicitation (Google's "Allow once", "Always allow this tool", "Don't
 * allow", …) or Reliant's own confirmation of a call.
 *
 * Grouped as the vendor recommends (§5.5 of the integration MCP design): the
 * allow group is the one filled primary button, a split button whose face is
 * its first option and whose menu holds the rest in the server's order (the
 * standing "always" choices); the deny group is quiet ghost buttons beside it.
 * A choice is answered with its value as `action_taken`, on Approve or Deny
 * as the option says. With no deny option a plain Deny still declines, so a
 * request can always be refused.
 *
 * The button styles are ApprovalActions', so a card with options sits beside
 * one without them as the same kind of control.
 */

import { ChevronDown } from "lucide-react";
import DropdownMenu from "@/components/forge-ui/dropdown_menu";
import type { ApprovalChoice, ApprovalChoiceGroups } from "@/lib/approvalCard";
import { useSurface } from "@/lib/surfaceContext";
import { cn } from "@/lib/utils";

interface ApprovalOptionActionsProps<O extends ApprovalChoice> {
  groups: ApprovalChoiceGroups<O>;
  /** Approve with an allow option. */
  onAllow: (option: O) => void;
  /** Deny with a deny option, or with none (a plain decline) when the approval offers no deny option. */
  onDeny: (option?: O) => void;
  /** What is being approved, for each button's accessible name. */
  subject: string;
  /** "⌘" on Mac, "Ctrl" on Windows; shown on the primary button. Omit when no shortcut applies. */
  shortcutKey?: string;
  /** Row-height buttons, for a dense list on a desktop surface. */
  compact?: boolean;
  disabled?: boolean;
}

export function ApprovalOptionActions<O extends ApprovalChoice>({
  groups,
  onAllow,
  onDeny,
  subject,
  shortcutKey,
  compact,
  disabled,
}: ApprovalOptionActionsProps<O>) {
  const surface = useSurface();
  const isNarrow = surface !== "desktop";
  const height = isNarrow ? "min-h-[44px]" : compact ? "h-8" : "h-9";
  const size = cn(height, "px-3 text-ui", isNarrow && "flex-1 px-4");
  const showShortcut = !isNarrow && !!shortcutKey;
  const [primary, ...more] = groups.allow;
  const fill =
    "bg-primary text-primary-foreground transition-colors hover:bg-primary/90 focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60";
  const ghost =
    "rounded-md font-medium text-muted-foreground transition-colors hover:bg-foreground/5 hover:text-foreground focus:outline-none focus-visible:ring-2 focus-visible:ring-ring disabled:opacity-60";

  return (
    <div className={cn("flex items-center gap-2", isNarrow && "flex-1 flex-wrap")} data-testid="approval-options">
      {primary && (
        <div className={cn("flex items-stretch", isNarrow && "flex-1")}>
          <button
            type="button"
            onClick={() => onAllow(primary)}
            disabled={disabled}
            title={primary.description}
            aria-label={`${primary.label}: ${subject}`}
            aria-keyshortcuts={showShortcut ? `${shortcutKey === "⌘" ? "Meta" : "Control"}+Enter` : undefined}
            className={cn(
              "flex items-center justify-center gap-2 font-medium",
              fill,
              size,
              more.length > 0 ? "rounded-l-md" : "rounded-md",
            )}
          >
            {primary.label}
            {showShortcut && (
              <span className="text-meta font-normal opacity-70" aria-hidden="true">
                {shortcutKey}+↵
              </span>
            )}
          </button>
          {more.length > 0 && (
            <DropdownMenu
              align="right"
              label={`More ways to allow: ${subject}`}
              disabled={disabled}
              groups={[
                {
                  items: more.map((option) => ({
                    label: option.label,
                    onClick: () => onAllow(option),
                    testId: `approval-option-${option.value}`,
                  })),
                },
              ]}
              trigger={(props) => (
                <button
                  {...props}
                  type="button"
                  disabled={disabled}
                  aria-label={`More ways to allow: ${subject}`}
                  className={cn(
                    "flex items-center justify-center rounded-r-md border-l border-primary-foreground/25 px-2",
                    fill,
                    height,
                  )}
                >
                  <ChevronDown className="size-4" aria-hidden="true" />
                </button>
              )}
            />
          )}
        </div>
      )}
      {groups.deny.length > 0 ? (
        groups.deny.map((option) => (
          <button
            key={option.value}
            type="button"
            onClick={() => onDeny(option)}
            disabled={disabled}
            title={option.description}
            aria-label={`${option.label}: ${subject}`}
            className={cn(ghost, size)}
          >
            {option.label}
          </button>
        ))
      ) : (
        <button type="button" onClick={() => onDeny()} disabled={disabled} aria-label={`Deny: ${subject}`} className={cn(ghost, size)}>
          Deny
        </button>
      )}
    </div>
  );
}
