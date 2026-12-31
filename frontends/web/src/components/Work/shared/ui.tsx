// Copyright (c) 2026 Reliant Labs

/** Tasks' small shared pieces: sections, rows, tags and the states a read can be in. */

import { useId, type ReactNode } from "react";

import AlertBanner from "@/components/forge-ui/alert_banner";
import EmptyState from "@/components/forge-ui/empty_state";
import { Ellipsis } from "lucide-react";

import DropdownMenu, { type MenuItem } from "@/components/forge-ui/dropdown_menu";
import Link from "@/components/forge-ui/link";
import SkeletonLoader from "@/components/forge-ui/skeleton_loader";
import type { WorkTag } from "@/gen/reliant/v1/work_pb";
import { taskPath } from "@/lib/paths";
import { cn } from "@/lib/utils";

import { tagPath, taskNumber } from "./model";

export const FOCUS_RING = "rounded-md focus:outline-none focus-visible:ring-2 focus-visible:ring-ring";

/** A titled block of the page: its name, a count, one short line, and something on the right. */
export function Section({
  title,
  count,
  hint,
  aside,
  children,
  testId,
}: {
  title: string;
  count?: number;
  hint?: string;
  aside?: ReactNode;
  children: ReactNode;
  testId?: string;
}) {
  const headingId = useId();
  return (
    <section aria-labelledby={headingId} data-testid={testId}>
      <div className="mb-2 flex flex-wrap items-baseline gap-x-3 gap-y-1 px-1">
        <h2 id={headingId} className="text-ui font-semibold text-foreground">
          {title}
          {count !== undefined && <span className="ml-2 font-normal tabular-nums text-muted-foreground">{count}</span>}
        </h2>
        {hint && <p className="text-ui text-muted-foreground">{hint}</p>}
        {aside && <div className="ml-auto min-w-0 text-meta text-muted-foreground max-sm:ml-0 max-sm:basis-full">{aside}</div>}
      </div>
      {children}
    </section>
  );
}

/** A visible name over a picker, which already carries the name for a screen reader. */
export function Field({ label, children }: { label: string; children: ReactNode }) {
  return (
    <div className="min-w-0">
      <p aria-hidden="true" className="mb-1 text-ui text-foreground">
        {label}
      </p>
      {children}
    </div>
  );
}

/** A bordered list of rows. */
export function RowList({ children, className }: { children: ReactNode; className?: string }) {
  return <ul className={cn("divide-y divide-border-subtle overflow-hidden rounded-xl border border-border", className)}>{children}</ul>;
}

/** A task's number and title as one link: the row's way into the task. */
/** A row's rare acts, behind one "…" button so they don't compete with its words. */
export function RowMenu({ label, items, disabled }: { label: string; items: MenuItem[]; disabled?: boolean }) {
  return (
    <DropdownMenu
      align="right"
      menuClassName="forge-ui min-w-64"
      disabled={disabled}
      groups={[{ items }]}
      trigger={(props) => (
        <button {...props} type="button" aria-label={label} title={label} className={cn("-mt-0.5 shrink-0 p-1 text-muted-foreground hover:bg-foreground/10 hover:text-foreground", FOCUS_RING)}>
          <Ellipsis className="size-4" aria-hidden="true" />
        </button>
      )}
    />
  );
}

export function TaskTitleLink({ task, className }: { task: { number: bigint; title: string }; className?: string }) {
  return (
    <Link href={taskPath(String(task.number))} className={cn("flex min-w-0 items-baseline gap-3 text-ui text-foreground hover:underline", FOCUS_RING, className)}>
      <span className="shrink-0 tabular-nums text-muted-foreground">{taskNumber(task)}</span>
      <span className="min-w-0 truncate max-sm:whitespace-normal">{task.title}</span>
    </Link>
  );
}

/** One tag, its parents quieter than its own name. */
export function TagChip({ path }: { path: string }) {
  const cut = path.lastIndexOf("/") + 1;
  return (
    <span className="inline-flex max-w-full items-center truncate rounded-md border border-border px-1.5 text-meta leading-5">
      {cut > 0 && <span className="text-muted-foreground">{path.slice(0, cut)}</span>}
      <span className="truncate text-foreground">{path.slice(cut)}</span>
    </span>
  );
}

export function TagChips({ ids, tags }: { ids: readonly string[]; tags: ReadonlyMap<string, WorkTag> }) {
  return (
    <>
      {ids.map((id) => {
        const path = tagPath(tags, id);
        return path ? <TagChip key={id} path={path} /> : null;
      })}
    </>
  );
}

export function Loading({ label, rows = 3 }: { label: string; rows?: number }) {
  return (
    <div role="status" aria-label={label}>
      <SkeletonLoader variant="text" count={rows} />
      <span className="sr-only">{label}</span>
    </div>
  );
}

export function LoadError({ title, onRetry }: { title: string; onRetry: () => void }) {
  return (
    <div role="alert">
      <EmptyState title={title} description="Something went wrong reading this. Your changes are not affected." actionLabel="Try again" onAction={onRetry} />
    </div>
  );
}

/** A write that failed, where the person acted. */
export function WriteError({ message, onDismiss }: { message: string | null; onDismiss: () => void }) {
  if (!message) return null;
  // The banner is the alert: a second role="alert" around it says it twice.
  return <AlertBanner variant="error" message={message} dismissible onDismiss={onDismiss} />;
}
