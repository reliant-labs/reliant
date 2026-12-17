// Copyright (c) 2026 Reliant Labs

/**
 * ConsoleSection: the one section frame of a console page. A heading
 * (`text-section`), quiet meta beside it (a count, a window), actions on the
 * right, then the body.
 *
 * Two treatments, one header:
 * - `card` (default): a bordered card; the body is padded unless `flush`,
 *   which lets a table run to the card's edges (a DataTable inside takes its
 *   own `flush`, so its border is not drawn twice);
 * - `bare`: no card, whitespace separates it from its neighbours. For a
 *   section whose body is already a card or a grid of them.
 *
 * It replaces the local `Section` each page grew (`rg -n "function Section\b"
 * src/components/Forge`); pages move onto it as they are revamped.
 */

import { useId, type ReactNode } from "react";

import { cn } from "@/lib/utils";

export interface ConsoleSectionProps {
  /** The heading, sentence case: "Needs attention". */
  title: ReactNode;
  /** Quiet words beside the heading: a count, the window it covers. */
  meta?: ReactNode;
  /** Controls on the right of the heading: a link one level down, a filter. */
  actions?: ReactNode;
  /** `card` (default) frames the section; `bare` leaves it on the page. */
  variant?: "card" | "bare";
  /** Card only: the body has no padding, for a table that runs edge to edge. */
  flush?: boolean;
  /** The heading's level: `h2` (default) for a page's section, `h3` inside one. */
  as?: "h2" | "h3";
  /** The section's element id, to link to it (`#needs-attention`). */
  id?: string;
  testId?: string;
  className?: string;
  /** Extra classes on the body: a grid, a gap. */
  bodyClassName?: string;
  children: ReactNode;
}

export default function ConsoleSection({
  title,
  meta,
  actions,
  variant = "card",
  flush,
  as: Heading = "h2",
  id,
  testId,
  className,
  bodyClassName,
  children,
}: ConsoleSectionProps) {
  const headingId = useId();
  const card = variant === "card";
  return (
    <section
      id={id}
      aria-labelledby={headingId}
      data-testid={testId}
      data-variant={variant}
      className={cn("min-w-0", card ? "overflow-hidden rounded-xl border border-border bg-surface" : "space-y-3", className)}
    >
      <div className={cn("flex min-h-7 flex-wrap items-center gap-x-3 gap-y-1", card && "px-4 pb-2 pt-3")}>
        <div className="flex min-w-0 flex-1 flex-wrap items-baseline gap-x-2">
          <Heading id={headingId} className="min-w-0 text-section text-ink">
            {title}
          </Heading>
          {meta && <span className="text-meta text-ink-muted">{meta}</span>}
        </div>
        {actions && <div className="flex shrink-0 items-center gap-2">{actions}</div>}
      </div>
      <div className={cn("min-w-0", card && !flush && "px-4 pb-4", bodyClassName)}>{children}</div>
    </section>
  );
}
