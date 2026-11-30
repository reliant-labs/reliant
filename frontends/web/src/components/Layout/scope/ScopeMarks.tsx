// Copyright (c) 2026 Reliant Labs

/** The marks a scope wears beside its name: a group's stack, a tag's label, All's grid, a run of project initials. */

import { LayoutGrid, Layers, Tag } from "lucide-react";

import { cn } from "@/lib/utils";

import { ProjectMark } from "../ProjectMark";

/** A group's mark: the stack, on a filled square. */
export function GroupMark({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={cn("flex size-5 shrink-0 items-center justify-center rounded-md bg-foreground text-background", className)}>
      <Layers className="size-3.5" />
    </span>
  );
}

/** A tag scope's mark. */
export function TagMark({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={cn("flex size-5 shrink-0 items-center justify-center rounded-md border border-border text-muted-foreground", className)}>
      <Tag className="size-3.5" />
    </span>
  );
}

/** All projects' mark. */
export function AllMark({ className }: { className?: string }) {
  return (
    <span aria-hidden="true" className={cn("flex size-5 shrink-0 items-center justify-center rounded-md border border-border text-muted-foreground", className)}>
      <LayoutGrid className="size-3.5" />
    </span>
  );
}

/** Up to `max` project initials, overlapping: who is in a group at a glance. */
export function MarkStack({ names, max = 3 }: { names: readonly string[]; max?: number }) {
  if (names.length === 0) return null;
  return (
    <span aria-hidden="true" className="flex shrink-0 -space-x-1">
      {names.slice(0, max).map((name, i) => (
        <ProjectMark key={`${name}:${i}`} name={name} className="size-4 ring-1 ring-background" />
      ))}
    </span>
  );
}

/** A tag in mono, as it is written (`team:mobile`). */
export function TagText({ tag, className }: { tag: string; className?: string }) {
  const at = tag.indexOf(":");
  return (
    <span className={cn("font-mono text-code", className)}>
      {at < 0 ? (
        tag
      ) : (
        <>
          <span className="text-muted-foreground">{tag.slice(0, at + 1)}</span>
          {tag.slice(at + 1)}
        </>
      )}
    </span>
  );
}
